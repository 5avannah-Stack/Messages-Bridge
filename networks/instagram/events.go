package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
	"go.mau.fi/util/variationselector"
)

// The events Kotlin reads (InstagramConnector.kt, through GoEvents.kt), by kind. Chats and messages have the same
// shape as WhatsApp's and Signal's:
//
//	state   {state: connected|disconnected|logged_out|error, reason}
//	chat    chat                    a chat's details; unread -1 keeps the count
//	message message
//	media   media                   a message's media is saved, or failed
//	read    {chat, id}              read up to id on another of the person's devices
//	reaction reaction               someone reacted to a message, or took it back
//	edited  edited                  a message's text was changed
//	deleted deleted                 a message was deleted for everyone
//	seen    seen                    someone else read the person's messages
//	typing  typing                  someone is writing, or stopped
//
// A chat's id is Instagram's thread id, the one its events name; a message's id is Instagram's message id.

type state struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type chat struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Handle string `json:"handle,omitempty"`
	// ServerID is what a server's bridge (mautrix-meta) calls the chat: Instagram's other number for it.
	ServerID string `json:"serverId,omitempty"`
	Group    bool   `json:"group"`
	LastMs   int64  `json:"lastMs"`
	Unread   int    `json:"unread"`
}

// touched is a chat whose activity changed and nothing else: it doesn't say whether it's a group.
type touched struct {
	ID     string `json:"id"`
	LastMs int64  `json:"lastMs"`
	Unread int    `json:"unread"`
}

// message's Kind is "text", "image", "video", "voice", "sticker" or "other". Live media arrives later as a
// "media" event with the same ID. History media isn't downloaded (Media is false): Source is what FetchMedia takes to
// fetch it once it's wanted. Of an album, each photo or video is a message of its own, "|<n>" after the id from the second.
type message struct {
	ID        string `json:"id"`
	Chat      string `json:"chat"`
	Sender    string `json:"sender"`
	FromMe    bool   `json:"fromMe"`
	Timestamp int64  `json:"timestamp"`
	PushName  string `json:"pushName,omitempty"`
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	Mime      string `json:"mime,omitempty"`
	Seconds   uint32 `json:"seconds,omitempty"`
	Media     bool   `json:"media"`
	Source    string `json:"source,omitempty"`
	History   bool   `json:"history"`
	Edited    int64  `json:"edited,omitempty"` // when its text was last changed
	ReplyTo   string `json:"replyTo,omitempty"`
	// What people had given it already, for a message from history.
	Reactions []reaction `json:"reactions,omitempty"`
}

// reaction is one person's reaction to the message ID, their only one: a new one replaces it, and an empty Emoji means
// they took it back.
type reaction struct {
	Chat      string `json:"chat,omitempty"`
	ID        string `json:"id,omitempty"`
	Sender    string `json:"sender,omitempty"`
	PushName  string `json:"pushName,omitempty"`
	FromMe    bool   `json:"fromMe"`
	Emoji     string `json:"emoji,omitempty"`
	Timestamp int64  `json:"timestamp,omitempty"`
}

