package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waMmsRetry"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/gcmutil"
	"go.mau.fi/whatsmeow/util/hkdfutil"
	"google.golang.org/protobuf/proto"
)

// Everything here is synthetic. Numbers use the +1 000 prefix, which no real line has, and nothing connects:
// pairing needs a real WhatsApp account and is never tried.
var (
	self   = types.NewJID("10000000001", types.DefaultUserServer)
	friend = types.NewJID("10000000002", types.DefaultUserServer)
	group  = types.NewJID("120363000000000001", types.GroupServer)
	lid    = types.NewJID("100000000000003", types.HiddenUserServer)
	lidPN  = types.NewJID("10000000003", types.DefaultUserServer)
)

type event struct{ kind, payload string }

type recorder struct {
	mu     sync.Mutex
	events []event
	got    chan event
}

func newRecorder() *recorder { return &recorder{got: make(chan event, 64)} }

func (r *recorder) OnEvent(kind string, payload string) {
	r.mu.Lock()
	r.events = append(r.events, event{kind, payload})
	r.mu.Unlock()
	r.got <- event{kind, payload}
}

func (r *recorder) next(t *testing.T) event {
	t.Helper()
	select {
	case e := <-r.got:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
		return event{}
	}
}

// nextOf skips events of other kinds.
func (r *recorder) nextOf(t *testing.T, kind string, into any) {
	t.Helper()
	for {
		e := r.next(t)
		if e.kind == kind {
			if err := json.Unmarshal([]byte(e.payload), into); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}

func open(t *testing.T) (*Bridge, *recorder, string) {
	t.Helper()
	dir := t.TempDir()
	r := newRecorder()
	b, err := Open(dir, r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b, r, dir
}

// pairOffline saves the device as if pairing had finished, the way whatsmeow's pair handler does, so the stores that
// need a device JID (contacts, LIDs) work without a server.
func pairOffline(t *testing.T, b *Bridge) {
	t.Helper()
	id := self
	id.Device = 7
	b.cli.Store.ID = &id
	b.cli.Store.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := b.cli.Store.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCreatesAnUnpairedStore(t *testing.T) {
	b, _, dir := open(t)
	if b.IsPaired() || b.IsConnected() || b.Account() != "" {
		t.Fatal("a new store is neither paired nor connected")
	}
	if _, err := os.Stat(filepath.Join(dir, "wa.db")); err != nil {
		t.Fatal(err)
	}
	if contacts, _ := b.Contacts(); contacts != "[]" {
		t.Fatalf("contacts = %s", contacts)
	}
	if err := b.Connect(); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("Connect without a device = %v", err)
	}
}

// offline is a network that isn't there.
type offline struct{ tries atomic.Int32 }

func (o *offline) RoundTrip(*http.Request) (*http.Response, error) {
	o.tries.Add(1)
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic: no network")}
}

// A wake can come before the phone's network is up, and WhatsApp tells of a message only once.
func TestTheFirstConnectionIsTriedAgain(t *testing.T) {
	b, r, _ := open(t)
	pairOffline(t, b)
	o := &offline{}
	b.cli.SetWebsocketHTTPClient(&http.Client{Transport: o})
	if err := b.Connect(); err != nil {
		t.Fatalf("a connection that is tried again isn't a failure: %v", err)
	}
	var s state
	r.nextOf(t, "state", &s)
	if s.State != "disconnected" {
		t.Fatalf("state %+v", s)
	}
	for until := time.Now().Add(5 * time.Second); o.tries.Load() < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("never tried again")
		}
	}
	// Letting go ends the tries; the next is due 2 seconds after the last.
	b.Disconnect()
	tried := o.tries.Load()
	time.Sleep(2500 * time.Millisecond)
	if o.tries.Load() != tried {
		t.Fatal("tried again after the disconnect")
	}
}

func TestPairingSurvivesReopening(t *testing.T) {
	dir := t.TempDir()
	b, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	pairOffline(t, b)
	b.Close()

	b, err = Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if !b.IsPaired() || b.Account() != self.User {
		t.Fatal("the reopened store lost its device")
	}
	if _, err := b.PairPhone("+1 000 000 0001"); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("PairPhone on a paired store = %v", err)
	}
	if _, err := b.LoginQR(); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("LoginQR on a paired store = %v", err)
	}
}

