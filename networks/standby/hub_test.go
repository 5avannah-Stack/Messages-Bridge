package standby

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestNetworkEventsFillTheStore(t *testing.T) {
	e := newEnv(t, true)
	n := e.net()
	n.event("chat", map[string]any{"id": testChat, "name": "Test Person", "phone": testOther, "group": false, "lastMs": 1000, "unread": 2})
	n.event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "pushName": "Test Person",
		"timestamp": 900, "kind": "text", "text": "old", "history": true})
	n.event("message", map[string]any{"id": "M2", "chat": testChat, "sender": testChat, "timestamp": 2000, "kind": "image",
		"text": "caption", "media": true, "replyTo": "M1"})
	n.event("message", map[string]any{"id": "M3", "chat": testChat, "timestamp": 2100, "kind": "reaction"})
	n.event("message", map[string]any{"id": "M2", "chat": testChat, "timestamp": 2000, "kind": "image"}) // a repeat
	// A history sync's chat with unread -1 keeps the count.
	n.event("chat", map[string]any{"id": testChat, "lastMs": 500, "unread": -1})

	msgs := e.rec.all("message")
	if len(msgs) != 3 {
		t.Fatalf("message events = %d, want 3 (no repeat)", len(msgs))
	}
	if m := msgs[1].(Message); m.Kind != "image" || m.Text != "caption" || m.ReplyTo != "M1" || m.Network != "whatsapp" {
		t.Fatalf("live message = %+v", m)
	}
	if m := msgs[2].(Message); m.Kind != "other" {
		t.Fatalf("unknown kind = %q, want other", m.Kind)
	}
	// One chat event per chat report, plus one for each live message (its unread and last activity moved).
	if chats := e.rec.all("chat"); len(chats) != 4 {
		t.Fatalf("chat events = %d, want 4", len(chats))
	}
	c, _, _ := e.store.Chat("whatsapp", testChat)
	if c.Name != "Test Person" || c.Unread != 4 || c.LastMs != 2100 || !c.EndToEnd {
		t.Fatalf("stored chat = %+v", c)
	}

	n.event("read", map[string]any{"chat": testChat, "id": "M2"})
	reads := e.rec.all("read")
	if len(reads) != 1 || reads[0].(ReadEvent) != (ReadEvent{Network: "whatsapp", Chat: testChat, MessageID: "M2"}) {
		t.Fatalf("read events = %+v", reads)
	}
	if c, _, _ := e.store.Chat("whatsapp", testChat); c.Unread != 0 {
		t.Fatalf("unread after a read elsewhere = %d", c.Unread)
	}
	page, err := e.hub.History("whatsapp", testChat, 0, "", 0)
	if err != nil || len(page.Messages) != 3 || page.Messages[0].ID != "M3" || page.More {
		t.Fatalf("history = %+v, %v", page, err)
	}
}

func TestLogin(t *testing.T) {
	e := newEnv(t, false)
	if a := e.hub.Accounts()[0]; a.Linked || a.State != StateLoggedOut {
		t.Fatalf("account before login = %+v", a)
	}
	step, err := e.hub.StartLogin("whatsapp")
	if err != nil || step != (LoginStep{Network: "whatsapp", Type: LoginQR, QR: "qr-1"}) {
		t.Fatalf("startLogin = %+v, %v", step, err)
	}
	n := e.net()
	n.event("qr", map[string]any{"code": "qr-2", "timeoutMs": 20000})
	n.mu.Lock()
	n.linked = true
	n.mu.Unlock()
	n.event("paired", map[string]any{"account": testSelf})
	logins := e.rec.all("login")
	if len(logins) != 2 || logins[0].(LoginStep).QR != "qr-2" || logins[1].(LoginStep).Type != LoginComplete {
		t.Fatalf("login events = %+v", logins)
	}
	// The new device connects for the history that follows, and stays: it isn't on standby.
	e.waitState(StateConnected)
	a := e.hub.Accounts()[0]
	if !a.Linked || a.AccountID != testSelf+"@s.whatsapp.net" || a.Phone != testSelf || !a.Connected {
		t.Fatalf("account after login = %+v", a)
	}
	if _, err := e.hub.StartLogin("whatsapp"); code(err) != CodeBadRequest {
		t.Fatalf("second login: %v", err)
	}
}

