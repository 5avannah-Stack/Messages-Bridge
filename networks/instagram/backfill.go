package instagram

import (
	"context"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

// History ahead of time (docs/OVERVIEW.md, Instagram). Instagram gives a new web session no messages, only the
// inbox's stubs, so the bridge reads history the way Instagram's web client does, a page at a time, before the person
// opens a chat: Messages opens a chat with its history already there and never waits on Instagram while scrolling.
//
// Each connection (a login, a wake, the catch-up) runs one pass. The inbox's first page says which chats changed;
// each changed chat among the most recent gets its newest page, and then the most recent chats get older pages until
// each holds backfillCap messages, as Messages' server bridge keeps. Requests go one at a time, a few seconds apart at
// random, and stop when the bridge disconnects; the next connection carries on from the saved cursors.
//
// A chat's newest page can also bring what came while the bridge slept, when the socket doesn't replay it: Instagram
// asked for a resnapshot, or the saved position was too old (metaGap). Those messages are news, not history, so Messages
// rings for them: whatever is newer than what the bridge has and than what the person has read elsewhere (seenUpTo).
const (
	recentChats = 20  // chats whose newest page is kept current
	deepChats   = 10  // of those, the chats that get older pages too
	backfillCap = 100 // messages a chat is read back to
	pageSize    = 20  // messages a page, as Instagram's web client asks
	newsPages   = 5   // pages of news a chat is read back to what the bridge has
	inboxFresh  = 2 * time.Minute
)

// pace waits before each request to Instagram, two to five seconds at random; false means the connection ended.
func pace(ctx context.Context) bool {
	t := time.NewTimer(2*time.Second + rand.N(3*time.Second))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// backfill runs one pass for this connection; a pass already running keeps going alone.
func (b *Bridge) backfill(ctx context.Context, cli client) {
	b.mu.Lock()
	if b.backfilling {
		b.mu.Unlock()
		return
	}
	b.backfilling = true
	inboxAt := b.inboxAt
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.backfilling = false
		b.mu.Unlock()
	}()

	// A failed request ends the pass: a lost session shows on the socket, and anything else waits for the next wake.
	if time.Since(inboxAt) > inboxFresh {
		if !b.pace(ctx) {
			return
		}
		resp, err := cli.GetMailbox(ctx)
		if err != nil {
			return
		}
		b.onMailbox(resp.GetMailbox())
	}
	for _, id := range b.staleThreads() {
		if !b.pace(ctx) {
			return
		}
		resp, err := cli.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(id))
		if err != nil || resp.ThreadInfo.AsIGDirectThread == nil {
			return
		}
		t := resp.ThreadInfo.AsIGDirectThread
		b.onThread(t)
		if !b.readNews(ctx, cli, id, t) {
			return
		}
	}
	// Every chat with news has been read, so nothing is missing between the lost position and the socket.
	b.setMeta(metaGap, "")
	for _, id := range b.shallowThreads() {
		for {
			cursor, ok := b.olderCursor(id)
			if !ok {
				break
			}
			if !b.pace(ctx) {
				return
			}
			resp, err := cli.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
				AfterCursor: &cursor, ThreadID: id, FirstN: pageSize, InitialMessagePageCount: pageSize,
			})
			if err != nil || resp.ThreadInfo.AsIGDirectThread == nil {
				return
			}
			b.onOlderPage(id, pageOf(resp.ThreadInfo.AsIGDirectThread.Messages))
		}
	}
}

// staleThreads are the recent chats never read, or with activity newer than the newest message the bridge has.
func (b *Bridge) staleThreads() []string {
	return b.threadIDs(`SELECT id FROM (SELECT * FROM bridge_backfill ORDER BY activity DESC, id LIMIT ?)
		WHERE (count = 0 AND more = 1) OR newest < activity ORDER BY activity DESC, id`, recentChats)
}

// shallowThreads are the most recent chats with older pages left to read.
func (b *Bridge) shallowThreads() []string {
	return b.threadIDs(`SELECT id FROM (SELECT * FROM bridge_backfill ORDER BY activity DESC, id LIMIT ?)
		WHERE more = 1 AND cursor != '' AND count < ? ORDER BY activity DESC, id`, deepChats, backfillCap)
}