func TestPairPhoneRejectsNationalNumbersBeforeConnecting(t *testing.T) {
	b, _, _ := open(t)
	for _, phone := range []string{"", "12345", "000 000 000", "0 1000 000 0001"} {
		if _, err := b.PairPhone(phone); !errors.Is(err, ErrBadPhone) {
			t.Errorf("PairPhone(%q) = %v", phone, err)
		}
	}
	if b.IsConnected() {
		t.Fatal("a bad number must not open a socket")
	}
}

func TestSendingNeedsAPairedConnectedDevice(t *testing.T) {
	b, _, dir := open(t)
	if _, err := b.SendText(friend.User, "hi", nil); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("sent without a device: %v", err)
	}
	pairOffline(t, b)
	if _, err := b.SendText(friend.String(), "hi", &Quote{ID: "A1", Text: "plain"}); !errors.Is(err, whatsmeow.ErrNotConnected) {
		t.Fatalf("SendText while disconnected = %v", err)
	}
	file := filepath.Join(dir, "photo.jpg")
	os.WriteFile(file, []byte("synthetic"), 0o600)
	if _, err := b.SendMedia(friend.String(), file, "image", "image/jpeg", "", "", 0, nil); !errors.Is(err, whatsmeow.ErrNotConnected) {
		t.Fatalf("SendMedia while disconnected = %v", err)
	}
	if _, err := b.SendMedia(friend.String(), file, "sticker", "image/webp", "", "", 0, nil); err == nil {
		t.Fatal("sent a kind WhatsApp media can't carry")
	}
	if err := b.MarkRead(friend.String(), "", "3EB0000000000000000001", time.Now().UnixMilli()); err == nil {
		t.Fatal("marked read while disconnected")
	}
	if _, err := b.SendText("not a jid@", "hi", nil); err == nil {
		t.Fatal("accepted a broken JID")
	}
}

func TestMediaMessagesCarryTheUpload(t *testing.T) {
	up := whatsmeow.UploadResponse{URL: "https://example.invalid/m", DirectPath: "/m", MediaKey: []byte{1}, FileEncSHA256: []byte{2}, FileSHA256: []byte{3}, FileLength: 9}
	img := mediaMessage("image", "image/jpeg", "caption", "", 0, up).GetImageMessage()
	if img.GetCaption() != "caption" || img.GetDirectPath() != "/m" || img.GetFileLength() != 9 || img.GetMediaKey()[0] != 1 {
		t.Fatalf("image = %v", img)
	}
	voice := mediaMessage("voice", "audio/ogg; codecs=opus", "", "", 4, up).GetAudioMessage()
	if !voice.GetPTT() || voice.GetSeconds() != 4 {
		t.Fatalf("voice = %v", voice)
	}
	doc := mediaMessage("file", "application/pdf", "", "synthetic.pdf", 0, up).GetDocumentMessage()
	if doc.GetFileName() != "synthetic.pdf" || doc.Caption != nil {
		t.Fatalf("document = %v", doc)
	}
}

func incoming(id string, chat, sender types.JID, msg *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == types.GroupServer},
			ID:            id,
			PushName:      "Synthetic Friend",
			Timestamp:     time.UnixMilli(1_800_000_000_000),
		},
		Message: msg,
	}
}