type media struct {
	ID    string `json:"id"`
	Chat  string `json:"chat"`
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

type read struct {
	Chat string `json:"chat"`
	ID   string `json:"id"`
}

// edited gives a message's new text. By is who changed it, "me" for the person, and empty where the network itself lets
// only its sender do that.
type edited struct {
	Chat      string `json:"chat"`
	ID        string `json:"id"`
	Text      string `json:"text"`
	Timestamp int64  `json:"timestamp,omitempty"`
	By        string `json:"by,omitempty"`
}

// deleted names a message deleted for everyone, and the rest of its album with it. By is as in edited.
type deleted struct {
	Chat string `json:"chat"`
	ID   string `json:"id"`
	By   string `json:"by,omitempty"`
}

// seen says how far someone else has read the person's messages: up to the newest of IDs, or up to UpToMs.
type seen struct {
	Chat   string   `json:"chat,omitempty"`
	Sender string   `json:"sender"`
	Name   string   `json:"pushName,omitempty"`
	IDs    []string `json:"ids,omitempty"`
	UpToMs int64    `json:"upToMs,omitempty"`
}

type typing struct {
	Chat   string `json:"chat"`
	Sender string `json:"sender"`
	Name   string `json:"pushName,omitempty"`
	On     bool   `json:"on"`
}

// handle turns instameow's events into the few the app needs. An error makes instameow retry the event, so only a
// failure to keep the client's position returns one.
func (b *Bridge) handle(ctx context.Context, evt slidetypes.ClientEvent) error {
	switch v := evt.(type) {
	case *slidetypes.Connected:
		b.emit("state", state{State: "connected"})
	case *slidetypes.Disconnected:
		b.emit("state", state{State: stateOf(v.Error), Reason: errText(v.Error)})
	case *slidetypes.AuthError:
		b.emit("state", state{State: "logged_out", Reason: errText(v.Error)})
	case *slidetypes.SeqIDUpdate:
		b.setMeta(metaSeqID, strconv.FormatInt(v.SeqID, 10))
	case *slidetypes.ReconnectionStateUpdate:
		b.setMeta(metaState, string(v.State))
	case *slidetypes.ResnapshotRequired:
		// Instagram lost track of this client's position: start again from the inbox, with a fresh client.
		b.setMeta(metaSeqID, "")
		go func() {
			b.Disconnect()
			b.mu.Lock()
			b.cli = nil
			b.mu.Unlock()
			_ = b.Connect()
		}()
	case *slidetypes.TypingNotification:
		if id := strconv.FormatInt(v.SenderID, 10); id != b.Account() {
			t := typing{Chat: v.ThreadID, Sender: id, On: v.ActivityStatus != 0}
			_ = b.db.QueryRow(`SELECT fbid, name FROM bridge_person WHERE id = ?`, id).Scan(&t.Sender, &t.Name)
			b.emit("typing", t)
		}
	case *slidetypes.Delta:
		b.onDelta(ctx, v)
	}
	return nil
}

// stateOf names a lost connection: a rejected session is a logout, anything else a disconnect the hub retries.
func stateOf(err error) string {
	if errors.Is(err, httpclient.ErrTokenInvalidated) || errors.Is(err, httpclient.ErrAccountSuspended) ||
		errors.Is(err, httpclient.ErrCheckpointRequired) || errors.Is(err, httpclient.ErrChallengeRequired) {
		return "logged_out"
	}
	return "disconnected"
}

func (b *Bridge) onDelta(ctx context.Context, d *slidetypes.Delta) {
	switch v := d.Data.(type) {
	case *slidetypes.NewMessageEvent:
		if v.Message == nil {
			return
		}
		threadID := d.ThreadIGID
		if threadID == "" {
			threadID = v.Message.ThreadFBID
		}
		b.onMessage(ctx, threadID, v.Message)
	case *slidetypes.CreateReactionEvent:
		b.onReaction(d.ThreadIGID, v.MessageID, v.Reaction)
	case *slidetypes.DeleteReactionEvent:
		id, given := v.MessageID, v.Reaction
		if given.SenderFBID == 0 {
			// It names only the reaction itself; what it was on is kept from when it came.
			if b.db.QueryRow(`SELECT msg, sender FROM bridge_reaction WHERE log_id = ?`, given.LogMessageID).Scan(&id, &given.SenderFBID) != nil {
				return
			}
		}
		given.Reaction = ""
		b.onReaction(d.ThreadIGID, id, given)
	case *slidetypes.EditMessageEvent:
		b.emit("edited", edited{Chat: d.ThreadIGID, ID: v.MessageID, Text: v.TextBody, Timestamp: v.SlideEditHistoryEntry.TimestampMS.UnixMilli()})
	case *slidetypes.DeleteMessageEvent:
		b.emit("deleted", deleted{Chat: d.ThreadIGID, ID: v.MessageID})
	case *slidetypes.ReadReceiptEvent:
		b.onSeen(d.ThreadIGID, v.ReadReceipt)
	case *slidetypes.MarkReadEvent:
		// The person read the thread on another device or in Instagram.
		if last := b.thread(d.ThreadIGID).lastMsg; last != "" {
			b.emit("read", read{Chat: d.ThreadIGID, ID: last})
		}
	}
}

func (b *Bridge) onSeen(threadID string, r slidetypes.ReadReceipt) {
	if _, self := b.client(); r.ParticipantFBID != 0 && r.ParticipantFBID != self && !r.WatermarkTimestampMS.IsZero() {
		s := seen{Chat: threadID, Sender: strconv.FormatInt(r.ParticipantFBID, 10), UpToMs: r.WatermarkTimestampMS.UnixMilli()}
		_ = b.db.QueryRow(`SELECT name FROM bridge_person WHERE fbid = ?`, r.ParticipantFBID).Scan(&s.Name)
		b.emit("seen", s)
	}
}

// onReaction reports a reaction, or one taken back when it has no emoji.
func (b *Bridge) onReaction(threadID, messageID string, x slidetypes.Reaction) {
	if threadID == "" || messageID == "" {
		return
	}
	if x.LogMessageID != "" && x.Reaction != "" {
		_, _ = b.db.Exec(`INSERT OR REPLACE INTO bridge_reaction (log_id, msg, sender) VALUES (?, ?, ?)`, x.LogMessageID, messageID, x.SenderFBID)
	}
	_, self := b.client()
	r := reactionOf(x, self)
	r.Chat, r.ID = threadID, messageID
	b.emit("reaction", r)
}

func reactionOf(x slidetypes.Reaction, self int64) reaction {
	r := reaction{Sender: strconv.FormatInt(x.SenderFBID, 10), FromMe: x.SenderFBID == self && self != 0, Emoji: variationselector.FullyQualify(x.Reaction)}
	if !x.ReactionTimestampMS.IsZero() {
		r.Timestamp = x.ReactionTimestampMS.UnixMilli()
	}
	return r
}

// onMessage reports one message, after the chat it's in when the bridge hasn't seen that chat yet. Group changes and
// Instagram's notices aren't in this version.
func (b *Bridge) onMessage(ctx context.Context, threadID string, msg *slidetypes.Message) {
	if threadID == "" {
		return
	}
	cli, self := b.client()
	parts := describe(msg, threadID, self)
	if len(parts) == 0 {
		return
	}
	m := parts[0]
	t := b.thread(threadID)
	if t.key == 0 && cli != nil {
		// A new chat: fetch who it's with, which also gives the ids sending and read receipts need.
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if resp, err := cli.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(threadID)); err == nil && resp.ThreadInfo.AsIGDirectThread != nil {
			b.onThread(resp.ThreadInfo.AsIGDirectThread)
		}
		cancel()
	}
	b.setLastMessage(threadID, m.ID)
	if b.meta(metaGap) == "" {
		b.noteNewest(threadID, m.Timestamp)
	} else {
		// Messages before this one may be missing, so the chat still counts as unread by backfill.go.
		b.noteActivity(threadID, m.Timestamp)
	}
	b.emit("chat", touched{ID: threadID, LastMs: m.Timestamp, Unread: -1})
	b.emitLive(parts)
}

