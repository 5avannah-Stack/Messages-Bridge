package standby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Timing (docs/DESKTOP.md, Staying connected).
const (
	// HoldRequest keeps a network connected after connect, a send or a read receipt; each request starts it again.
	HoldRequest = 2 * time.Minute
	// HoldAfterLogin leaves time for the history a new linked device gets.
	HoldAfterLogin = 5 * time.Minute
	// Keepalive: a network on standby still connects once this long after it last did, so it isn't unlinked.
	Keepalive = 24 * time.Hour
	// keepaliveRetry spaces keepalive attempts that didn't get connected, such as while the computer is offline.
	keepaliveRetry = time.Hour
	// retryConnect is how long after a failed connect a wanted network tries again.
	retryConnect = 30 * time.Second
	// tickEvery is how often Run checks holds, keepalives and retries.
	tickEvery = 10 * time.Second
	// sendWait is how long a send or a read receipt waits for its network to connect.
	sendWait = 30 * time.Second
)

// Hub runs each network: it keeps what they report in the store, pushes events, and decides when each stays
// connected. On a phone it also waits to be listened to and keeps its events until they're confirmed (phone.go).
type Hub struct {
	dir   string
	store *Store
	push  func(event string, seq int64, data any)
	now   func() time.Time
	hold  time.Duration // how long a request keeps a network connected

	phone   bool
	log     sync.Mutex   // keeps pushes in the order of their seq
	lastAct atomic.Int64 // when a network last reported something, in ms

	listening bool // under mu: the client wants the networks connected. Always so on a computer
	// sendWait is a field so tests can shorten it.
	sendWait time.Duration

	mu    sync.Mutex
	slots map[string]*slot
	order []*slot
}

type slot struct {
	id      string
	factory Factory
	work    chan func() // sends, reactions and read receipts, in order

	fetching keyed // media being fetched, by message

	// Under Hub.mu.
	net            Network
	gen            int // grows at each open and logout; events of an older Network are dropped
	info           netInfo
	state, err     string
	login          bool
	holdUntil      time.Time
	wantDisconnect bool
	standby        bool
	lastUpMs       int64
	failedAt       time.Time // the last connect that failed; zero once connected
	keepaliveAt    time.Time // the last keepalive attempt
	catchingUp     bool      // CatchUp wants it
	connJobs       []func()  // connects and disconnects, run in order (queueLocked)
	connRunning    bool
}

// netInfo is what the Network says about its account, read outside the hub's lock.
type netInfo struct {
	linked          bool
	id, phone, name string
}

func readInfo(n Network) netInfo {
	id, phone := n.Account()
	info := netInfo{linked: n.LoggedIn(), id: id, phone: phone}
	if named, ok := n.(Named); ok && info.linked {
		info.name = named.Name()
	}
	return info
}

// NewHub opens each network in its subfolder of dir. Nothing connects until Run.
func NewHub(dir string, store *Store, factories []Factory, push func(event string, seq int64, data any), now func() time.Time) (*Hub, error) {
	return newHub(&Hub{dir: dir, store: store, push: push, now: now, hold: HoldRequest, listening: true}, factories)
}

func newHub(h *Hub, factories []Factory) (*Hub, error) {
	h.sendWait, h.slots = sendWait, map[string]*slot{}
	store := h.store
	for _, f := range factories {
		s := &slot{id: f.ID, factory: f, work: make(chan func(), 256)}
		if err := h.open(s); err != nil {
			h.Close()
			return nil, fmt.Errorf("%s: %w", f.ID, err)
		}
		h.slots[f.ID] = s
		h.order = append(h.order, s)
		go func() {
			for job := range s.work {
				job()
			}
		}()
		// A send the helper died in the middle of never finished; say so instead of leaving ConTacts waiting.
		queued, err := store.QueuedSends(f.ID)
		if err != nil {
			h.Close()
			return nil, fmt.Errorf("%s: %w", f.ID, err)
		}
		for _, q := range queued {
			h.finishSend(s, q.LocalID, q.Chat, "", "interrupted")
		}
	}
	return h, nil
}

