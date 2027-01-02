package standby

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Synthetic data only: numbers under +1 000, which no real line has.
const (
	testSelf  = "1000555"
	testOther = "1000777"
	testChat  = "1000777@s.whatsapp.net"
)

// fakeNet is a network that answers at once. Like signalbridge, it reports state from inside Connect and Disconnect,
// so a hub that called it under its own lock would deadlock the tests.
type fakeNet struct {
	mu         sync.Mutex
	l          Listener
	linked     bool
	connected  bool
	connectErr error
	sendErr    error
	logoutErr  error
	connects   int
	sent       []string
	read       []string
	loggedOut  bool

	// Set by a test before it asks, one request at a time.
	reacted, fetched   []string
	reactErr, fetchErr error
	media              string
	closed             bool
	people             []Person
}

func (f *fakeNet) event(kind string, payload any) {
	data, _ := json.Marshal(payload)
	f.l.OnEvent(kind, string(data))
}

func (f *fakeNet) LoggedIn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.linked
}

func (f *fakeNet) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeNet) Account() (string, string) {
	if !f.LoggedIn() {
		return "", ""
	}
	return testSelf + "@s.whatsapp.net", testSelf
}

func (f *fakeNet) LoginQR() (string, error) { return "qr-1", nil }
func (f *fakeNet) CancelLogin()             {}

func (f *fakeNet) LoginCode(phone string) (string, error) { return "CODE-" + phone, nil }

// pageNet links with the session of its own login page.
type pageNet struct{ *fakeNet }

func (f pageNet) LoginPage() LoginPage { return LoginPage{URL: "https://example.invalid/login"} }

func (f pageNet) LoginCookies(values string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if values != `{"session":"synthetic"}` {
		return errors.New("checkpoint")
	}
	f.linked = true
	return nil
}

func (f *fakeNet) Connect() error {
	f.mu.Lock()
	f.connects++
	err := f.connectErr
	if err == nil {
		f.connected = true
	}
	f.mu.Unlock()
	if err != nil {
		return err
	}
	f.event("state", map[string]string{"state": "connected"})
	return nil
}

func (f *fakeNet) Disconnect() {
	f.mu.Lock()
	was := f.connected
	f.connected = false
	f.mu.Unlock()
	if was {
		f.event("state", map[string]string{"state": "disconnected"})
	}
}

func (f *fakeNet) Logout() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loggedOut = true
	f.linked = false
	return f.logoutErr
}

func (f *fakeNet) Send(chat, text string, file *File, quote *Message) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return "", f.sendErr
	}
	if file != nil {
		text += " + " + file.Name
	}
	if quote != nil {
		text += " > " + quote.ID
	}
	f.sent = append(f.sent, text)
	return "SENT" + string(rune('A'+len(f.sent)-1)), nil
}

func (f *fakeNet) React(m Message, emoji string, remove bool) error {
	if f.reactErr != nil {
		return f.reactErr
	}
	if remove {
		emoji = "-" + emoji
	}
	f.reacted = append(f.reacted, m.ID+" "+emoji)
	return nil
}

func (f *fakeNet) Edit(m Message, text string) error {
	if f.reactErr != nil {
		return f.reactErr
	}
	f.event("edited", map[string]any{"chat": m.Chat, "id": m.ID, "text": text, "timestamp": m.Timestamp + 500})
	return nil
}

func (f *fakeNet) Delete(m Message) error {
	if f.reactErr != nil {
		return f.reactErr
	}
	f.event("deleted", map[string]any{"chat": m.Chat, "id": m.ID})
	return nil
}

func (f *fakeNet) FetchMedia(m Message) (string, error) {
	f.fetched = append(f.fetched, m.Source())
	return f.media, f.fetchErr
}

func (f *fakeNet) People(chat string) ([]Person, error) { return f.people, f.reactErr }

func (f *fakeNet) Picture(id string) (string, error) { return f.media, f.fetchErr }

func (f *fakeNet) MarkRead(m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, m.ID)
	return nil
}

func (f *fakeNet) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeNet) connectCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connects
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type event struct {
	Name string
	Data any
	Seq  int64
}

type recorder struct {
	mu     sync.Mutex
	events []event
}

func (r *recorder) push(name string, seq int64, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event{name, data, seq})
}

func (r *recorder) all(name string) []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []any
	for _, e := range r.events {
		if e.Name == name {
			out = append(out, e.Data)
		}
	}
	return out
}

// env is a hub over one fake WhatsApp, in a temporary folder.
type env struct {
	t     *testing.T
	dir   string
	store *Store
	hub   *Hub
	clock *clock
	rec   *recorder
	nets  []*fakeNet // every fakeNet opened, the current one last
	link  bool       // whether the next fakeNet starts linked
	phone bool       // a hub for a phone
	page  bool       // the network is a pageNet
}

func newEnv(t *testing.T, linked bool) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), clock: &clock{t: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)}, rec: &recorder{}, link: linked}
	e.open()
	return e
}

func newPhoneEnv(t *testing.T, linked bool) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), clock: &clock{t: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)}, rec: &recorder{}, link: linked, phone: true}
	e.open()
	return e
}

func (e *env) open() {
	e.t.Helper()
	store, err := OpenStore(filepath.Join(e.dir, "standby.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	e.store = store
	factory := Factory{ID: "whatsapp", Open: func(dir string, l Listener) (Network, error) {
		n := &fakeNet{l: l, linked: e.link}
		e.link = false // a network opened again after a logout starts logged out
		e.nets = append(e.nets, n)
		if e.page {
			return pageNet{n}, nil
		}
		return n, nil
	}}
	open := NewHub
	if e.phone {
		open = NewPhoneHub
	}
	hub, err := open(e.dir, store, []Factory{factory}, e.rec.push, e.clock.now)
	if err != nil {
		e.t.Fatal(err)
	}
	hub.sendWait = 5 * time.Second
	e.hub = hub
	e.t.Cleanup(func() {
		hub.Close()
		store.Close()
	})
}

func (e *env) net() *fakeNet { return e.nets[len(e.nets)-1] }

func (e *env) state() string { return e.hub.Accounts()[0].State }

// waitFor polls until ok holds or a second passes.
func (e *env) waitFor(what string, ok func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *env) waitState(state string) {
	e.t.Helper()
	e.waitFor("state "+state, func() bool { return e.state() == state })
}

var errOffline = errors.New("dial: no network")