// emitLive reports a message that is news, and downloads its media.
func (b *Bridge) emitLive(parts []part) {
	for _, p := range parts {
		p.Media = p.url != ""
		b.emit("message", p.message)
		if p.Media {
			go b.fetchMedia(p.message, p.url)
		}
	}
}

// part is a message for the app and the URL of its media, if it has any.
type part struct {
	message
	url string
}

// describe reads an Instagram message into the app's: one, or one for each photo and video of an album, the reply and
// reactions with the first. None means the message isn't shown.
func describe(msg *slidetypes.Message, threadID string, self int64) []part {
	m, atts := contentOf(msg, threadID, self)
	if m.Kind == "" {
		return nil
	}
	if len(atts) == 0 {
		return []part{{message: m}}
	}
	parts := make([]part, 0, len(atts))
	for i, a := range atts {
		one := m
		one.Kind, one.Mime, one.Source = a.kind, a.mime, sourceOf(a.url)
		if i > 0 {
			one.ID, one.Text, one.ReplyTo, one.Reactions = m.ID+"|"+strconv.Itoa(i), "", "", nil
		}
		parts = append(parts, part{one, a.url})
	}
	return parts
}

// file is one photo, video or sound of a message.
type file struct{ kind, mime, url string }

func contentOf(msg *slidetypes.Message, threadID string, self int64) (message, []file) {
	m := message{
		ID:        msg.ID,
		Chat:      threadID,
		Sender:    strconv.FormatInt(msg.SenderFBID, 10),
		FromMe:    msg.SenderFBID == self && self != 0,
		Timestamp: msg.TimestampMS.UnixMilli(),
		ReplyTo:   msg.RepliedToMessageID,
	}
	if n := len(msg.SlideEditHistory); n > 0 {
		m.Edited = max(msg.SlideEditHistory[n-1].TimestampMS.UnixMilli(), 1)
	}
	if s := msg.Sender; s != nil && !m.FromMe {
		m.PushName = s.UserDict.FullName
		if m.PushName == "" {
			m.PushName = s.Name
		}
	}
	for _, x := range msg.Reactions {
		if x != nil && x.Reaction != "" {
			m.Reactions = append(m.Reactions, reactionOf(*x, self))
		}
	}
	switch c := msg.Content.Content.(type) {
	case *slidetypes.MessageContentText:
		m.Kind, m.Text = "text", c.TextBody
		if m.Text == "" {
			m.Text = msg.TextBody
		}
	case *slidetypes.MessageContentImage:
		return files(m, c.Attachments, "image")
	case *slidetypes.MessageContentMultiMedia:
		return files(m, c.Attachments, "")
	case *slidetypes.MessageContentVideo:
		return files(m, c.Videos, "video")
	case *slidetypes.MessageContentAudio:
		if len(c.AudioAttachments) > 0 && c.AudioAttachments[0] != nil {
			a := c.AudioAttachments[0]
			m.Kind, m.Seconds = "voice", uint32((a.PlayableDurationMS+999)/1000)
			return m, []file{{"voice", "audio/mp4", a.AttachmentCDNURL}}
		}
	case *slidetypes.MessageContentAnimatedMedia:
		if len(c.AnimatedMedia) > 0 && c.AnimatedMedia[0] != nil {
			a := c.AnimatedMedia[0]
			m.Kind = "image"
			if a.IsSticker {
				m.Kind = "sticker"
			}
			return m, []file{{m.Kind, "image/webp", a.AttachmentWebpURL}}
		}
	case *slidetypes.MessageContentSticker:
		m.Kind, m.Text = "sticker", c.AltText
		return m, []file{{"sticker", "image/jpeg", c.PreviewURL}}
	case *slidetypes.MessageContentRavenImage, *slidetypes.MessageContentRavenVideo:
		// View-once and replayable photos and videos stay in Instagram, which counts the views.
		m.Kind, m.Text = "other", "Photo or video to view in Instagram"
	case *slidetypes.MessageContentXMA:
		// A shared post, reel, story or link.
		m.Kind, m.Text = "other", xmaText(c)
	}
	return m, nil
}