func (h *Hub) open(s *slot) error {
	dir := filepath.Join(h.dir, s.id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	h.mu.Lock()
	s.gen++
	gen := s.gen
	h.mu.Unlock()
	n, err := s.factory.Open(dir, &sink{h: h, s: s, gen: gen})
	if err != nil {
		return err
	}
	standby, lastUp, err := h.store.Settings(s.id)
	if err != nil {
		n.Close()
		return err
	}
	info := readInfo(n)
	h.mu.Lock()
	defer h.mu.Unlock()
	s.net, s.info, s.standby, s.lastUpMs = n, info, standby, lastUp
	s.login, s.wantDisconnect, s.err = false, false, ""
	s.holdUntil, s.failedAt, s.keepaliveAt = time.Time{}, time.Time{}, time.Time{}
	s.state = StateLoggedOut
	if info.linked {
		s.state = StateSleeping
	}
	return nil
}

// Run connects the networks that should be, then keeps checking holds, keepalives and retries until ctx ends.
func (h *Hub) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		h.tick()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h *Hub) tick() {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for _, s := range h.order {
		if s.standby && s.info.linked && !s.login && now.UnixMilli()-s.lastUpMs >= Keepalive.Milliseconds() &&
			now.Sub(s.keepaliveAt) >= keepaliveRetry {
			s.keepaliveAt = now
			s.holdUntil = later(s.holdUntil, now.Add(h.hold))
		}
		h.reconcileLocked(s)
	}
}

// Close disconnects every network and closes its store; the store.db stays open for the caller to close.
func (h *Hub) Close() {
	h.mu.Lock()
	var nets []Network
	for _, s := range h.order {
		s.gen++
		if s.net != nil {
			nets = append(nets, s.net)
		}
	}
	h.mu.Unlock()
	for _, n := range nets {
		if err := n.Close(); err != nil {
			log.Printf("close failed (%T)", err)
		}
	}
}

func (h *Hub) slot(network string) (*slot, error) {
	s, ok := h.slots[network]
	if !ok {
		return nil, errorf(CodeUnknownNetwork, "unknown network %q", network)
	}
	return s, nil
}

// Accounts is one Account per network, linked or not.
func (h *Hub) Accounts() []Account {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Account, 0, len(h.order))
	for _, s := range h.order {
		out = append(out, h.accountLocked(s))
	}
	return out
}

func (h *Hub) accountLocked(s *slot) Account {
	return Account{
		Network:   s.id,
		Linked:    s.info.linked,
		AccountID: s.info.id,
		Phone:     s.info.phone,
		Name:      s.info.name,
		State:     s.state,
		Error:     s.err,
		Standby:   s.standby,
		Connected: s.state == StateConnected,
	}
}

func (h *Hub) setStateLocked(s *slot, state, errText string) {
	s.state, s.err = state, errText
	if state == StateConnected {
		s.failedAt = time.Time{}
		s.lastUpMs = h.now().UnixMilli()
		if err := h.store.SetLastUp(s.id, s.lastUpMs); err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
		}
	}
	h.emit("account", h.accountLocked(s))
}

// Login

// StartLogin links a network the way how says. Its next steps, and how it ended, come as "login" events; one with
// cookies has ended when this returns.
func (h *Hub) StartLogin(network string, how Login) (LoginStep, error) {
	s, err := h.slot(network)
	if err != nil {
		return LoginStep{}, err
	}
	h.mu.Lock()
	if s.info.linked {
		h.mu.Unlock()
		return LoginStep{}, errorf(CodeBadRequest, "already logged in")
	}
	s.login = true
	n, gen := s.net, s.gen
	h.mu.Unlock()
	step, err := link(n, how)
	if err != nil {
		h.mu.Lock()
		s.login = false
		h.mu.Unlock()
		var e *Error
		if errors.As(err, &e) {
			return LoginStep{}, e
		}
		return LoginStep{}, errorf(CodeInternal, "%v", err)
	}
	step.Network = network
	switch step.Type {
	case LoginComplete:
		h.loginEnded(s, gen, step)
	case LoginCookies:
		// Nothing is under way until the cookies come.
		h.mu.Lock()
		s.login = false
		h.mu.Unlock()
	}
	return step, nil
}

func link(n Network, how Login) (LoginStep, error) {
	switch {
	case how.Cookies != "":
		c, ok := n.(CookieLinker)
		if !ok {
			return LoginStep{}, errorf(CodeUnsupported, "no login with cookies")
		}
		return LoginStep{Type: LoginComplete}, c.LoginCookies(how.Cookies)
	case how == (Login{}):
		// One that links with its own page's session says which that is.
		if c, ok := n.(CookieLinker); ok {
			page := c.LoginPage()
			return LoginStep{Type: LoginCookies, Page: &page}, nil
		}
	case how.Phone != "":
		c, ok := n.(CodeLinker)
		if !ok {
			return LoginStep{}, errorf(CodeUnsupported, "no login by a code")
		}
		code, err := c.LoginCode(how.Phone)
		return LoginStep{Type: LoginCode, Code: code}, err
	}
	code, err := n.LoginQR()
	return LoginStep{Type: LoginQR, QR: code}, err
}

