package whatsapp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"go.mau.fi/util/variationselector"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// The events Kotlin reads (WhatsAppEvents.kt), by kind:
//
//	state       {state: connected|disconnected|logged_out|replaced, reason}
//	paired      {account}               a login succeeded
//	pair_failed {error}
//	qr          {code, timeoutMs}       a renewed QR code
//	qr_done     {result}                the QR login ended without success
//	chat        chat                    a chat's details; unread -1 keeps the count
//	message     message
//	media       media                   a message's media is saved, or failed
//	read        {chat, id}              read up to id on another of the person's devices
//	reaction    reaction                someone reacted to a message, or took it back
//	edited      edited                  a message's text was changed
//	deleted     deleted                 a message was deleted for everyone
//	seen        seen                    someone else read the person's messages
//	typing      typing                  someone is writing, or stopped

type state struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type paired struct {
	Account string `json:"account"`
}

type pairFailed struct {
	Error string `json:"error"`
}

type qr struct {
	Code      string `json:"code"`
	TimeoutMs int64  `json:"timeoutMs"`
}

type qrDone struct {
	Result string `json:"result"`
}

type chat struct {
	JID    string `json:"id"`
	Name   string `json:"name,omitempty"`
	Phone  string `json:"phone,omitempty"` // digits, when WhatsApp has told us the number behind a LID
	Group  bool   `json:"group"`
	LastMs int64  `json:"lastMs"`
	Unread int    `json:"unread"`
}

// message's Kind is "text", "image", "video", "audio", "voice", "file", "sticker" or "other". Live media arrives
// later as a "media" event with the same ID. History media isn't downloaded (Media is false): Source is what FetchMedia
// takes to fetch it once it's wanted.
type message struct {
	ID          string `json:"id"`
	Chat        string `json:"chat"`
	Sender      string `json:"sender"`
	SenderPhone string `json:"senderPhone,omitempty"`
	FromMe      bool   `json:"fromMe"`
	Timestamp   int64  `json:"timestamp"`
	PushName    string `json:"pushName,omitempty"`
	Kind        string `json:"kind"`
	Text        string `json:"text,omitempty"`
	Mime        string `json:"mime,omitempty"`
	FileName    string `json:"fileName,omitempty"`
	Size        uint64 `json:"size,omitempty"`
	Seconds     uint32 `json:"seconds,omitempty"`
	Media       bool   `json:"media"`
	Source      string `json:"source,omitempty"`
	History     bool   `json:"history"`
	ReplyTo     string `json:"replyTo,omitempty"`
	// What people had given it already, for a message from history.
	Reactions []reaction `json:"reactions,omitempty"`
	Link      *link      `json:"link,omitempty"`
}

// link is the card the sender's own app made for an address in the text, so showing it asks nobody. Image is a small JPEG,
// where the network sends one along.
type link struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
	Image []byte `json:"image,omitempty"`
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