func TestLoginFails(t *testing.T) {
	e := newEnv(t, false)
	if _, err := e.hub.StartLogin("whatsapp"); err != nil {
		t.Fatal(err)
	}
	e.net().event("qr_done", map[string]any{"result": "timeout"})
	logins := e.rec.all("login")
	if len(logins) != 1 || logins[0].(LoginStep) != (LoginStep{Network: "whatsapp", Type: LoginFailed, Error: "timeout"}) {
		t.Fatalf("login events = %+v", logins)
	}
	// A cancelled login reports nothing more.
	e.hub.StartLogin("whatsapp")
	e.hub.CancelLogin("whatsapp")
	e.net().event("qr", map[string]any{"code": "late"})
	if len(e.rec.all("login")) != 1 {
		t.Fatal("a cancelled login still pushed a step")
	}
}

func TestSend(t *testing.T) {
	e := newEnv(t, true)
	if err := e.hub.Send("whatsapp", testChat, Draft{Text: "hello", LocalID: "local-1"}); err != nil {
		t.Fatal(err)
	}
	e.waitFor("send event", func() bool { return len(e.rec.all("send")) == 1 })
	res := e.rec.all("send")[0].(SendResult)
	if res != (SendResult{LocalID: "local-1", Network: "whatsapp", Chat: testChat, ID: "SENTA", OK: true}) {
		t.Fatalf("send event = %+v", res)
	}
	msgs := e.rec.all("message")
	if len(msgs) != 1 {
		t.Fatalf("message events = %d", len(msgs))
	}
	if m := msgs[0].(Message); !m.FromMe || m.LocalID != "local-1" || m.ID != "SENTA" || m.Sender != testSelf+"@s.whatsapp.net" || m.Text != "hello" {
		t.Fatalf("sent message = %+v", m)
	}
	// The chat follows its sent message, with the new last activity and preview.
	chats := e.rec.all("chat")
	if len(chats) != 1 {
		t.Fatalf("chat events = %d", len(chats))
	}
	if c := chats[0].(Chat); c.ID != testChat || c.LastMs != msgs[0].(Message).Timestamp || c.Preview != "hello" || !c.PreviewFromMe {
		t.Fatalf("chat after send = %+v", c)
	}
	if err := e.hub.Send("whatsapp", testChat, Draft{Text: "again", LocalID: "local-1"}); code(err) != CodeBadRequest {
		t.Fatalf("reused localId: %v", err)
	}
	for _, bad := range [][3]string{{"", "x", "l"}, {testChat, "", "l"}, {testChat, "x", ""}} {
		if err := e.hub.Send("whatsapp", bad[0], Draft{Text: bad[1], LocalID: bad[2]}); code(err) != CodeBadRequest {
			t.Fatalf("send %q: %v", bad, err)
		}
	}
	if err := e.hub.Send("instagram", testChat, Draft{Text: "x", LocalID: "l"}); code(err) != CodeUnknownNetwork {
		t.Fatalf("unknown network: %v", err)
	}
}

func TestSendOffline(t *testing.T) {
	e := newEnv(t, true)
	e.net().connectErr = errOffline
	e.hub.sendWait = 300 * time.Millisecond
	if err := e.hub.Send("whatsapp", testChat, Draft{Text: "hello", LocalID: "local-1"}); err != nil {
		t.Fatal(err)
	}
	e.waitFor("send event", func() bool { return len(e.rec.all("send")) == 1 })
	if res := e.rec.all("send")[0].(SendResult); res.OK || res.Error != "offline" {
		t.Fatalf("send event = %+v", res)
	}
	if e.state() != StateTransientDisconnect {
		t.Fatalf("state = %s", e.state())
	}
}

func TestSendNotLoggedIn(t *testing.T) {
	e := newEnv(t, false)
	if err := e.hub.Send("whatsapp", testChat, Draft{Text: "hello", LocalID: "local-1"}); code(err) != CodeNotLoggedIn {
		t.Fatalf("send: %v", err)
	}
	if err := e.hub.Connect("whatsapp"); code(err) != CodeNotLoggedIn {
		t.Fatalf("connect: %v", err)
	}
}

func TestInterruptedSend(t *testing.T) {
	e := newEnv(t, true)
	must(t, e.store.PutSend("whatsapp", "local-9", testChat, sendQueued, "", "", 1))
	e.hub.Close()
	e.store.Close()
	e.rec = &recorder{}
	e.link = true
	e.open()
	sends := e.rec.all("send")
	if len(sends) != 1 || sends[0].(SendResult) != (SendResult{LocalID: "local-9", Network: "whatsapp", Chat: testChat, Error: "interrupted"}) {
		t.Fatalf("send events = %+v", sends)
	}
}