func (h *Hub) CancelLogin(network string) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	h.mu.Lock()
	s.login = false
	n := s.net
	h.mu.Unlock()
	n.CancelLogin()
	return nil
}

// Logout logs out on the network, then wipes the network's folder and rows whether or not the network heard it.
func (h *Hub) Logout(network string) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	h.mu.Lock()
	n, linked := s.net, s.info.linked
	s.gen++ // what the old device still reports is dropped
	s.login = false
	h.mu.Unlock()
	n.CancelLogin()
	var logoutErr error
	if linked {
		logoutErr = n.Logout()
	}
	if err := n.Close(); err != nil {
		log.Printf("%s: close failed (%T)", network, err)
	}
	if err := h.store.Wipe(network); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(h.dir, network)); err != nil {
		return err
	}
	if err := h.open(s); err != nil {
		return err
	}
	h.mu.Lock()
	h.setStateLocked(s, StateLoggedOut, "")
	h.mu.Unlock()
	if logoutErr != nil {
		return errorf(CodeOffline, "logged out here, but %s wasn't told (%v): remove the linked device on the phone", network, logoutErr)
	}
	return nil
}

// Connecting

func (h *Hub) SetStandby(network string, standby bool) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	if err := h.store.SetStandby(network, standby); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.standby == standby {
		return nil
	}
	s.standby = standby
	h.emit("account", h.accountLocked(s))
	h.reconcileLocked(s)
	return nil
}

func (h *Hub) Connect(network string) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !s.info.linked {
		return errorf(CodeNotLoggedIn, "not logged in")
	}
	h.holdLocked(s, h.hold)
	return nil
}