func TestTextMessagesBecomeEvents(t *testing.T) {
	b, r, _ := open(t)
	b.handle(incoming("A1", friend, friend, &waE2E.Message{Conversation: proto.String("plain")}))
	b.handle(incoming("A2", group, friend, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("a reply"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("A1")},
		MatchedText: proto.String("example.invalid/a"), Title: proto.String("A page"), Description: proto.String("About it"), JPEGThumbnail: []byte{1}}}))
	b.handle(incoming("A3", friend, friend, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum()}}))

	// A person's first live message names their chat with their push name.
	var named chat
	r.nextOf(t, "chat", &named)
	if named.JID != friend.String() || named.Name != "Synthetic Friend" || named.Phone != friend.User || named.Unread != -1 {
		t.Fatalf("chat = %+v", named)
	}
	var first message
	r.nextOf(t, "message", &first)
	if first.Kind != "text" || first.Text != "plain" || first.Chat != friend.String() || first.FromMe || first.Timestamp != 1_800_000_000_000 || first.History || first.SenderPhone != friend.User {
		t.Fatalf("message = %+v", first)
	}
	var second message
	r.nextOf(t, "message", &second)
	if second.Text != "a reply" || second.Chat != group.String() || second.Sender != friend.String() || second.ReplyTo != "A1" ||
		second.Link == nil || second.Link.URL != "https://example.invalid/a" || second.Link.Title != "A page" || len(second.Link.Image) != 1 || first.Link != nil {
		t.Fatalf("group message = %+v", second)
	}
	r.mu.Lock()
	n := len(r.events)
	r.mu.Unlock()
	if n != 3 {
		t.Fatalf("a setting is no message but made %d events", n-3)
	}
}

func TestEditsAndDeletesNameTheirMessage(t *testing.T) {
	b, r, _ := open(t)
	change := func(kind waE2E.ProtocolMessage_Type, text string) *waE2E.Message {
		p := &waE2E.ProtocolMessage{Type: kind.Enum(), Key: &waCommon.MessageKey{ID: proto.String("A1")}}
		if text != "" {
			p.EditedMessage = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text)}}
		}
		return &waE2E.Message{ProtocolMessage: p}
	}
	b.handle(incoming("E1", group, friend, change(waE2E.ProtocolMessage_MESSAGE_EDIT, "better")))
	var e edited
	if r.nextOf(t, "edited", &e); e != (edited{Chat: group.String(), ID: "A1", Text: "better", Timestamp: 1_800_000_000_000, By: friend.String()}) {
		t.Fatalf("edited = %+v", e)
	}
	mine := incoming("E2", friend, self, change(waE2E.ProtocolMessage_REVOKE, ""))
	mine.Info.IsFromMe = true
	b.handle(mine)
	var d deleted
	if r.nextOf(t, "deleted", &d); d != (deleted{Chat: friend.String(), ID: "A1", By: "me"}) {
		t.Fatalf("deleted = %+v", d)
	}
	r.mu.Lock()
	n := len(r.events)
	r.mu.Unlock()
	if n != 2 {
		t.Fatalf("a change isn't a message: %d events", n)
	}
	if err := b.Edit(friend.String(), "A1", "x"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("edited without a device: %v", err)
	}
	if err := b.Delete(friend.String(), "A1"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("deleted without a device: %v", err)
	}
}

func TestReactionsComeAndGo(t *testing.T) {
	b, r, _ := open(t)
	react := func(emoji string) *waE2E.Message {
		return &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: &waCommon.MessageKey{ID: proto.String("A1")}, Text: proto.String(emoji)}}
	}
	b.handle(incoming("R1", group, friend, react("❤")))
	b.handle(incoming("R2", group, friend, react("")))
	want := reaction{Chat: group.String(), ID: "A1", Sender: friend.String(), PushName: "Synthetic Friend", Emoji: "❤️", Timestamp: 1_800_000_000_000}
	for _, emoji := range []string{"❤️", ""} {
		var got reaction
		want.Emoji = emoji
		if r.nextOf(t, "reaction", &got); got != want {
			t.Fatalf("reaction = %+v", got)
		}
	}
	if err := b.React(friend.String(), "", "A1", "👍"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("reacted without a device: %v", err)
	}
}

