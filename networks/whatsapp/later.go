package whatsapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waMmsRetry"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// retryWait is how long the person's phone has to put a file back on WhatsApp's servers.
const retryWait = 45 * time.Second

// ErrMediaGone means WhatsApp's servers no longer have the file and the person's phone didn't give it again.
var ErrMediaGone = errors.New("gone")

// source is what it takes to fetch a message's media later: its media part, which holds WhatsApp's path and key to it,
// and whose message it was, for asking the phone for a file the servers no longer have. The app keeps it with the message.
type source struct {
	Media  []byte `json:"media"`
	Sender string `json:"sender,omitempty"`
	FromMe bool   `json:"fromMe,omitempty"`
}

// sourceOf packs a message's media part without what only its text needs, or "" when there is none.
func sourceOf(info types.MessageInfo, msg *waE2E.Message) string {
	var media *waE2E.Message
	switch {
	case msg.GetImageMessage() != nil:
		x := proto.CloneOf(msg.GetImageMessage())
		x.JPEGThumbnail, x.ContextInfo, x.Caption = nil, nil, nil
		media = &waE2E.Message{ImageMessage: x}
	case msg.GetVideoMessage() != nil:
		x := proto.CloneOf(msg.GetVideoMessage())
		x.JPEGThumbnail, x.ContextInfo, x.Caption = nil, nil, nil
		media = &waE2E.Message{VideoMessage: x}
	case msg.GetAudioMessage() != nil:
		x := proto.CloneOf(msg.GetAudioMessage())
		x.ContextInfo = nil
		media = &waE2E.Message{AudioMessage: x}
	case msg.GetDocumentMessage() != nil:
		x := proto.CloneOf(msg.GetDocumentMessage())
		x.JPEGThumbnail, x.ContextInfo, x.Caption = nil, nil, nil
		media = &waE2E.Message{DocumentMessage: x}
	case msg.GetStickerMessage() != nil:
		x := proto.CloneOf(msg.GetStickerMessage())
		x.PngThumbnail, x.ContextInfo = nil, nil
		media = &waE2E.Message{StickerMessage: x}
	default:
		return ""
	}
	packed, err := proto.Marshal(media)
	if err != nil {
		return ""
	}
	data, err := json.Marshal(source{Media: packed, Sender: info.Sender.ToNonAD().String(), FromMe: info.IsFromMe})
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(data)
}

// FetchMedia fetches the media of message id, which came without it, from what its message's Source says, and returns
// the saved file. A file WhatsApp's servers no longer have is asked of the person's phone, which puts it there again if it
// still has it. It blocks for as long as that takes.
func (b *Bridge) FetchMedia(chat, id, mime, from string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(from)
	if err != nil {
		return "", errors.New("bad source")
	}
	var src source
	if err := json.Unmarshal(data, &src); err != nil {
		return "", errors.New("bad source")
	}
	var msg waE2E.Message
	if err := proto.Unmarshal(src.Media, &msg); err != nil {
		return "", errors.New("bad source")
	}
	part := downloadable(&msg)
	if part == nil {
		return "", errors.New("bad source")
	}
	if !b.IsPaired() {
		return "", ErrNotPaired
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	body, err := b.download(ctx, part)
	if gone(err) {
		chatJID, parseErr := parseChat(chat)
		if parseErr != nil {
			return "", parseErr
		}
		sender, _ := types.ParseJID(src.Sender)
		path, retryErr := b.askAgain(ctx, &types.MessageInfo{ID: id, MessageSource: types.MessageSource{
			Chat: chatJID, Sender: sender, IsFromMe: src.FromMe, IsGroup: chatJID.Server == types.GroupServer,
		}}, part.GetMediaKey())
		if retryErr != nil {
			return "", retryErr
		}
		setPath(&msg, path)
		body, err = b.download(ctx, downloadable(&msg))
	}
	if err != nil {
		return "", err
	}
	return b.saveMedia(id, mime, body)
}

func downloadable(msg *waE2E.Message) whatsmeow.DownloadableMessage {
	switch {
	case msg.GetImageMessage() != nil:
		return msg.GetImageMessage()
	case msg.GetVideoMessage() != nil:
		return msg.GetVideoMessage()
	case msg.GetAudioMessage() != nil:
		return msg.GetAudioMessage()
	case msg.GetDocumentMessage() != nil:
		return msg.GetDocumentMessage()
	case msg.GetStickerMessage() != nil:
		return msg.GetStickerMessage()
	}
	return nil
}

func setPath(msg *waE2E.Message, path string) {
	switch {
	case msg.GetImageMessage() != nil:
		msg.ImageMessage.DirectPath, msg.ImageMessage.URL = proto.String(path), nil
	case msg.GetVideoMessage() != nil:
		msg.VideoMessage.DirectPath, msg.VideoMessage.URL = proto.String(path), nil
	case msg.GetAudioMessage() != nil:
		msg.AudioMessage.DirectPath, msg.AudioMessage.URL = proto.String(path), nil
	case msg.GetDocumentMessage() != nil:
		msg.DocumentMessage.DirectPath, msg.DocumentMessage.URL = proto.String(path), nil
	case msg.GetStickerMessage() != nil:
		msg.StickerMessage.DirectPath, msg.StickerMessage.URL = proto.String(path), nil
	}
}

// gone says whether WhatsApp's servers answered that they don't have the file, which they drop after some weeks.
func gone(err error) bool {
	return errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) || errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410)
}

// askAgain asks the person's phone to put a message's file on WhatsApp's servers again, and returns its new path there.
func (b *Bridge) askAgain(ctx context.Context, info *types.MessageInfo, key []byte) (string, error) {
	answer := make(chan *events.MediaRetry, 1)
	b.mu.Lock()
	if b.retries == nil {
		b.retries = map[string]chan *events.MediaRetry{}
	}
	b.retries[info.ID] = answer
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.retries, info.ID)
		b.mu.Unlock()
	}()
	if err := b.requestMedia(ctx, info, key); err != nil {
		return "", err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(retryWait):
		return "", ErrMediaGone
	case evt := <-answer:
		res, err := whatsmeow.DecryptMediaRetryNotification(evt, key)
		if err != nil || res.GetResult() != waMmsRetry.MediaRetryNotification_SUCCESS {
			return "", ErrMediaGone
		}
		return res.GetDirectPath(), nil
	}
}

func (b *Bridge) onMediaRetry(evt *events.MediaRetry) {
	b.mu.Lock()
	answer := b.retries[evt.MessageID]
	b.mu.Unlock()
	if answer != nil {
		select {
		case answer <- evt:
		default:
		}
	}
}

// saveMedia writes a message's media to the media folder and returns where.
func (b *Bridge) saveMedia(id, mime string, data []byte) (string, error) {
	// Message IDs are WhatsApp's hex strings, but the name is cleaned anyway since it comes off the network.
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == '.' {
			return '_'
		}
		return r
	}, id) + extension(mime)
	path := filepath.Join(b.mediaDir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("save: %w", err)
	}
	return path, nil
}