func (h *Hub) holdLocked(s *slot, d time.Duration) {
	s.holdUntil = later(s.holdUntil, h.now().Add(d))
	h.reconcileLocked(s)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// reconcileLocked connects or lets go, by what wants the network now. A login runs its own connection.
func (h *Hub) reconcileLocked(s *slot) {
	if s.login || !s.info.linked {
		return
	}
	now := h.now()
	wanted := (h.listening && !s.standby) || s.catchingUp || now.Before(s.holdUntil)
	up := s.state == StateConnected || s.state == StateConnecting || s.state == StateTransientDisconnect
	switch {
	case wanted && !up && s.state != StateBadCredentials:
		h.connectLocked(s)
	case wanted && s.state == StateTransientDisconnect && !s.failedAt.IsZero() && now.Sub(s.failedAt) >= retryConnect:
		h.connectLocked(s)
	case !wanted && up:
		s.wantDisconnect = true
		h.queueLocked(s, s.net.Disconnect)
		h.setStateLocked(s, StateSleeping, "")
	}
}

func (h *Hub) connectLocked(s *slot) {
	s.wantDisconnect = false
	s.failedAt = time.Time{}
	h.setStateLocked(s, StateConnecting, "")
	n, gen := s.net, s.gen
	h.queueLocked(s, func() {
		if n.Connected() {
			h.netState(s, gen, StateConnected, "")
			return
		}
		if err := n.Connect(); err != nil && !n.Connected() {
			log.Printf("%s: connect failed (%T)", s.id, err)
			h.mu.Lock()
			if s.gen == gen && s.state == StateConnecting {
				s.failedAt = h.now()
				h.setStateLocked(s, StateTransientDisconnect, err.Error())
			}
			h.mu.Unlock()
		}
	})
}

// queueLocked runs job after the slot's earlier connects and disconnects, never two at once, so a quick standby
// change can't leave a disconnect running after the connect that followed it.
func (h *Hub) queueLocked(s *slot, job func()) {
	s.connJobs = append(s.connJobs, job)
	if s.connRunning {
		return
	}
	s.connRunning = true
	go func() {
		for {
			h.mu.Lock()
			if len(s.connJobs) == 0 {
				s.connRunning = false
				h.mu.Unlock()
				return
			}
			job := s.connJobs[0]
			s.connJobs = s.connJobs[1:]
			h.mu.Unlock()
			job()
		}
	}()
}

// netState applies a state the network reported. A disconnect the hub asked for is sleep, not a lost connection.
func (h *Hub) netState(s *slot, gen int, state, reason string) {
	info := h.info(s)
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.gen != gen {
		return
	}
	s.info = info
	switch {
	case !info.linked && state != StateBadCredentials:
		// A login's socket coming and going isn't an account's connection.
		state, reason = StateLoggedOut, ""
	case s.wantDisconnect && state == StateTransientDisconnect:
		state, reason = StateSleeping, ""
	}
	h.setStateLocked(s, state, reason)
}

// info reads the slot's account from its Network outside the lock, since a Network may report events from inside
// its own calls.
func (h *Hub) info(s *slot) netInfo {
	h.mu.Lock()
	n := s.net
	h.mu.Unlock()
	if n == nil { // an event from inside the first Open
		return netInfo{}
	}
	return readInfo(n)
}

// Reading

func pageLimit(limit int) int {
	switch {
	case limit <= 0:
		return 50
	case limit > 500:
		return 500
	}
	return limit
}

// Message is one stored message, or nil for one that isn't here.
func (h *Hub) Message(network, chat, id string) (*Message, error) {
	if _, err := h.slot(network); err != nil {
		return nil, err
	}
	m, ok, err := h.store.Message(network, chat, id)
	if err != nil || !ok {
		return nil, err
	}
	return &m, nil
}

func (h *Hub) Chats(network string, offset, limit int) ([]Chat, error) {
	if _, err := h.slot(network); err != nil {
		return nil, err
	}
	return h.store.Chats(network, max(offset, 0), pageLimit(limit))
}

type HistoryPage struct {
	Messages []Message `json:"messages"`
	More     bool      `json:"more"`
}

func (h *Hub) History(network, chat string, beforeMs int64, beforeID string, limit int) (HistoryPage, error) {
	if _, err := h.slot(network); err != nil {
		return HistoryPage{}, err
	}
	if chat == "" {
		return HistoryPage{}, errorf(CodeBadRequest, "no chat")
	}
	msgs, more, err := h.store.History(network, chat, beforeMs, beforeID, pageLimit(limit))
	return HistoryPage{Messages: msgs, More: more}, err
}

// Writing

// Draft is what to send: a text, or a file with the text as its caption, and the message it answers, if any.
type Draft struct {
	Text, LocalID, ReplyTo string
	File                   *File
}

// Send queues a message and returns at once; the outcome comes as a "send" event, the sent message first as a "message"
// event carrying localID, since neither network echoes what this device sends.
func (h *Hub) Send(network, chat string, d Draft) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	switch {
	case chat == "":
		return errorf(CodeBadRequest, "no chat")
	case d.File == nil && d.Text == "":
		return errorf(CodeBadRequest, "no text")
	case d.File != nil && !sendable(d.File.Kind):
		return errorf(CodeBadRequest, "can't send a %q", d.File.Kind)
	case d.LocalID == "":
		return errorf(CodeBadRequest, "no localId")
	}
	if err := h.linked(s); err != nil {
		return err
	}
	var quote *Message
	if d.ReplyTo != "" {
		m, ok, err := h.store.Message(network, chat, d.ReplyTo)
		if err != nil {
			return err
		}
		if !ok {
			return errorf(CodeBadRequest, "unknown message")
		}
		quote = &m
	}
	used, err := h.store.SendExists(network, d.LocalID)
	if err != nil {
		return err
	}
	if used {
		return errorf(CodeBadRequest, "localId already used")
	}
	if err := h.store.PutSend(network, d.LocalID, chat, sendQueued, "", "", h.now().UnixMilli()); err != nil {
		return err
	}
	h.mu.Lock()
	h.holdLocked(s, h.hold)
	n, gen, self := s.net, s.gen, s.info.id
	h.mu.Unlock()
	s.work <- func() {
		if !h.waitConnected(s, gen) {
			h.finishSend(s, d.LocalID, chat, "", "offline")
			return
		}
		id, err := n.Send(chat, d.Text, d.File, quote)
		if err != nil {
			log.Printf("%s: send failed (%T)", network, err)
			h.finishSend(s, d.LocalID, chat, "", err.Error())
			return
		}
		m := Message{Network: network, Chat: chat, ID: id, Sender: self, FromMe: true, Timestamp: h.now().UnixMilli(),
			Kind: "text", Text: d.Text, ReplyTo: d.ReplyTo, LocalID: d.LocalID}
		if f := d.File; f != nil {
			m.Kind, m.Mime, m.FileName, m.Seconds, m.Media = f.Kind, f.Mime, f.Name, f.Seconds, MediaGone
			// The sender's file is theirs to delete; a copy stays with the message.
			if path, size, err := h.keep(network, d.LocalID, f); err != nil {
				log.Printf("%s: sent file not kept (%T)", network, err)
			} else {
				m.Media, m.path, m.Size = MediaReady, path, size
			}
		}
		h.putMessage(s, m)
		h.finishSend(s, d.LocalID, chat, id, "")
	}
	return nil
}

func sendable(kind string) bool {
	switch kind {
	case "image", "video", "audio", "voice", "file":
		return true
	}
	return false
}