// files are the photos and videos of a message, kind for a message of only one sort.
func files(m message, atts []*slidetypes.Attachment, kind string) (message, []file) {
	var out []file
	for _, a := range atts {
		if a == nil {
			continue
		}
		f := file{"image", "image/jpeg", cdn(a)}
		if kind == "video" || (kind == "" && (a.DashManifest != "" || strings.Contains(strings.ToLower(a.Typename), "video"))) {
			f.kind, f.mime = "video", "video/mp4"
		}
		out = append(out, f)
	}
	if len(out) > 0 {
		m.Kind = out[0].kind
	}
	return m, out
}

func cdn(a *slidetypes.Attachment) string {
	if a.AttachmentCDNURL != "" {
		return a.AttachmentCDNURL
	}
	return a.AttachmentCDNFallbackURL
}

func xmaText(c *slidetypes.MessageContentXMA) string {
	var parts []string
	if c.XMATextBody != "" {
		parts = append(parts, c.XMATextBody)
	}
	if x := c.XMA; x != nil {
		for _, s := range []string{x.TitleText, x.XMATitle, x.CaptionBodyText} {
			if s != "" {
				parts = append(parts, s)
				break
			}
		}
		if x.TargetURL != "" {
			parts = append(parts, x.TargetURL)
		}
	}
	if len(parts) == 0 {
		return "Shared post"
	}
	return strings.Join(parts, "\n")
}