// A chat through this computer has what one through the server has: what people give a message, answers, and files both
// ways.
func TestReactions(t *testing.T) {
	e := newEnv(t, true)
	n := e.net()
	n.event("reaction", map[string]any{"id": "M1", "chat": testChat, "sender": "early", "emoji": "🎉", "timestamp": 900})
	n.event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "pushName": "Test Person", "timestamp": 1000, "kind": "text", "text": "hi",
		"reactions": []map[string]any{{"sender": testChat, "emoji": "👍", "timestamp": 1100}}})
	if m := e.rec.all("message")[0].(Message); len(m.Reactions) != 2 || m.Reactions[1].SenderName != "Test Person" {
		t.Fatalf("reactions with the message = %+v", m.Reactions)
	}
	n.event("reaction", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "emoji": "", "timestamp": 1200})
	n.event("reaction", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "emoji": "👍", "timestamp": 1100}) // an older copy
	changed := e.rec.all("messageChanged")
	if len(changed) != 1 || len(changed[0].(Message).Reactions) != 1 {
		t.Fatalf("after one was taken back: %+v", changed)
	}

	if err := e.hub.React("whatsapp", testChat, "M1", "❤️"); err != nil {
		t.Fatal(err)
	}
	changed = e.rec.all("messageChanged")
	if last := changed[len(changed)-1].(Message).Reactions; len(last) != 2 || !last[1].FromMe || last[1].Emoji != "❤️" {
		t.Fatalf("own reaction = %+v", last)
	}
	e.clock.advance(time.Second)
	if err := e.hub.React("whatsapp", testChat, "M1", ""); err != nil {
		t.Fatal(err)
	}
	if want := []string{"M1 ❤️", "M1 -❤️"}; !slices.Equal(n.reacted, want) {
		t.Fatalf("the network got %q", n.reacted)
	}
	if m, _, _ := e.store.Message("whatsapp", testChat, "M1"); len(m.Reactions) != 1 {
		t.Fatalf("own one taken back: %+v", m.Reactions)
	}
	n.reactErr = errOffline
	before := len(e.rec.all("messageChanged"))
	if err := e.hub.React("whatsapp", testChat, "M1", "👍"); err == nil || len(e.rec.all("messageChanged")) != before {
		t.Fatalf("a refused reaction: %v", err)
	}
}

func TestMedia(t *testing.T) {
	e := newEnv(t, true)
	n := e.net()
	n.event("message", map[string]any{"id": "P1", "chat": testChat, "sender": testChat, "timestamp": 1000, "kind": "image", "mime": "image/jpeg", "history": true, "source": "where"})
	n.event("message", map[string]any{"id": "P2", "chat": testChat, "sender": testChat, "timestamp": 1001, "kind": "image", "history": true})
	if got := e.rec.all("message"); got[0].(Message).Media != MediaAway || got[1].(Message).Media != MediaGone {
		t.Fatalf("media = %+v", got)
	}
	n.media = filepath.Join(e.dir, "P1.jpg")
	must(t, os.WriteFile(n.media, []byte("synthetic"), 0o600))
	for range 2 {
		f, err := e.hub.Media("whatsapp", testChat, "P1")
		if err != nil || f != (MediaFile{Path: n.media, Mime: "image/jpeg"}) {
			t.Fatalf("media = %+v, %v", f, err)
		}
	}
	if !slices.Equal(n.fetched, []string{"where"}) {
		t.Fatalf("fetched %q, want once", n.fetched)
	}
	if changed := e.rec.all("messageChanged"); len(changed) != 1 || changed[0].(Message).Media != MediaReady {
		t.Fatalf("changed = %+v", changed)
	}
	if _, err := e.hub.Media("whatsapp", testChat, "P2"); code(err) != CodeGone {
		t.Fatalf("no source: %v", err)
	}
	// A later copy of the message can say where its file is.
	n.event("message", map[string]any{"id": "P2", "chat": testChat, "sender": testChat, "timestamp": 1001, "kind": "image", "history": true, "source": "lost"})
	n.fetchErr = ErrGone
	if _, err := e.hub.Media("whatsapp", testChat, "P2"); code(err) != CodeGone || len(n.fetched) != 2 {
		t.Fatalf("lost: %v, %q", err, n.fetched)
	}
}