// keep copies a file that was sent into the network's folder, which a logout deletes.
func (h *Hub) keep(network, localID string, f *File) (string, int64, error) {
	in, err := os.Open(f.Path)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	dir := filepath.Join(h.dir, network, "sent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	out, err := os.CreateTemp(dir, "*"+filepath.Ext(f.Path))
	if err != nil {
		return "", 0, err
	}
	size, err := io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(out.Name())
	}
	return out.Name(), size, err
}

func (h *Hub) linked(s *slot) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !s.info.linked {
		return errorf(CodeNotLoggedIn, "not logged in")
	}
	return nil
}

// React gives a message the person's reaction; an empty emoji takes back the one they gave. It answers once the network
// has it, so the app knows whether the reaction it already shows is there.
func (h *Hub) React(network, chat, messageID, emoji string) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	if err := h.linked(s); err != nil {
		return err
	}
	m, ok, err := h.store.Message(network, chat, messageID)
	if err != nil {
		return err
	}
	if !ok {
		return errorf(CodeBadRequest, "unknown message")
	}
	named := emoji
	if emoji == "" {
		for _, r := range m.Reactions {
			if r.FromMe {
				named = r.Emoji
			}
		}
		if named == "" {
			return nil
		}
	}
	if err := h.ask(s, func(n Network) error { return n.React(m, named, emoji == "") }); err != nil {
		log.Printf("%s: reaction failed (%T)", network, err)
		return err
	}
	h.putReaction(s, chat, messageID, Reaction{FromMe: true, Emoji: emoji, Timestamp: h.now().UnixMilli()})
	return nil
}

// Edit changes the text of one of the person's text messages, and answers once the network has it. A caption stays: an
// edit would have to carry the photo again.
func (h *Hub) Edit(network, chat, messageID, text string) error {
	if text == "" {
		return errorf(CodeBadRequest, "no text")
	}
	return h.changeOwn(network, chat, messageID, func(n Network, m Message) error {
		if m.Kind != "text" {
			return errorf(CodeUnsupported, "only a text can be edited")
		}
		return n.Edit(m, text)
	})
}

// Delete deletes one of the person's messages for everyone, and answers once the network has it.
func (h *Hub) Delete(network, chat, messageID string) error {
	return h.changeOwn(network, chat, messageID, func(n Network, m Message) error { return n.Delete(m) })
}

func (h *Hub) changeOwn(network, chat, messageID string, change func(Network, Message) error) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	if err := h.linked(s); err != nil {
		return err
	}
	m, ok, err := h.store.Message(network, chat, messageID)
	if err != nil {
		return err
	}
	if !ok || !m.FromMe || m.Deleted {
		return errorf(CodeBadRequest, "not a message of the person's")
	}
	if err := h.ask(s, func(n Network) error { return change(n, m) }); err != nil {
		log.Printf("%s: change failed (%T)", network, err)
		return err
	}
	return nil
}

// ask runs do on the connected network, after the sends before it, and waits for it.
func (h *Hub) ask(s *slot, do func(Network) error) error {
	h.mu.Lock()
	h.holdLocked(s, h.hold)
	n, gen := s.net, s.gen
	h.mu.Unlock()
	done := make(chan error, 1)
	s.work <- func() {
		if !h.waitConnected(s, gen) {
			done <- errorf(CodeOffline, "%s can't be reached", s.id)
			return
		}
		done <- do(n)
	}
	return <-done
}

// Media is a message's media as a file in the helper's folder, fetched first when it isn't here yet.
func (h *Hub) Media(network, chat, messageID string) (MediaFile, error) {
	s, err := h.slot(network)
	if err != nil {
		return MediaFile{}, err
	}
	// Two asking for the same photo get the same fetch.
	s.fetching.Lock(chat + "\n" + messageID)
	defer s.fetching.Unlock(chat + "\n" + messageID)
	m, ok, err := h.store.Message(network, chat, messageID)
	if err != nil {
		return MediaFile{}, err
	}
	if !ok {
		return MediaFile{}, errorf(CodeBadRequest, "unknown message")
	}
	if m.path != "" {
		if _, err := os.Stat(m.path); err == nil {
			return MediaFile{Path: m.path, Mime: m.Mime}, nil
		}
	}
	if m.source == "" {
		return MediaFile{}, errorf(CodeGone, "the message doesn't say where its file is")
	}
	n, err := h.reach(s)
	if err != nil {
		return MediaFile{}, err
	}
	path, err := n.FetchMedia(m)
	if errors.Is(err, ErrGone) {
		h.setMedia(s, chat, messageID, MediaGone, "")
		return MediaFile{}, errorf(CodeGone, "nobody has the file any more")
	}
	if err != nil {
		log.Printf("%s: media failed (%T)", network, err)
		return MediaFile{}, err
	}
	h.setMedia(s, chat, messageID, MediaReady, path)
	return MediaFile{Path: path, Mime: m.Mime}, nil
}