// onMailbox reports the chats of the inbox's first page that are new or changed, without their messages: the inbox
// carries only stubs of those, and backfill.go reads them.
func (b *Bridge) onMailbox(mb *slidetypes.Mailbox) {
	if mb == nil {
		return
	}
	b.mu.Lock()
	b.inboxAt = time.Now()
	b.mu.Unlock()
	for _, edge := range mb.ThreadsByFolder.Edges {
		t := edge.Node.AsIGDirectThread
		if t == nil {
			continue
		}
		if b.thread(t.ID).key == 0 || t.LastActivityTimestampMS.UnixMilli() > b.activity(t.ID) {
			b.onThread(t)
		}
	}
}

// onThread keeps a thread's ids and reports it as a chat: a group by its title, a person by their name and handle.
func (b *Bridge) onThread(t *slidetypes.ThreadInfo) {
	if t.ID == "" {
		return
	}
	_, _ = b.db.Exec(`INSERT INTO bridge_thread (id, long_id, key) VALUES (?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET long_id = excluded.long_id, key = excluded.key`, t.ID, t.ThreadID, t.ThreadKey)
	for _, u := range t.Users {
		if u != nil && u.ID != "" {
			_, _ = b.db.Exec(`INSERT OR REPLACE INTO bridge_person (id, fbid, name) VALUES (?, ?, ?)`, u.ID, u.InteropMessagingUserFBID, nameOf(u))
		}
	}
	b.noteActivity(t.ID, t.LastActivityTimestampMS.UnixMilli())
	b.emit("chat", chatOf(t))
	for _, r := range t.SlideReadReceipts {
		b.onSeen(t.ID, r)
	}
}

func chatOf(t *slidetypes.ThreadInfo) chat {
	c := chat{ID: t.ID, Group: t.IsGroup || len(t.Users) > 1, LastMs: t.LastActivityTimestampMS.UnixMilli(), Unread: -1}
	if t.ThreadKey != 0 {
		c.ServerID = strconv.FormatInt(t.ThreadKey, 10)
	}
	if c.Group {
		c.Name = t.ThreadTitle
	} else if len(t.Users) == 1 && t.Users[0] != nil {
		c.Name, c.Handle = nameOf(t.Users[0]), t.Users[0].Username
	}
	if t.MarkedAsUnread {
		c.Unread = 1
	}
	return c
}

func nameOf(u *slidetypes.User) string {
	if u.FullName != "" {
		return u.FullName
	}
	return u.Username
}

type threadIDs struct {
	longID, lastMsg string
	key             int64
}

func (b *Bridge) thread(id string) threadIDs {
	var t threadIDs
	_ = b.db.QueryRow(`SELECT long_id, key, last_msg FROM bridge_thread WHERE id = ?`, id).Scan(&t.longID, &t.key, &t.lastMsg)
	return t
}

func (b *Bridge) setLastMessage(threadID, msgID string) {
	_, _ = b.db.Exec(`INSERT INTO bridge_thread (id, last_msg) VALUES (?, ?)
		ON CONFLICT (id) DO UPDATE SET last_msg = excluded.last_msg`, threadID, msgID)
}

// download fetches media from Instagram's CDN with a browser's headers, as mautrix-meta does; tests replace it.
var download = func(ctx context.Context, url, mime string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Sec-Fetch-Mode", "no-cors")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("User-Agent", useragent.UserAgent)
	req.Header.Set("sec-ch-ua", useragent.SecCHUserAgent)
	req.Header.Set("sec-ch-ua-platform", useragent.SecCHPlatform)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return nil, errExpired
	default:
		return nil, fmt.Errorf("media: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxMedia+1))
}

const maxMedia = 100 << 20

func (b *Bridge) fetchMedia(m message, url string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out := media{ID: m.ID, Chat: m.Chat}
	data, err := download(ctx, url, m.Mime)
	if err == nil {
		out.Path, err = b.saveMedia(m.ID, m.Mime, data)
	}
	if err != nil {
		out.Path, out.Error = "", err.Error()
	}
	b.emit("media", out)
}

func extension(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "audio/mp4":
		return ".m4a"
	}
	return ".bin"
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (b *Bridge) emit(kind string, payload any) {
	if s, ok := payload.(state); ok {
		b.mu.Lock()
		b.up = s.State == "connected"
		b.mu.Unlock()
	}
	if b.listener == nil {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	b.listener.OnEvent(kind, string(data))
}