func (b *Bridge) threadIDs(query string, args ...any) []string {
	rows, err := b.db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (b *Bridge) olderCursor(id string) (string, bool) {
	var cursor string
	err := b.db.QueryRow(`SELECT cursor FROM bridge_backfill WHERE id = ? AND more = 1 AND cursor != '' AND count < ?`,
		id, backfillCap).Scan(&cursor)
	return cursor, err == nil
}

// readNews reads a chat's newest page, and the pages before it as long as they're all news. Messages the bridge already
// has are repeats, which the hub ignores. A chat read for the first time starts its older pages here; later reads leave
// the cursor where it is. False means the connection ended or a request failed: what came is reported, and the chat
// stays stale, so the next pass reads it again.
func (b *Bridge) readNews(ctx context.Context, cli client, id string, t *slidetypes.ThreadInfo) bool {
	seen := b.seenUpTo(id, t)
	page := pageOf(t.SlideMessages)
	edges := page.Edges
	whole := true
	for n := 1; n < newsPages && more(page) && oldest(page) > seen; n++ {
		if whole = b.pace(ctx); !whole {
			break
		}
		cursor := page.PageInfo.EndCursor
		resp, err := cli.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
			AfterCursor: &cursor, ThreadID: id, FirstN: pageSize, InitialMessagePageCount: pageSize,
		})
		if whole = err == nil && resp.ThreadInfo.AsIGDirectThread != nil; !whole {
			break
		}
		page = pageOf(resp.ThreadInfo.AsIGDirectThread.Messages)
		edges = append(edges, page.Edges...)
	}
	newest := b.report(id, edges, seen)
	// Again, now that its messages are there: Messages lists a chat with its newest text.
	c := chatOf(t)
	c.Unread = -1
	b.emit("chat", c)
	if !whole {
		return false
	}
	// Seen up to the thread's activity, so activity that brings no message (a reaction, a read) isn't fetched again.
	b.noteNewest(id, max(newest, t.LastActivityTimestampMS.UnixMilli()))
	_, _ = b.db.Exec(`UPDATE bridge_backfill SET count = ?, cursor = ?, more = ? WHERE id = ? AND count = 0 AND more = 1`,
		len(edges), page.PageInfo.EndCursor, more(page), id)
	return true
}

// seenUpTo is the time up to which a thread's messages aren't news: the newest one the bridge has, or for a chat it has
// none of, where the inbox stood at the login; and what the person has read on another device.
func (b *Bridge) seenUpTo(id string, t *slidetypes.ThreadInfo) int64 {
	seen := b.newest(id)
	if seen == 0 {
		seen, _ = strconv.ParseInt(b.meta(metaSince), 10, 64)
	}
	if _, self := b.client(); self != 0 && !t.MarkedAsUnread {
		for _, r := range t.SlideReadReceipts {
			if r.ParticipantFBID == self {
				seen = max(seen, r.WatermarkTimestampMS.UnixMilli())
			}
		}
	}
	return seen
}

func (b *Bridge) onOlderPage(id string, page *slidetypes.SlideMessages) {
	b.report(id, page.Edges, math.MaxInt64)
	_, _ = b.db.Exec(`UPDATE bridge_backfill SET count = count + ?, cursor = ?, more = ? WHERE id = ?`,
		len(page.Edges), page.PageInfo.EndCursor, more(page), id)
}

func pageOf(page *slidetypes.SlideMessages) *slidetypes.SlideMessages {
	if page == nil {
		return &slidetypes.SlideMessages{}
	}
	return page
}

// oldest is the time of a page's oldest message; pages come newest first.
func oldest(page *slidetypes.SlideMessages) int64 {
	for _, e := range slices.Backward(page.Edges) {
		if e.Node != nil {
			return e.Node.TimestampMS.UnixMilli()
		}
	}
	return 0
}

// more says whether a page leads to an older one. An empty page ends the chat even if Instagram says otherwise.
func more(page *slidetypes.SlideMessages) bool {
	return page.PageInfo.HasNextPage && page.PageInfo.EndCursor != "" && len(page.Edges) > 0
}

// report sends messages, newest first as pages have them: up to seen as history, without their media, as WhatsApp's and
// Signal's history, and the newer ones as live messages, oldest first. It returns the newest message's time, and makes it
// the chat's last message (for read receipts) when it's newer than any the bridge has.
func (b *Bridge) report(id string, edges []slidetypes.Node[*slidetypes.Message], seen int64) int64 {
	_, self := b.client()
	known := b.newest(id)
	var newest int64
	var newestID string
	type arrived struct {
		message
		url string
	}
	var news []arrived
	for _, e := range edges {
		if e.Node == nil {
			continue
		}
		m, url := describe(e.Node, id, self)
		if m.Kind == "" {
			continue
		}
		if m.Timestamp > newest {
			newest, newestID = m.Timestamp, m.ID
		}
		if m.Timestamp > seen {
			news = append(news, arrived{m, url})
			continue
		}
		m.History = true
		b.emit("message", m)
	}
	if newestID != "" && newest > known {
		b.setLastMessage(id, newestID)
	}
	for _, m := range slices.Backward(news) {
		b.emitLive(m.message, m.url)
	}
	return newest
}

// noteActivity keeps a thread's last activity as Instagram last reported it.
func (b *Bridge) noteActivity(id string, ms int64) {
	_, _ = b.db.Exec(`INSERT INTO bridge_backfill (id, activity) VALUES (?, ?)
		ON CONFLICT (id) DO UPDATE SET activity = MAX(activity, excluded.activity)`, id, ms)
}

// noteNewest keeps the newest message the bridge has reported in a thread, which is also activity.
func (b *Bridge) noteNewest(id string, ms int64) {
	_, _ = b.db.Exec(`INSERT INTO bridge_backfill (id, activity, newest) VALUES (?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET activity = MAX(activity, excluded.activity), newest = MAX(newest, excluded.newest)`,
		id, ms, ms)
}

func (b *Bridge) activity(id string) int64 {
	var ms int64
	_ = b.db.QueryRow(`SELECT activity FROM bridge_backfill WHERE id = ?`, id).Scan(&ms)
	return ms
}

func (b *Bridge) newest(id string) int64 {
	var ms int64
	_ = b.db.QueryRow(`SELECT newest FROM bridge_backfill WHERE id = ?`, id).Scan(&ms)
	return ms
}