func TestRepliesCarryWhatTheyAnswer(t *testing.T) {
	to := &waE2E.ContextInfo{StanzaID: proto.String("A1")}
	for _, kind := range []string{"image", "video", "voice", "file"} {
		msg := mediaMessage(kind, "synthetic/type", "", "", 0, whatsmeow.UploadResponse{})
		if answer(msg, to); contextInfo(msg).GetStanzaID() != "A1" {
			t.Fatalf("%s doesn't say what it answers", kind)
		}
	}
	msg := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("a reply")}}
	if answer(msg, to); contextInfo(msg).GetStanzaID() != "A1" {
		t.Fatal("a text doesn't say what it answers")
	}
}

func TestLiveMediaIsDownloadedAfterItsMessage(t *testing.T) {
	b, r, dir := open(t)
	b.download = func(_ context.Context, msg whatsmeow.DownloadableMessage) ([]byte, error) {
		if _, ok := msg.(*waE2E.AudioMessage); ok {
			return []byte("OggS synthetic"), nil
		}
		return nil, errors.New("synthetic media server down")
	}
	b.handle(incoming("V1", group, friend, &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
		Mimetype: proto.String("audio/ogg; codecs=opus"), Seconds: proto.Uint32(4), PTT: proto.Bool(true)}}))
	var voice message
	r.nextOf(t, "message", &voice)
	if voice.Kind != "voice" || voice.Seconds != 4 || !voice.Media {
		t.Fatalf("voice = %+v", voice)
	}
	var got media
	r.nextOf(t, "media", &got)
	if got.ID != "V1" || got.Path != filepath.Join(dir, "media", "V1.ogg") {
		t.Fatalf("media = %+v", got)
	}
	if data, _ := os.ReadFile(got.Path); string(data) != "OggS synthetic" {
		t.Fatal("voice note not written")
	}

	b.handle(incoming("I1", group, friend, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Mimetype: proto.String("image/jpeg"), Caption: proto.String("caption")}}))
	var img message
	r.nextOf(t, "message", &img)
	if img.Kind != "image" || img.Text != "caption" {
		t.Fatalf("image = %+v", img)
	}
	var failed media
	r.nextOf(t, "media", &failed)
	if failed.ID != "I1" || failed.Path != "" || failed.Error == "" {
		t.Fatalf("a failed download must say so: %+v", failed)
	}
}

func TestHistorySyncBringsChatsAndMessages(t *testing.T) {
	b, r, _ := open(t)
	pairOffline(t, b)
	web := &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(friend.String()), FromMe: proto.Bool(false), ID: proto.String("H1")},
		Message:          &waE2E.Message{Conversation: proto.String("from before")},
		MessageTimestamp: proto.Uint64(1_700_000_000),
		Reactions: []*waWeb.Reaction{
			{Key: &waCommon.MessageKey{FromMe: proto.Bool(true)}, Text: proto.String("👍"), SenderTimestampMS: proto.Int64(5)},
			{Key: &waCommon.MessageKey{FromMe: proto.Bool(false)}, Text: proto.String("❤️")},
		},
	}
	photo := &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(friend.String()), FromMe: proto.Bool(true), ID: proto.String("H2")},
		Message:          &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}},
		MessageTimestamp: proto.Uint64(1_700_000_001),
	}
	b.handle(&events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{
		{ID: proto.String(friend.String()), ConversationTimestamp: proto.Uint64(1_700_000_001), UnreadCount: proto.Uint32(3),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: web}, {Message: photo}}},
		{ID: proto.String(group.String()), Name: proto.String("Synthetic group"), ConversationTimestamp: proto.Uint64(1_700_000_100)},
		{ID: proto.String("")},
	}}})
	var c chat
	r.nextOf(t, "chat", &c)
	if c.JID != friend.String() || c.Unread != 3 || c.LastMs != 1_700_000_001_000 || c.Phone != friend.User || c.Group {
		t.Fatalf("chat = %+v", c)
	}
	var m message
	r.nextOf(t, "message", &m)
	if m.ID != "H1" || m.Text != "from before" || !m.History || m.Timestamp != 1_700_000_000_000 {
		t.Fatalf("history message = %+v", m)
	}
	if len(m.Reactions) != 2 || !m.Reactions[0].FromMe || m.Reactions[0].Emoji != "👍" || m.Reactions[1].Sender != friend.String() {
		t.Fatalf("history reactions = %+v", m.Reactions)
	}
	var p message
	r.nextOf(t, "message", &p)
	if p.ID != "H2" || !p.FromMe || p.Kind != "image" || p.Media {
		t.Fatalf("history media isn't downloaded: %+v", p)
	}
	var g chat
	r.nextOf(t, "chat", &g)
	if g.Name != "Synthetic group" || !g.Group {
		t.Fatalf("group = %+v", g)
	}
}