// reach is the slot's network once it's connected, which it connects for.
func (h *Hub) reach(s *slot) (Network, error) {
	if err := h.linked(s); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.holdLocked(s, h.hold)
	n, gen := s.net, s.gen
	h.mu.Unlock()
	if !h.waitConnected(s, gen) {
		return nil, errorf(CodeOffline, "%s can't be reached", s.id)
	}
	return n, nil
}

// People is who is in a group now, as the network says.
func (h *Hub) People(network, chat string) ([]Person, error) {
	s, err := h.slot(network)
	if err != nil {
		return nil, err
	}
	if c, ok, err := h.store.Chat(network, chat); err != nil {
		return nil, err
	} else if !ok || !c.Group {
		return nil, errorf(CodeBadRequest, "not a group")
	}
	n, err := h.reach(s)
	if err != nil {
		return nil, err
	}
	people, err := n.People(chat)
	if err != nil {
		log.Printf("%s: people failed (%T)", network, err)
		return nil, err
	}
	return people, nil
}

// Picture is the picture of a chat or a person, as a file in the helper's folder, or "" without one. It never connects a
// network that sleeps: a list of chats asks for many at once, and what was fetched before is there.
func (h *Hub) Picture(network, id string) (string, error) {
	s, err := h.slot(network)
	if err != nil {
		return "", err
	}
	if err := h.linked(s); err != nil {
		return "", err
	}
	h.mu.Lock()
	n := s.net
	h.mu.Unlock()
	path, err := n.Picture(id)
	if err != nil {
		log.Printf("%s: picture failed (%T)", network, err)
	}
	return path, err
}

// waitConnected waits until the slot's network is connected, or gives up after sendWait.
func (h *Hub) waitConnected(s *slot, gen int) bool {
	deadline := time.Now().Add(h.sendWait)
	for {
		h.mu.Lock()
		state, cur := s.state, s.gen
		h.mu.Unlock()
		if cur != gen {
			return false
		}
		if state == StateConnected {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *Hub) finishSend(s *slot, localID, chat, messageID, errText string) {
	state := sendSent
	if messageID == "" {
		state = sendFailed
	}
	if err := h.store.PutSend(s.id, localID, chat, state, messageID, errText, h.now().UnixMilli()); err != nil {
		log.Printf("%s: store failed (%T)", s.id, err)
	}
	h.emit("send", SendResult{LocalID: localID, Network: s.id, Chat: chat, ID: messageID, OK: messageID != "", Error: errText})
}

// MarkRead clears the chat's unread count here at once, and sends read receipts when the network is linked.
func (h *Hub) MarkRead(network, chat, messageID string) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	m, ok, err := h.store.Message(network, chat, messageID)
	if err != nil {
		return err
	}
	if !ok {
		return errorf(CodeBadRequest, "unknown message")
	}
	if err := h.store.MarkRead(network, chat); err != nil {
		return err
	}
	h.emitChat(network, chat)
	h.mu.Lock()
	if !s.info.linked || m.FromMe {
		h.mu.Unlock()
		return nil
	}
	h.holdLocked(s, h.hold)
	n, gen := s.net, s.gen
	h.mu.Unlock()
	s.work <- func() {
		if !h.waitConnected(s, gen) {
			return
		}
		if err := n.MarkRead(m); err != nil {
			log.Printf("%s: read receipt failed (%T)", network, err)
		}
	}
	return nil
}

// What the networks report

func (h *Hub) emitChat(network, id string) {
	c, ok, err := h.store.Chat(network, id)
	if err != nil {
		log.Printf("%s: store failed (%T)", network, err)
	}
	if ok {
		h.emit("chat", c)
	}
}

// putMessage stores a message and, when it's new, pushes it, and for a live one its chat (last activity, unread).
func (h *Hub) putMessage(s *slot, m Message) {
	isNew, err := h.store.PutMessage(m)
	if err != nil {
		log.Printf("%s: store failed (%T)", s.id, err)
		return
	}
	// A repeat from a later history sync can still bring reactions given since.
	given := false
	for _, r := range m.Reactions {
		changed, err := h.store.PutReaction(s.id, m.Chat, m.ID, r)
		if err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
		}
		given = given || changed
	}
	if !isNew {
		if given {
			h.emitChanged(s, m.Chat, m.ID, ChangedReactions)
		}
		return
	}
	// As stored: a reaction can have come before its message.
	if stored, ok, err := h.store.Message(s.id, m.Chat, m.ID); err == nil && ok {
		m = stored
	}
	h.emit("message", m)
	if !m.History {
		h.emitChat(s.id, m.Chat)
	}
}