func TestSendFileAndAnswer(t *testing.T) {
	e := newEnv(t, true)
	n := e.net()
	n.event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "timestamp": 1000, "kind": "text", "text": "hi"})
	if err := e.hub.Send("whatsapp", testChat, Draft{Text: "x", LocalID: "l", ReplyTo: "nope"}); code(err) != CodeBadRequest {
		t.Fatalf("answer to nothing: %v", err)
	}
	if err := e.hub.Send("whatsapp", testChat, Draft{LocalID: "l", File: &File{Kind: "program"}}); code(err) != CodeBadRequest {
		t.Fatalf("unknown kind: %v", err)
	}
	path := filepath.Join(t.TempDir(), "photo.jpg")
	must(t, os.WriteFile(path, []byte("synthetic"), 0o600))
	must(t, e.hub.Send("whatsapp", testChat, Draft{Text: "look", LocalID: "l", ReplyTo: "M1", File: &File{Path: path, Kind: "image", Mime: "image/jpeg", Name: "photo.jpg"}}))
	e.waitFor("send event", func() bool { return len(e.rec.all("send")) == 1 })
	if !slices.Equal(n.sent, []string{"look + photo.jpg > M1"}) {
		t.Fatalf("the network got %q", n.sent)
	}
	must(t, os.Remove(path)) // the app's own copy
	m := e.rec.all("message")[1].(Message)
	if m.Kind != "image" || m.Text != "look" || m.ReplyTo != "M1" || m.Media != MediaReady || m.Size != 9 {
		t.Fatalf("sent message = %+v", m)
	}
	f, err := e.hub.Media("whatsapp", testChat, m.ID)
	if data, readErr := os.ReadFile(f.Path); err != nil || readErr != nil || string(data) != "synthetic" {
		t.Fatalf("own photo = %+v, %v %v", f, err, readErr)
	}
}

func TestMarkRead(t *testing.T) {
	e := newEnv(t, true)
	n := e.net()
	n.event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "timestamp": 1000, "kind": "text"})
	if err := e.hub.MarkRead("whatsapp", testChat, "nope"); code(err) != CodeBadRequest {
		t.Fatalf("unknown message: %v", err)
	}
	before := len(e.rec.all("chat"))
	if err := e.hub.MarkRead("whatsapp", testChat, "M1"); err != nil {
		t.Fatal(err)
	}
	chats := e.rec.all("chat")
	if len(chats) != before+1 || chats[len(chats)-1].(Chat).Unread != 0 {
		t.Fatalf("chat events after read = %+v", chats)
	}
	e.waitFor("read receipt", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return len(n.read) == 1 && n.read[0] == "M1"
	})
}

func TestLogout(t *testing.T) {
	e := newEnv(t, true)
	must(t, e.hub.SetStandby("whatsapp", true))
	e.net().event("chat", map[string]any{"id": testChat, "unread": 1})
	keep := filepath.Join(e.dir, "whatsapp", "wa.db")
	must(t, os.WriteFile(keep, []byte("keys"), 0o600))
	old := e.net()
	if err := e.hub.Logout("whatsapp"); err != nil {
		t.Fatal(err)
	}
	if !old.loggedOut || !old.closed {
		t.Fatal("the network wasn't logged out and closed")
	}
	if _, err := os.Stat(keep); !os.IsNotExist(err) {
		t.Fatal("the network's folder survived the logout")
	}
	if chats, _ := e.hub.Chats("whatsapp", 0, 0); len(chats) != 0 {
		t.Fatal("chats survived the logout")
	}
	a := e.hub.Accounts()[0]
	if a.Linked || a.Standby || a.State != StateLoggedOut {
		t.Fatalf("account after logout = %+v", a)
	}
	// What the old device reports afterwards is dropped.
	old.event("chat", map[string]any{"id": testChat})
	if chats, _ := e.hub.Chats("whatsapp", 0, 0); len(chats) != 0 {
		t.Fatal("the old device's event reached the store")
	}
}

func TestLogoutNetworkFails(t *testing.T) {
	e := newEnv(t, true)
	e.net().logoutErr = errOffline
	if err := e.hub.Logout("whatsapp"); code(err) != CodeOffline {
		t.Fatalf("logout: %v", err)
	}
	if e.hub.Accounts()[0].Linked {
		t.Fatal("still linked here after a logout the network missed")
	}
}