// A photo from before is fetched when it's wanted, from what its message said. WhatsApp's servers drop files after some
// weeks; the person's phone then puts it back.
func TestOldMediaIsFetchedWhenWanted(t *testing.T) {
	b, r, dir := open(t)
	pairOffline(t, b)
	key := make([]byte, 32)
	photo := incoming("OLD1", group, friend, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Mimetype: proto.String("image/jpeg"), DirectPath: proto.String("/old"), MediaKey: key, JPEGThumbnail: []byte("synthetic thumbnail")}})
	b.onMessage(photo, true)
	var m message
	r.nextOf(t, "message", &m)
	if m.Media || m.Source == "" {
		t.Fatalf("history photo = %+v", m)
	}
	b.download = func(_ context.Context, msg whatsmeow.DownloadableMessage) ([]byte, error) {
		if msg.GetDirectPath() == "/old" {
			return nil, whatsmeow.ErrMediaDownloadFailedWith410
		}
		return []byte("from " + msg.GetDirectPath()), nil
	}
	answer := func(result waMmsRetry.MediaRetryNotification_ResultType) {
		b.requestMedia = func(_ context.Context, info *types.MessageInfo, _ []byte) error {
			if info.ID != "OLD1" || info.Chat != group || info.Sender != friend || !info.IsGroup {
				t.Errorf("asked the phone for %+v", info)
			}
			plain, err := proto.Marshal(&waMmsRetry.MediaRetryNotification{StanzaID: proto.String("OLD1"), DirectPath: proto.String("/new"), Result: &result})
			if err != nil {
				return err
			}
			iv := make([]byte, 12)
			sealed, err := gcmutil.Encrypt(hkdfutil.SHA256(key, nil, []byte("WhatsApp Media Retry Notification"), 32), iv, plain, []byte("OLD1"))
			b.handle(&events.MediaRetry{MessageID: "OLD1", Ciphertext: sealed, IV: iv})
			return err
		}
	}
	answer(waMmsRetry.MediaRetryNotification_SUCCESS)
	path, err := b.FetchMedia(m.Chat, m.ID, m.Mime, m.Source)
	if data, _ := os.ReadFile(path); err != nil || string(data) != "from /new" || path != filepath.Join(dir, "media", "OLD1.jpg") {
		t.Fatalf("fetched %q %q: %v", path, data, err)
	}
	answer(waMmsRetry.MediaRetryNotification_NOT_FOUND)
	if _, err := b.FetchMedia(m.Chat, m.ID, m.Mime, m.Source); !errors.Is(err, ErrMediaGone) {
		t.Fatalf("the phone doesn't have it either: %v", err)
	}
}