// handle turns whatsmeow's events into the few the app needs.
func (b *Bridge) handle(evt any) {
	switch v := evt.(type) {
	case *events.QR:
		b.mu.Lock()
		if b.qrSeen != nil {
			close(b.qrSeen)
			b.qrSeen = nil
		}
		b.mu.Unlock()
	case *events.PairSuccess:
		b.emit("paired", paired{Account: v.ID.User})
	case *events.PairError:
		b.emit("pair_failed", pairFailed{Error: v.Error.Error()})
	case *events.Connected:
		b.emit("state", state{State: "connected"})
		b.startBackfill()
	case *events.Disconnected:
		b.stopBackfill()
		b.emit("state", state{State: "disconnected"})
	case *events.LoggedOut:
		b.stopBackfill()
		b.emit("state", state{State: "logged_out", Reason: v.Reason.String()})
	case *events.StreamReplaced:
		b.stopBackfill()
		// Another client took over this device's session; reconnecting would just fight it.
		b.emit("state", state{State: "replaced"})
	case *events.Message:
		b.onMessage(v, false)
	case *events.Receipt:
		if v.IsFromMe && (v.Type == types.ReceiptTypeRead || v.Type == types.ReceiptTypeReadSelf) && len(v.MessageIDs) > 0 {
			b.emit("read", read{Chat: v.Chat.String(), ID: v.MessageIDs[len(v.MessageIDs)-1]})
		} else if !v.IsFromMe && v.Type == types.ReceiptTypeRead {
			b.emit("seen", seen{Chat: v.Chat.String(), Sender: v.Sender.ToNonAD().String(), Name: b.nameOf(v.Sender.ToNonAD()), IDs: v.MessageIDs})
		}
	case *events.ChatPresence:
		// WhatsApp tells this only to a device that shows itself online, which the bridge doesn't.
		if !v.IsFromMe {
			b.emit("typing", typing{Chat: v.Chat.String(), Sender: v.Sender.ToNonAD().String(), Name: b.nameOf(v.Sender.ToNonAD()), On: v.State == types.ChatPresenceComposing})
		}
	case *events.MediaRetry:
		b.onMediaRetry(v)
	case *events.HistorySync:
		b.mu.Lock()
		b.historyAt = time.Now()
		b.mu.Unlock()
		b.onHistory(v.Data.GetConversations(), v.Data.GetSyncType() == waHistorySync.HistorySync_ON_DEMAND)
	}
}

func (b *Bridge) onMessage(v *events.Message, history bool, given ...*waWeb.Reaction) {
	if r := b.reactionOf(v); r != nil {
		b.emit("reaction", *r)
		return
	}
	if b.onChange(v) {
		return
	}
	m, downloadable := b.describe(v)
	for _, x := range given {
		m.Reactions = append(m.Reactions, historyReaction(v.Info.Chat, x))
	}
	if m.Kind == "other" && m.Text == "" {
		// Protocol messages and the like.
		return
	}
	m.History = history
	if !history && !m.FromMe && !v.Info.IsGroup {
		// A person's chat takes their name as soon as they write.
		if name := b.nameOf(v.Info.Chat); name != "" || v.Info.PushName != "" {
			if name == "" {
				name = v.Info.PushName
			}
			b.emit("chat", chat{JID: m.Chat, Name: name, Phone: b.phoneOf(context.Background(), v.Info.Chat), LastMs: m.Timestamp, Unread: -1})
		}
	}
	m.Media = downloadable != nil && !history
	if downloadable != nil {
		m.Source = sourceOf(v.Info, v.Message)
	}
	b.noteMessage(m, v.Info.Chat)
	b.emit("message", m)
	if m.Media {
		go b.fetchMedia(m, downloadable)
	}
}

// onChange reports an edit or a delete, and whether v was nothing else. An edit in a history sync comes as the message
// itself with its new text, so it's told as both: the message may not be here yet, or may be here as it was.
func (b *Bridge) onChange(v *events.Message) bool {
	by := "me"
	if !v.Info.IsFromMe {
		by = v.Info.Sender.ToNonAD().String()
	}
	edit := func(id string, msg *waE2E.Message) {
		m, _ := b.describe(&events.Message{Info: v.Info, Message: msg})
		if m.Text != "" {
			b.emit("edited", edited{Chat: v.Info.Chat.String(), ID: id, Text: m.Text, Timestamp: v.Info.Timestamp.UnixMilli(), By: by})
		}
	}
	msg, target := v.Message, v.Message.GetSecretEncryptedMessage().GetTargetMessageKey().GetID()
	if v.Message.GetSecretEncryptedMessage().GetSecretEncType() == waE2E.SecretEncryptedMessage_MESSAGE_EDIT {
		plain, err := b.cli.DecryptSecretEncryptedMessage(context.Background(), v)
		if err != nil {
			return true
		}
		if msg = plain; plain.GetEditedMessage().GetMessage() != nil {
			msg = plain.GetEditedMessage().GetMessage()
		}
		if msg.GetProtocolMessage() == nil {
			edit(target, msg)
			return true
		}
	}
	if p := msg.GetProtocolMessage(); p.GetKey().GetID() != "" {
		switch p.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			b.emit("deleted", deleted{Chat: v.Info.Chat.String(), ID: p.GetKey().GetID(), By: by})
			return true
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			edit(p.GetKey().GetID(), p.GetEditedMessage())
			return true
		}
	}
	if v.IsEdit {
		edit(v.Info.ID, v.Message)
	}
	return false
}