// emitChanged pushes a message again after changed, one of the values beside Message, did.
func (h *Hub) emitChanged(s *slot, chat, id, changed string) {
	m, ok, err := h.store.Message(s.id, chat, id)
	if err != nil {
		log.Printf("%s: store failed (%T)", s.id, err)
	}
	if ok {
		m.Changed = changed
		h.emit("messageChanged", m)
	}
}

func (h *Hub) putReaction(s *slot, chat, id string, r Reaction) {
	changed, err := h.store.PutReaction(s.id, chat, id, r)
	if err != nil {
		log.Printf("%s: store failed (%T)", s.id, err)
	}
	if changed {
		h.emitChanged(s, chat, id, ChangedReactions)
	}
}

func (h *Hub) change(s *slot, c change) {
	ids, files, err := h.store.Change(s.id, c)
	if err != nil {
		log.Printf("%s: store failed (%T)", s.id, err)
		return
	}
	for _, path := range files {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("%s: a deleted message's file stayed (%T)", s.id, err)
		}
	}
	what := ChangedText
	if c.deleted {
		what = ChangedDeleted
	}
	for _, id := range ids {
		h.emitChanged(s, c.chat, id, what)
	}
	if len(ids) > 0 {
		h.emitChat(s.id, c.chat)
	}
}

func (h *Hub) setMedia(s *slot, chat, id, media, path string) {
	if err := h.store.SetMedia(s.id, chat, id, media, path); err != nil {
		log.Printf("%s: store failed (%T)", s.id, err)
		return
	}
	h.emitChanged(s, chat, id, ChangedMedia)
}

// keyed is a lock for each key, for as long as someone holds or waits for it.
type keyed struct {
	mu   sync.Mutex
	held map[string]*held
}

type held struct {
	sync.Mutex
	users int
}

func (k *keyed) Lock(key string) {
	k.mu.Lock()
	if k.held == nil {
		k.held = map[string]*held{}
	}
	one := k.held[key]
	if one == nil {
		one = &held{}
		k.held[key] = one
	}
	one.users++
	k.mu.Unlock()
	one.Lock()
}

func (k *keyed) Unlock(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	one := k.held[key]
	if one.users--; one.users == 0 {
		delete(k.held, key)
	}
	one.Unlock()
}

type sink struct {
	h   *Hub
	s   *slot
	gen int
}

func (k *sink) OnEvent(kind, payload string) { k.h.onEvent(k.s, k.gen, kind, []byte(payload)) }

// goEvent is every field the Go networks' events carry (networks/whatsapp/events.go, networks/signalbridge/events.go).
type goEvent struct {
	State       string `json:"state"`
	Reason      string `json:"reason"`
	Code        string `json:"code"`
	Result      string `json:"result"`
	Error       string `json:"error"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Phone       string `json:"phone"`
	Handle      string `json:"handle"`
	ServerID    string `json:"serverId"`
	Group       *bool  `json:"group"` // missing when it only says that a chat moved
	LastMs      int64  `json:"lastMs"`
	Unread      *int   `json:"unread"`
	Chat        string `json:"chat"`
	Sender      string `json:"sender"`
	SenderPhone string `json:"senderPhone"`
	FromMe      bool   `json:"fromMe"`
	Timestamp   int64  `json:"timestamp"`
	PushName    string `json:"pushName"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	History     bool   `json:"history"`
	ReplyTo     string `json:"replyTo"`
	Mime        string `json:"mime"`
	FileName    string `json:"fileName"`
	Size        int64  `json:"size"`
	Seconds     int    `json:"seconds"`
	Media       bool   `json:"media"`
	Source      string `json:"source"`
	Path        string `json:"path"`
	Emoji       string `json:"emoji"`
	// What people had given it already, for a message from history.
	Reactions []Reaction `json:"reactions"`
	Edited    int64      `json:"edited"`
	By        string     `json:"by"`
	IDs       []string   `json:"ids"`
	UpToMs    int64      `json:"upToMs"`
	Link      *Link      `json:"link"`
	On        bool       `json:"on"`
}