func TestReadOnAnotherDeviceIsReported(t *testing.T) {
	b, r, _ := open(t)
	b.handle(&events.Receipt{
		MessageSource: types.MessageSource{Chat: friend, Sender: self, IsFromMe: true},
		MessageIDs:    []types.MessageID{"R1", "R2"},
		Type:          types.ReceiptTypeRead,
	})
	b.handle(&events.Receipt{MessageSource: types.MessageSource{Chat: friend, Sender: friend}, MessageIDs: []types.MessageID{"R3"}, Type: types.ReceiptTypeRead})
	var got read
	r.nextOf(t, "read", &got)
	if got.Chat != friend.String() || got.ID != "R2" {
		t.Fatalf("read = %+v", got)
	}
	var theirs seen
	if r.nextOf(t, "seen", &theirs); theirs.Chat != friend.String() || theirs.Sender != friend.String() || len(theirs.IDs) != 1 || theirs.IDs[0] != "R3" {
		t.Fatalf("seen = %+v", theirs)
	}
}

func TestPairingOutcomesAndConnectionState(t *testing.T) {
	b, r, _ := open(t)
	b.handle(&events.PairSuccess{ID: self})
	var p paired
	r.nextOf(t, "paired", &p)
	if p.Account != self.User {
		t.Fatalf("paired = %+v", p)
	}
	b.handle(&events.PairError{Error: errors.New("synthetic")})
	var f pairFailed
	r.nextOf(t, "pair_failed", &f)
	b.handle(&events.LoggedOut{})
	var s state
	r.nextOf(t, "state", &s)
	if s.State != "logged_out" {
		t.Fatalf("state = %+v", s)
	}
}

func TestContactsCarryTheirNumberAlsoBehindALID(t *testing.T) {
	b, _, _ := open(t)
	pairOffline(t, b)
	ctx := context.Background()
	s := b.cli.Store
	if err := s.Contacts.PutContactName(ctx, friend, "Synthetic", "Synthetic Friend"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Contacts.PutPushName(ctx, lid, "Pushed Name"); err != nil {
		t.Fatal(err)
	}
	if err := s.LIDs.PutLIDMapping(ctx, lid, lidPN); err != nil {
		t.Fatal(err)
	}
	var contacts []contact
	raw, err := b.Contacts()
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(raw), &contacts)
	byJID := map[string]contact{}
	for _, c := range contacts {
		byJID[c.JID] = c
	}
	if c := byJID[friend.String()]; c.Name != "Synthetic Friend" || c.Phone != friend.User {
		t.Fatalf("friend = %+v", c)
	}
	if c := byJID[lid.String()]; c.Name != "Pushed Name" || c.Phone != lidPN.User {
		t.Fatalf("LID contact = %+v", c)
	}
	if b.nameOf(friend) != "Synthetic Friend" {
		t.Fatal("nameOf missed the contact")
	}
}

// asks records the bridge's history requests to the phone.
type asks chan *types.MessageInfo

func (a asks) next(t *testing.T) *types.MessageInfo {
	t.Helper()
	select {
	case info := <-a:
		return info
	case <-time.After(5 * time.Second):
		t.Fatal("no history request")
		return nil
	}
}

func (a asks) none(t *testing.T) {
	t.Helper()
	select {
	case info := <-a:
		t.Fatalf("unexpected history request before %s", info.ID)
	default:
	}
}

func onDemand(chat types.JID, msgs ...*waWeb.WebMessageInfo) *events.HistorySync {
	c := &waHistorySync.Conversation{ID: proto.String(chat.String())}
	for _, m := range msgs {
		c.Messages = append(c.Messages, &waHistorySync.HistorySyncMsg{Message: m})
	}
	return &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum(), Conversations: []*waHistorySync.Conversation{c}}}
}

func webMessage(chat types.JID, id string, fromMe bool, seconds uint64) *waWeb.WebMessageInfo {
	return &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(fromMe), ID: proto.String(id)},
		Message:          &waE2E.Message{Conversation: proto.String("synthetic")},
		MessageTimestamp: proto.Uint64(seconds),
	}
}

