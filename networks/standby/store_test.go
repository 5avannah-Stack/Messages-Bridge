package standby

import (
	"cz.teous/messages-bridge/networks/internal/sqlite"
	"path/filepath"
	"testing"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "standby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestStoreChatMerge(t *testing.T) {
	s := openStore(t)
	must(t, s.PutChat(Chat{Network: "whatsapp", ID: testChat, Name: "Test Person", Phone: testOther, LastMs: 2000, Unread: 3, EndToEnd: true}, nil))
	// A later report without a name, with older activity and unread -1, keeps what's stored.
	must(t, s.PutChat(Chat{Network: "whatsapp", ID: testChat, LastMs: 1000, Unread: -1, EndToEnd: true}, nil))
	c, ok, err := s.Chat("whatsapp", testChat)
	must(t, err)
	if !ok || c.Name != "Test Person" || c.Phone != testOther || c.LastMs != 2000 || c.Unread != 3 || !c.EndToEnd {
		t.Fatalf("merged chat = %+v", c)
	}
	// A pairing sync's count replaces it.
	must(t, s.PutChat(Chat{Network: "whatsapp", ID: testChat, Unread: 0}, nil))
	if c, _, _ := s.Chat("whatsapp", testChat); c.Unread != 0 {
		t.Fatalf("unread = %d, want 0", c.Unread)
	}
	// A new chat with unread -1 starts at 0.
	yes := true
	must(t, s.PutChat(Chat{Network: "signal", ID: "group", Group: true, Unread: -1}, &yes))
	if c, _, _ := s.Chat("signal", "group"); c.Unread != 0 || !c.Group {
		t.Fatalf("new chat = %+v", c)
	}
}

func TestStoreMessages(t *testing.T) {
	s := openStore(t)
	put := func(m Message) bool {
		t.Helper()
		m.Network, m.Chat, m.Kind = "whatsapp", testChat, "text"
		ok, err := s.PutMessage(m)
		must(t, err)
		return ok
	}
	if !put(Message{ID: "A", Timestamp: 1000, History: true}) {
		t.Fatal("history message not stored")
	}
	put(Message{ID: "B", Timestamp: 2000})
	put(Message{ID: "C", Timestamp: 3000, FromMe: true})
	if put(Message{ID: "B", Timestamp: 2000}) {
		t.Fatal("a repeat was stored again")
	}
	c, ok, err := s.Chat("whatsapp", testChat)
	must(t, err)
	// Only the live message from someone else counts as unread; the chat was made by its first message.
	if !ok || c.Unread != 1 || c.LastMs != 3000 || c.Preview != "text" || !c.PreviewFromMe {
		t.Fatalf("chat = %+v", c)
	}
	// An older message, such as history arriving late, leaves the preview to the newest.
	_, err = s.PutMessage(Message{Network: "whatsapp", Chat: testChat, ID: "Z", Timestamp: 500, Kind: "text", Text: "older", History: true})
	must(t, err)
	if c, _, _ := s.Chat("whatsapp", testChat); c.Preview != "text" || c.LastMs != 3000 {
		t.Fatalf("chat after an older message = %+v", c)
	}
	must(t, s.MarkRead("whatsapp", testChat))
	if c, _, _ := s.Chat("whatsapp", testChat); c.Unread != 0 {
		t.Fatalf("unread after read = %d", c.Unread)
	}
}

func TestStoreHistoryPages(t *testing.T) {
	s := openStore(t)
	for _, m := range []Message{{ID: "A", Timestamp: 1000}, {ID: "B", Timestamp: 2000}, {ID: "C", Timestamp: 2000}, {ID: "D", Timestamp: 3000}} {
		m.Network, m.Chat, m.Kind = "whatsapp", testChat, "text"
		_, err := s.PutMessage(m)
		must(t, err)
	}
	ids := func(ms []Message) (out string) {
		for _, m := range ms {
			out += m.ID
		}
		return
	}
	page, more, err := s.History("whatsapp", testChat, 0, "", 2)
	must(t, err)
	if ids(page) != "DC" || !more {
		t.Fatalf("first page = %s more=%v", ids(page), more)
	}
	// The anchor is the page's oldest: same time, smaller id comes next.
	page, more, err = s.History("whatsapp", testChat, 2000, "C", 2)
	must(t, err)
	if ids(page) != "BA" || more {
		t.Fatalf("second page = %s more=%v", ids(page), more)
	}
}

func TestStoreSettingsAndWipe(t *testing.T) {
	s := openStore(t)
	must(t, s.SetStandby("whatsapp", true))
	must(t, s.SetLastUp("whatsapp", 5000))
	must(t, s.SetStandby("signal", true))
	must(t, s.PutChat(Chat{Network: "whatsapp", ID: testChat}, nil))
	must(t, s.PutChat(Chat{Network: "signal", ID: "other"}, nil))
	must(t, s.PutSend("whatsapp", "local-1", testChat, sendQueued, "", "", 1))
	standby, lastUp, err := s.Settings("whatsapp")
	must(t, err)
	if !standby || lastUp != 5000 {
		t.Fatalf("settings = %v %d", standby, lastUp)
	}
	must(t, s.Wipe("whatsapp"))
	if standby, lastUp, _ := s.Settings("whatsapp"); standby || lastUp != 0 {
		t.Fatal("settings survived the wipe")
	}
	if chats, _ := s.Chats("whatsapp", 0, 10); len(chats) != 0 {
		t.Fatal("chats survived the wipe")
	}
	if used, _ := s.SendExists("whatsapp", "local-1"); used {
		t.Fatal("sends survived the wipe")
	}
	if chats, _ := s.Chats("signal", 0, 10); len(chats) != 1 {
		t.Fatal("the wipe reached another network")
	}
	if standby, _, _ := s.Settings("signal"); !standby {
		t.Fatal("the wipe reached another network's settings")
	}
}

// A store an older helper made keeps what it has and takes the new columns.
func TestOlderStoreIsBroughtUpToDate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standby.db")
	db, err := sqlite.Open(path)
	must(t, err)
	_, err = db.Exec(`CREATE TABLE message (
		network TEXT NOT NULL, chat TEXT NOT NULL, id TEXT NOT NULL, sender TEXT NOT NULL DEFAULT '',
		sender_name TEXT NOT NULL DEFAULT '', sender_phone TEXT NOT NULL DEFAULT '', from_me INTEGER NOT NULL,
		time_ms INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', reply_to TEXT NOT NULL DEFAULT '',
		history INTEGER NOT NULL DEFAULT 0, local_id TEXT NOT NULL DEFAULT '', PRIMARY KEY (network, chat, id))`)
	must(t, err)
	_, err = db.Exec(`INSERT INTO message (network, chat, id, from_me, time_ms, kind, text) VALUES ('whatsapp', 'c', 'old', 0, 5, 'text', 'synthetic')`)
	must(t, err)
	must(t, db.Close())
	for range 2 {
		s, err := OpenStore(path)
		must(t, err)
		m, ok, err := s.Message("whatsapp", "c", "old")
		if err != nil || !ok || m.Text != "synthetic" || m.Media != MediaNone {
			t.Fatalf("old message = %+v %v %v", m, ok, err)
		}
		must(t, s.Close())
	}
}
