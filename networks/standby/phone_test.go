package standby

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestAPhoneConnectsOnlyWhenAskedTo(t *testing.T) {
	e := newPhoneEnv(t, true)
	e.hub.tick()
	if e.state() != StateSleeping || e.net().connectCount() != 0 {
		t.Fatalf("connected by itself: %s", e.state())
	}
	must(t, e.hub.Listen(true))
	e.waitState(StateConnected)
	must(t, e.hub.Listen(false))
	e.waitState(StateSleeping)

	// A wake holds it for its time.
	must(t, e.hub.Wake("whatsapp", 45*time.Second))
	e.waitState(StateConnected)
	e.clock.advance(44 * time.Second)
	e.hub.tick()
	if e.state() != StateConnected {
		t.Fatal("let go before the wake was over")
	}
	e.clock.advance(2 * time.Second)
	e.hub.tick()
	e.waitState(StateSleeping)

	// On standby neither counts, until it hasn't been connected for a day.
	must(t, e.hub.SetStandby("whatsapp", true))
	must(t, e.hub.Listen(true))
	must(t, e.hub.Wake("whatsapp", 45*time.Second))
	if e.state() != StateSleeping {
		t.Fatalf("on standby it is %s", e.state())
	}
	e.clock.advance(Keepalive)
	must(t, e.hub.Wake("whatsapp", 45*time.Second))
	e.waitState(StateConnected)

	if err := e.hub.Wake("whatsapp", time.Hour); code(err) != CodeBadRequest {
		t.Fatalf("a wake of an hour: %v", err)
	}
}

func TestACatchUpEndsOnceNothingMoreComes(t *testing.T) {
	catchUpTick = time.Millisecond
	t.Cleanup(func() { catchUpTick = time.Second })
	e := newPhoneEnv(t, true)
	done := make(chan bool)
	go func() { done <- e.hub.CatchUp(context.Background()) }()
	e.waitState(StateConnected)
	e.clock.advance(10 * time.Second)
	e.net().event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "timestamp": 1000, "kind": "text", "text": "hello"})
	e.clock.advance(10 * time.Second)
	select {
	case <-done:
		t.Fatal("ended ten seconds after a message")
	case <-time.After(50 * time.Millisecond):
	}
	e.clock.advance(6 * time.Second)
	if !<-done {
		t.Fatal("nothing to connect")
	}
	e.waitState(StateSleeping)

	must(t, e.hub.Logout("whatsapp"))
	if e.hub.CatchUp(context.Background()) {
		t.Fatal("caught up with nobody logged in")
	}
}

// The client can be gone at any moment, so what it hasn't confirmed is there after a restart, as it is by then.
func TestEventsWaitUntilTheyAreConfirmed(t *testing.T) {
	e := newPhoneEnv(t, true)
	n := e.net()
	n.event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "timestamp": 1000, "kind": "text", "text": "first"})
	n.event("message", map[string]any{"id": "M2", "chat": testChat, "sender": testChat, "timestamp": 2000, "kind": "text", "text": "second"})
	n.event("typing", map[string]any{"chat": testChat, "sender": testChat, "on": true})
	n.event("edited", map[string]any{"chat": testChat, "id": "M2", "text": "second, changed", "timestamp": 3000})
	if edited := e.rec.events[len(e.rec.events)-2].Data.(Message); edited.Changed != ChangedText {
		t.Fatalf("edited = %+v", edited)
	}
	if typing := e.rec.events[len(e.rec.events)-3]; typing.Name != "typing" || typing.Seq != 0 {
		t.Fatalf("typing = %+v", typing)
	}
	e.hub.Close()
	must(t, e.store.Close())
	e.link = true
	e.open()

	waiting, err := e.hub.Events(0, 0)
	must(t, err)
	var texts []string
	last := int64(0)
	for _, one := range waiting {
		if one.Seq <= last {
			t.Fatalf("seq %d after %d", one.Seq, last)
		}
		last = one.Seq
		if m, ok := one.Data.(Message); ok && (m.Changed == ChangedText) != (one.Event == "messageChanged") {
			t.Fatalf("%s says %q changed", one.Event, m.Changed)
		}
		if m, ok := one.Data.(Message); ok && one.Event == "message" {
			texts = append(texts, m.Text)
		}
	}
	if len(texts) != 2 || texts[1] != "second, changed" {
		t.Fatalf("messages = %q", texts)
	}
	must(t, e.hub.Ack(last))
	if waiting, err = e.hub.Events(0, 0); err != nil || len(waiting) != 0 {
		t.Fatalf("after confirming: %+v, %v", waiting, err)
	}
	e.net().event("read", map[string]any{"chat": testChat, "id": "M2"})
	if waiting, _ = e.hub.Events(last, 0); len(waiting) != 1 || waiting[0].Seq <= last || waiting[0].Data.(ReadEvent).MessageID != "M2" {
		t.Fatalf("the next one = %+v", waiting)
	}

	// What a logout deletes leaves no event behind, only the account's own.
	must(t, e.hub.Logout("whatsapp"))
	if waiting, err = e.hub.Events(0, 0); err != nil || len(waiting) == 0 {
		t.Fatalf("after a logout: %+v, %v", waiting, err)
	}
	for _, one := range waiting {
		if one.Event != "account" {
			t.Fatalf("after a logout: %+v", one)
		}
	}

	// A computer keeps none.
	if _, err := newEnv(t, true).hub.Events(0, 0); code(err) != CodeUnsupported {
		t.Fatalf("on a computer: %v", err)
	}
}