// onHistory stores the chats a history sync carries, with their messages. The sync after pairing replaces the unread
// count; an answer to the bridge's own request (onDemand, backfill.go) carries older messages and keeps it.
func (b *Bridge) onHistory(conversations []*waHistorySync.Conversation, onDemand bool) {
	for _, c := range conversations {
		jid, err := types.ParseJID(c.GetID())
		if err != nil || c.GetID() == "" {
			continue
		}
		name := c.GetName()
		if name == "" {
			name = c.GetDisplayName()
		}
		if name == "" && jid.Server != types.GroupServer {
			name = b.nameOf(jid)
		}
		unread := int(c.GetUnreadCount())
		if onDemand {
			unread = -1
		}
		lastMs := int64(c.GetConversationTimestamp()) * 1000
		b.emit("chat", chat{
			JID:    jid.String(),
			Name:   name,
			Phone:  b.phoneOf(context.Background(), jid),
			Group:  jid.Server == types.GroupServer,
			LastMs: lastMs,
			Unread: unread,
		})
		b.noteActivity(jid, lastMs)
		before := b.oldest(jid)
		for _, hm := range c.GetMessages() {
			web := hm.GetMessage()
			if web == nil {
				continue
			}
			evt, err := b.cli.ParseWebMessage(jid, web)
			if err != nil {
				continue
			}
			b.onMessage(evt, true, web.GetReactions()...)
		}
		if onDemand {
			b.noteAnswer(jid, b.oldest(jid) == before)
		}
	}
}

// reactionOf reads a reaction, or returns nil for anything else. Some groups encrypt theirs once more; one that can't be
// read is nil too, and describe then drops it.
func (b *Bridge) reactionOf(v *events.Message) *reaction {
	x := v.Message.GetReactionMessage()
	if x == nil && v.Message.GetEncReactionMessage() != nil {
		x, _ = b.cli.DecryptReaction(context.Background(), v)
	}
	if x == nil || x.GetKey().GetID() == "" {
		return nil
	}
	// WhatsApp names one person by number or by LID; the other one in a chat of two goes by the chat's own id, as in
	// historyReaction, so a new reaction finds the one it replaces.
	sender := v.Info.Chat
	if v.Info.IsGroup || v.Info.IsFromMe {
		sender = v.Info.Sender.ToNonAD()
	}
	return &reaction{
		Chat:      v.Info.Chat.String(),
		ID:        x.GetKey().GetID(),
		Sender:    sender.String(),
		PushName:  v.Info.PushName,
		FromMe:    v.Info.IsFromMe,
		Emoji:     variationselector.FullyQualify(x.GetText()),
		Timestamp: v.Info.Timestamp.UnixMilli(),
	}
}

// historyReaction reads a reaction a history sync carries with its message. Its key names who gave it: the participant
// in a group, else the other person in the chat.
func historyReaction(chat types.JID, x *waWeb.Reaction) reaction {
	r := reaction{FromMe: x.GetKey().GetFromMe(), Emoji: variationselector.FullyQualify(x.GetText()), Timestamp: x.GetSenderTimestampMS()}
	if !r.FromMe {
		if r.Sender = x.GetKey().GetParticipant(); r.Sender == "" {
			r.Sender = chat.String()
		}
	}
	return r
}