// Off standby, a network stays connected while the helper runs.
func TestOffStandbyStaysConnected(t *testing.T) {
	e := newEnv(t, true)
	e.hub.tick()
	e.waitState(StateConnected)
	e.clock.advance(48 * time.Hour)
	e.hub.tick()
	if e.state() != StateConnected || e.net().connectCount() != 1 {
		t.Fatalf("state %s after %d connects", e.state(), e.net().connectCount())
	}
	// Taking it off standby after it was on connects it at once.
	must(t, e.hub.SetStandby("whatsapp", true))
	e.waitState(StateSleeping)
	must(t, e.hub.SetStandby("whatsapp", false))
	e.waitState(StateConnected)
}

func TestStandbyTiming(t *testing.T) {
	e := newEnv(t, true)
	must(t, e.hub.SetStandby("whatsapp", true))
	n := e.net()

	// Never connected: the daily keepalive is due at once, and lets go after HoldRequest.
	e.hub.tick()
	e.waitState(StateConnected)
	e.clock.advance(HoldRequest - time.Second)
	e.hub.tick()
	if e.state() != StateConnected {
		t.Fatalf("let go early: %s", e.state())
	}
	e.clock.advance(2 * time.Second)
	e.hub.tick()
	e.waitState(StateSleeping)

	// Quiet until 24 hours after it last connected.
	e.clock.advance(Keepalive - HoldRequest - time.Minute)
	e.hub.tick()
	if e.state() != StateSleeping || n.connectCount() != 1 {
		t.Fatalf("connected before the keepalive was due: %s", e.state())
	}
	e.clock.advance(2 * time.Minute)
	e.hub.tick()
	e.waitState(StateConnected)
	e.clock.advance(HoldRequest + time.Second)
	e.hub.tick()
	e.waitState(StateSleeping)

	// connect holds it for HoldRequest from the last request.
	must(t, e.hub.Connect("whatsapp"))
	e.waitState(StateConnected)
	e.clock.advance(90 * time.Second)
	must(t, e.hub.Connect("whatsapp"))
	e.clock.advance(90 * time.Second)
	e.hub.tick()
	if e.state() != StateConnected {
		t.Fatalf("a second connect didn't extend the hold: %s", e.state())
	}
	e.clock.advance(31 * time.Second)
	e.hub.tick()
	e.waitState(StateSleeping)

	// A send connects it too.
	must(t, e.hub.Send("whatsapp", testChat, Draft{Text: "hi", LocalID: "local-1"}))
	e.waitFor("send event", func() bool { return len(e.rec.all("send")) == 1 })
	if res := e.rec.all("send")[0].(SendResult); !res.OK {
		t.Fatalf("send on standby = %+v", res)
	}
	e.clock.advance(HoldRequest + time.Second)
	e.hub.tick()
	e.waitState(StateSleeping)
}

func TestStandbyKeepaliveOffline(t *testing.T) {
	e := newEnv(t, true)
	must(t, e.hub.SetStandby("whatsapp", true))
	n := e.net()
	n.connectErr = errOffline
	e.hub.tick()
	e.waitState(StateTransientDisconnect)
	// Retried while the keepalive's hold lasts...
	e.clock.advance(retryConnect)
	e.hub.tick()
	e.waitFor("a retry", func() bool { return n.connectCount() == 2 })
	e.waitState(StateTransientDisconnect)
	e.clock.advance(HoldRequest)
	e.hub.tick()
	e.waitState(StateSleeping)
	// ...then not again until keepaliveRetry has passed.
	connects := n.connectCount()
	e.clock.advance(10 * time.Minute)
	e.hub.tick()
	if n.connectCount() != connects {
		t.Fatal("an offline keepalive retried too soon")
	}
	n.mu.Lock()
	n.connectErr = nil
	n.mu.Unlock()
	e.clock.advance(keepaliveRetry)
	e.hub.tick()
	e.waitState(StateConnected)
}

// The network losing its connection on its own isn't sleep; the hub's own disconnect is.
func TestStateNames(t *testing.T) {
	e := newEnv(t, true)
	e.hub.tick()
	e.waitState(StateConnected)
	e.net().event("state", map[string]any{"state": "disconnected"})
	if e.state() != StateTransientDisconnect {
		t.Fatalf("state = %s", e.state())
	}
	e.net().event("state", map[string]any{"state": "logged_out", "reason": "unlinked"})
	if a := e.hub.Accounts()[0]; a.State != StateBadCredentials || a.Error != "unlinked" {
		t.Fatalf("account = %+v", a)
	}
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standby.lock")
	unlock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	unlock()
	again, err := Lock(path)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	again()
}