func TestOlderHistoryIsAskedOfThePhone(t *testing.T) {
	b, r, _ := open(t)
	pairOffline(t, b)
	asked := make(asks, 8)
	b.requestHistory = func(_ context.Context, before *types.MessageInfo, count int) error {
		if count != requestSize {
			t.Errorf("asked for %d", count)
		}
		asked <- before
		return nil
	}
	b.wait = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	b.settle = 0
	status := types.NewJID("status", types.BroadcastServer)
	b.handle(&events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{
		{ID: proto.String(friend.String()), ConversationTimestamp: proto.Uint64(1_700_000_002), UnreadCount: proto.Uint32(2),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: webMessage(friend, "H2", false, 1_700_000_002)}, {Message: webMessage(friend, "H1", true, 1_700_000_001)}}},
		{ID: proto.String(group.String()), ConversationTimestamp: proto.Uint64(1_700_000_100)},
		{ID: proto.String(status.String()), ConversationTimestamp: proto.Uint64(1_700_000_200),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: webMessage(status, "S1", false, 1_700_000_200)}}},
	}}})

	// Connected: the phone is asked for what came before the chat's oldest message. The group has no message to
	// start from, and status updates aren't asked for.
	b.handle(&events.Connected{})
	if got := asked.next(t); got.Chat != friend || got.ID != "H1" || !got.IsFromMe || got.Timestamp.Unix() != 1_700_000_001 {
		t.Fatalf("asked before %+v", got)
	}
	b.handle(&events.Disconnected{})
	asked.none(t)

	// Unanswered, it isn't asked again until askAgain has passed.
	b.backfill(context.Background())
	asked.none(t)

	// The answer brings older messages, keeps the unread count, and the next request starts from them.
	for {
		var c chat
		r.nextOf(t, "chat", &c)
		if c.JID == status.String() {
			break
		}
	}
	b.handle(onDemand(friend, webMessage(friend, "H0", false, 1_700_000_000)))
	var c chat
	r.nextOf(t, "chat", &c)
	if c.JID != friend.String() || c.Unread != -1 {
		t.Fatalf("answer's chat = %+v", c)
	}
	var m message
	r.nextOf(t, "message", &m)
	if m.ID != "H0" || !m.History {
		t.Fatalf("answer's message = %+v", m)
	}
	b.backfill(context.Background())
	if got := asked.next(t); got.ID != "H0" {
		t.Fatalf("asked before %s", got.ID)
	}

	// An answer with nothing older ends the chat's history.
	b.handle(onDemand(friend))
	b.backfill(context.Background())
	asked.none(t)
}

func TestHistoryRequestsStopAtTheCapAndAfterUnansweredOnes(t *testing.T) {
	b, _, _ := open(t)
	pairOffline(t, b)
	asked := make(asks, 8)
	b.requestHistory = func(_ context.Context, before *types.MessageInfo, _ int) error {
		asked <- before
		return nil
	}
	b.wait = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	b.handle(incoming("A1", friend, friend, &waE2E.Message{Conversation: proto.String("synthetic")}))
	for i := 0; i < maxUnanswered; i++ {
		b.backfill(context.Background())
		if got := asked.next(t); got.ID != "A1" {
			t.Fatalf("asked before %s", got.ID)
		}
		// The phone stays silent past askAgain.
		if _, err := b.db.Exec(`UPDATE bridge_history SET asked_at = ?`, time.Now().Add(-askAgain-time.Minute).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	b.backfill(context.Background())
	asked.none(t)

	if _, err := b.db.Exec(`UPDATE bridge_history SET unanswered = 0, count = ?`, backfillCap); err != nil {
		t.Fatal(err)
	}
	b.backfill(context.Background())
	asked.none(t)
}