// describe reads one message's content; it returns the media to download, if any.
func (b *Bridge) describe(v *events.Message) (message, whatsmeow.DownloadableMessage) {
	m := message{
		ID:          v.Info.ID,
		Chat:        v.Info.Chat.String(),
		Sender:      v.Info.Sender.ToNonAD().String(),
		SenderPhone: b.phoneOf(context.Background(), v.Info.Sender),
		FromMe:      v.Info.IsFromMe,
		Timestamp:   v.Info.Timestamp.UnixMilli(),
		PushName:    v.Info.PushName,
		Kind:        "other",
	}
	msg := v.Message
	if ctx := contextInfo(msg); ctx != nil {
		m.ReplyTo = ctx.GetStanzaID()
	}
	switch {
	case msg.GetConversation() != "":
		m.Kind, m.Text = "text", msg.GetConversation()
	case msg.GetExtendedTextMessage() != nil:
		x := msg.GetExtendedTextMessage()
		m.Kind, m.Text, m.Link = "text", x.GetText(), linkOf(x)
	case msg.GetImageMessage() != nil:
		x := msg.GetImageMessage()
		m.Kind, m.Text, m.Mime, m.Size = "image", x.GetCaption(), x.GetMimetype(), x.GetFileLength()
		return m, x
	case msg.GetVideoMessage() != nil:
		x := msg.GetVideoMessage()
		m.Kind, m.Text, m.Mime, m.Size, m.Seconds = "video", x.GetCaption(), x.GetMimetype(), x.GetFileLength(), x.GetSeconds()
		return m, x
	case msg.GetAudioMessage() != nil:
		x := msg.GetAudioMessage()
		m.Kind, m.Mime, m.Size, m.Seconds = "audio", x.GetMimetype(), x.GetFileLength(), x.GetSeconds()
		if x.GetPTT() {
			m.Kind = "voice"
		}
		return m, x
	case msg.GetDocumentMessage() != nil:
		x := msg.GetDocumentMessage()
		m.Kind, m.Text, m.Mime, m.Size, m.FileName = "file", x.GetCaption(), x.GetMimetype(), x.GetFileLength(), x.GetFileName()
		return m, x
	case msg.GetStickerMessage() != nil:
		x := msg.GetStickerMessage()
		m.Kind, m.Mime, m.Size = "sticker", x.GetMimetype(), x.GetFileLength()
		return m, x
	}
	return m, nil
}

// mostImage bounds a card's picture: WhatsApp's are a few kB, and a message goes to the app in one piece.
const mostImage = 64 << 10

func linkOf(x *waE2E.ExtendedTextMessage) *link {
	url := x.GetMatchedText()
	if url == "" || x.GetTitle() == "" {
		return nil
	}
	if !strings.Contains(url, "://") {
		url = "https://" + url
	}
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return nil
	}
	l := &link{URL: url, Title: x.GetTitle(), Text: x.GetDescription()}
	if image := x.GetJPEGThumbnail(); len(image) <= mostImage {
		l.Image = image
	}
	return l
}

func contextInfo(msg *waE2E.Message) *waE2E.ContextInfo {
	switch {
	case msg.GetExtendedTextMessage() != nil:
		return msg.GetExtendedTextMessage().GetContextInfo()
	case msg.GetImageMessage() != nil:
		return msg.GetImageMessage().GetContextInfo()
	case msg.GetVideoMessage() != nil:
		return msg.GetVideoMessage().GetContextInfo()
	case msg.GetAudioMessage() != nil:
		return msg.GetAudioMessage().GetContextInfo()
	case msg.GetDocumentMessage() != nil:
		return msg.GetDocumentMessage().GetContextInfo()
	}
	return nil
}

func (b *Bridge) fetchMedia(m message, d whatsmeow.DownloadableMessage) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out := media{ID: m.ID, Chat: m.Chat}
	data, err := b.download(ctx, d)
	if err == nil {
		out.Path, err = b.saveMedia(m.ID, m.Mime, data)
	}
	if err != nil {
		out.Path, out.Error = "", err.Error()
	}
	b.emit("media", out)
}

// Go's mime table doesn't know Opus or most of WhatsApp's types, so the few it sends are spelled out.
func extension(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	switch strings.TrimSpace(base) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "audio/ogg":
		return ".ogg"
	case "audio/mp4", "audio/aac":
		return ".m4a"
	case "audio/mpeg":
		return ".mp3"
	case "application/pdf":
		return ".pdf"
	}
	return ".bin"
}

func (b *Bridge) emit(kind string, payload any) {
	if b.listener == nil {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	b.listener.OnEvent(kind, string(data))
}
