package instagram

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

// errExpired is the CDN's answer to an address whose time has run out, or whose file is gone.
var errExpired = errors.New("the address has expired")

// ErrMediaGone means the message's chat no longer names a file for it.
var ErrMediaGone = errors.New("gone")

// source is what it takes to fetch a message's media later: its address on Instagram's CDN, which works for some days.
// The app keeps it with the message.
type source struct {
	URL string `json:"url"`
}

func sourceOf(url string) string {
	if url == "" {
		return ""
	}
	data, err := json.Marshal(source{URL: url})
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(data)
}

// FetchMedia fetches the media of message id, which came without it, from what its message's Source says, and returns
// the saved file. When the address has expired, the chat's messages are read again for a new one. It blocks for as long
// as that takes.
func (b *Bridge) FetchMedia(chatID, id, mime, from string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(from)
	if err != nil {
		return "", errors.New("bad source")
	}
	var src source
	if json.Unmarshal(data, &src) != nil || src.URL == "" {
		return "", errors.New("bad source")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	body, err := download(ctx, src.URL, mime)
	if errors.Is(err, errExpired) {
		url, freshErr := b.freshURL(ctx, chatID, id)
		if freshErr != nil {
			return "", freshErr
		}
		body, err = download(ctx, url, mime)
	}
	if err != nil {
		return "", err
	}
	return b.saveMedia(id, mime, body)
}

// freshURL reads a chat's pages, newest first, until one names the message's file, as far back as the bridge keeps
// history. One read renews the addresses of everything on its pages, so a chat opened with many old photos asks
// Instagram once, not once for each.
func (b *Bridge) freshURL(ctx context.Context, chatID, id string) (string, error) {
	b.renewing.Lock()
	defer b.renewing.Unlock()
	if at, ok := b.renewed[id]; ok && time.Since(at.when) < time.Hour {
		return at.url, nil
	}
	cli, err := b.connected()
	if err != nil {
		return "", err
	}
	_, self := b.client()
	if b.renewed == nil {
		b.renewed = map[string]renewedURL{}
	}
	resp, err := cli.GetThread(ctx, slidetypes.MakeGetThreadInfoRequest(chatID))
	if err != nil {
		return "", err
	}
	if resp.ThreadInfo.AsIGDirectThread == nil {
		return "", ErrMediaGone
	}
	page := pageOf(resp.ThreadInfo.AsIGDirectThread.SlideMessages)
	for n := 0; ; n += len(page.Edges) {
		for _, e := range page.Edges {
			if e.Node == nil {
				continue
			}
			for _, p := range describe(e.Node, chatID, self) {
				if p.url != "" {
					b.renewed[p.ID] = renewedURL{p.url, time.Now()}
				}
			}
		}
		if at, ok := b.renewed[id]; ok && time.Since(at.when) < time.Hour {
			return at.url, nil
		}
		if !more(page) || n+len(page.Edges) >= backfillCap {
			return "", ErrMediaGone
		}
		if !b.pace(ctx) {
			return "", ctx.Err()
		}
		cursor := page.PageInfo.EndCursor
		next, err := cli.PaginateMessages(ctx, &slidetypes.PaginateMessagesRequest{
			AfterCursor: &cursor, ThreadID: chatID, FirstN: pageSize, InitialMessagePageCount: pageSize,
		})
		if err != nil {
			return "", err
		}
		if next.ThreadInfo.AsIGDirectThread == nil {
			return "", ErrMediaGone
		}
		page = pageOf(next.ThreadInfo.AsIGDirectThread.Messages)
	}
}

// renewedURL is an address read again, and when.
type renewedURL struct {
	url  string
	when time.Time
}

// saveMedia writes a message's media to the media folder and returns where.
func (b *Bridge) saveMedia(id, mime string, data []byte) (string, error) {
	// Message ids come off the network, so the name is cleaned.
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == '.' || r == '|' {
			return '_'
		}
		return r
	}, id) + extension(mime)
	path := filepath.Join(b.mediaDir, name)
	return path, os.WriteFile(path, data, 0o600)
}

// whole is the id Instagram knows a message by, without the number of its photo in an album.
func whole(messageID string) string {
	id, _, _ := strings.Cut(messageID, "|")
	return id
}