func (h *Hub) onEvent(s *slot, gen int, kind string, payload []byte) {
	h.mu.Lock()
	stale := s.gen != gen
	h.mu.Unlock()
	if stale {
		return
	}
	h.lastAct.Store(h.now().UnixMilli())
	var e goEvent
	if err := json.Unmarshal(payload, &e); err != nil {
		log.Printf("%s: unreadable %s event", s.id, kind)
		return
	}
	switch kind {
	case "state":
		h.netState(s, gen, stateOf(e.State), e.Reason)
	case "paired":
		h.loginEnded(s, gen, LoginStep{Network: s.id, Type: LoginComplete})
	case "pair_failed":
		h.loginEnded(s, gen, LoginStep{Network: s.id, Type: LoginFailed, Error: nonEmpty(e.Error, "login failed")})
	case "qr_done":
		h.loginEnded(s, gen, LoginStep{Network: s.id, Type: LoginFailed, Error: nonEmpty(e.Result, "login failed")})
	case "qr":
		h.mu.Lock()
		if s.login && s.gen == gen {
			h.emit("login", LoginStep{Network: s.id, Type: LoginQR, QR: e.Code})
		}
		h.mu.Unlock()
	case "chat":
		unread := -1
		if e.Unread != nil {
			unread = *e.Unread
		}
		c := Chat{Network: s.id, ID: e.ID, Name: e.Name, Phone: e.Phone, Handle: e.Handle, ServerID: e.ServerID, LastMs: e.LastMs, Unread: unread, EndToEnd: !h.readable(s)}
		if err := h.store.PutChat(c, e.Group); err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
			return
		}
		h.emitChat(s.id, e.ID)
	case "message":
		m := Message{Network: s.id, Chat: e.Chat, ID: e.ID, Sender: e.Sender, SenderName: e.PushName,
			SenderPhone: e.SenderPhone, FromMe: e.FromMe, Timestamp: e.Timestamp, Kind: kindOf(e.Kind), Text: e.Text,
			ReplyTo: e.ReplyTo, History: e.History, Mime: e.Mime, FileName: e.FileName, Size: e.Size, Seconds: e.Seconds,
			Reactions: e.Reactions, Edited: e.Edited, Link: e.Link, source: e.Source}
		switch {
		case e.Media || e.Source != "":
			m.Media = MediaAway
		case hasFile(m.Kind):
			m.Media = MediaGone
		}
		h.putMessage(s, m)
	case "media":
		// A live file that didn't come stays away: asking for it tries again.
		if e.Path != "" {
			h.setMedia(s, e.Chat, e.ID, MediaReady, e.Path)
		}
	case "reaction":
		if e.Timestamp == 0 {
			e.Timestamp = h.now().UnixMilli()
		}
		h.putReaction(s, e.Chat, e.ID, Reaction{Sender: e.Sender, FromMe: e.FromMe, Emoji: e.Emoji, Timestamp: e.Timestamp})
	case "edited":
		if e.Timestamp == 0 {
			e.Timestamp = h.now().UnixMilli()
		}
		h.change(s, change{chat: e.Chat, id: e.ID, text: e.Text, atMs: e.Timestamp, by: e.By})
	case "deleted":
		h.change(s, change{chat: e.Chat, id: e.ID, by: e.By, deleted: true})
	case "seen":
		chats, err := h.store.Seen(s.id, e.Chat, e.Sender, e.PushName, e.IDs, e.UpToMs)
		if err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
		}
		for _, chat := range chats {
			h.emitChat(s.id, chat)
		}
	case "typing":
		h.emit("typing", Typing{Network: s.id, Chat: e.Chat, Sender: e.Sender, SenderName: e.PushName, Typing: e.On})
	case "read":
		if err := h.store.MarkRead(s.id, e.Chat); err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
		}
		h.emit("read", ReadEvent{Network: s.id, Chat: e.Chat, MessageID: e.ID})
	}
}

// readable is whether the network's own servers can read its chats.
func (h *Hub) readable(s *slot) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := s.net.(Readable)
	return ok
}

func hasFile(kind string) bool { return kind != "text" && kind != "other" }

// loginEnded finishes a login. After a link the network gets HoldAfterLogin for the history that follows.
func (h *Hub) loginEnded(s *slot, gen int, step LoginStep) {
	info := h.info(s)
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.gen != gen || !s.login {
		return
	}
	s.login = false
	s.info = info
	h.emit("login", step)
	if step.Type == LoginComplete {
		h.emit("account", h.accountLocked(s))
		h.holdLocked(s, HoldAfterLogin)
	}
}

// stateOf names a network's "state" event as an account state; disconnects are transient until the hub says sleep.
func stateOf(goState string) string {
	switch goState {
	case "connected":
		return StateConnected
	case "logged_out":
		return StateBadCredentials
	}
	// "disconnected", WhatsApp's "replaced" (another client took the session) and Signal's "error".
	return StateTransientDisconnect
}

func kindOf(k string) string {
	switch k {
	case "text", "image", "video", "audio", "voice", "file", "sticker":
		return k
	}
	return "other"
}

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