func TestLoginWithoutAQRCode(t *testing.T) {
	e := newPhoneEnv(t, false)
	step, err := e.hub.StartLogin("whatsapp", Login{Phone: testSelf})
	if err != nil || step.Type != LoginCode || step.Code != "CODE-"+testSelf {
		t.Fatalf("by a code: %+v, %v", step, err)
	}
	must(t, e.hub.CancelLogin("whatsapp"))

	e = &env{t: t, dir: t.TempDir(), clock: e.clock, rec: &recorder{}, phone: true, page: true}
	e.open()
	step, err = e.hub.StartLogin("whatsapp", Login{})
	if err != nil || step.Type != LoginCookies || step.Page.URL != "https://example.invalid/login" {
		t.Fatalf("the page: %+v, %v", step, err)
	}
	if _, err := e.hub.StartLogin("whatsapp", Login{Cookies: `{"session":"wrong"}`}); code(err) != CodeInternal {
		t.Fatalf("a refused session: %v", err)
	}
	step, err = e.hub.StartLogin("whatsapp", Login{Cookies: `{"session":"synthetic"}`})
	if err != nil || step.Type != LoginComplete {
		t.Fatalf("with cookies: %+v, %v", step, err)
	}
	if !e.hub.Accounts()[0].Linked {
		t.Fatal("not linked")
	}
	e.waitState(StateConnected) // for the history that follows
}

func TestWhatAChatIsStaysWhenNewsLeavesItOut(t *testing.T) {
	e := newPhoneEnv(t, true)
	n := e.net()
	n.event("chat", map[string]any{"id": "group", "name": "Test Group", "group": true, "serverId": "900", "handle": "test.group", "unread": -1})
	n.event("chat", map[string]any{"id": "group", "lastMs": 5000, "unread": -1})
	c, _, err := e.store.Chat("whatsapp", "group")
	if err != nil || !c.Group || c.ServerID != "900" || c.Handle != "test.group" || c.LastMs != 5000 {
		t.Fatalf("chat = %+v, %v", c, err)
	}
	// A text that says "image" is no photo.
	n.event("message", map[string]any{"id": "M1", "chat": "group", "sender": testChat, "timestamp": 6000, "kind": "text", "text": "image"})
	if c, _, _ = e.store.Chat("whatsapp", "group"); c.Preview != "image" || c.PreviewKind != "text" {
		t.Fatalf("preview = %q, %q", c.Preview, c.PreviewKind)
	}
	n.event("deleted", map[string]any{"chat": "group", "id": "M1"})
	if c, _, _ = e.store.Chat("whatsapp", "group"); c.PreviewKind != "deleted" {
		t.Fatalf("deleted preview = %q", c.PreviewKind)
	}
}

func TestALinksCardStaysWithItsText(t *testing.T) {
	e := newEnv(t, true)
	n := e.net()
	n.event("message", map[string]any{"id": "M1", "chat": testChat, "sender": testChat, "timestamp": 1000, "kind": "text", "text": "see https://example.invalid/a",
		"link": map[string]any{"url": "https://example.invalid/a", "title": "A page", "text": "About it", "image": "AQID"}})
	m, err := e.hub.Message("whatsapp", testChat, "M1")
	must(t, err)
	if m.Link == nil || m.Link.Title != "A page" || string(m.Link.Image) != "" {
		t.Fatalf("link = %+v", m.Link)
	}
	n.event("edited", map[string]any{"chat": testChat, "id": "M1", "text": "never mind", "timestamp": 2000})
	if m, err = e.hub.Message("whatsapp", testChat, "M1"); err != nil || m.Link != nil {
		t.Fatalf("after an edit: %+v, %v", m, err)
	}
}

// The store ConTacts' helper has today opens with what it holds.
func TestAStoreOfProtocol3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standby.db")
	s, err := OpenStore(path)
	must(t, err)
	must(t, s.PutChat(Chat{Network: "whatsapp", ID: testChat, Name: "Test Person"}, nil))
	for _, q := range []string{"ALTER TABLE chat DROP COLUMN handle", "ALTER TABLE chat DROP COLUMN server_id", "ALTER TABLE chat DROP COLUMN preview_kind", "ALTER TABLE message DROP COLUMN link", "DROP TABLE event"} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	must(t, s.Close())
	s, err = OpenStore(path)
	must(t, err)
	defer s.Close()
	if c, ok, err := s.Chat("whatsapp", testChat); err != nil || !ok || c.Name != "Test Person" {
		t.Fatalf("chat = %+v, %v", c, err)
	}
}
