package standby

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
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
// connected. It is the Android app's Hub without Messages' listener, wakes and stored event log.
type Hub struct {
	dir   string
	store *Store
	emit  func(event string, data any)
	now   func() time.Time
	// sendWait is a field so tests can shorten it.
	sendWait time.Duration

	mu    sync.Mutex
	slots map[string]*slot
	order []*slot
}

type slot struct {
	id      string
	factory Factory
	work    chan func() // sends and read receipts, in order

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
	connJobs       []func()  // connects and disconnects, run in order (queueLocked)
	connRunning    bool
}

// netInfo is what the Network says about its account, read outside the hub's lock.
type netInfo struct {
	linked    bool
	id, phone string
}

func readInfo(n Network) netInfo {
	id, phone := n.Account()
	return netInfo{linked: n.LoggedIn(), id: id, phone: phone}
}

// NewHub opens each network in its subfolder of dir. Nothing connects until Run.
func NewHub(dir string, store *Store, factories []Factory, emit func(event string, data any), now func() time.Time) (*Hub, error) {
	h := &Hub{dir: dir, store: store, emit: emit, now: now, sendWait: sendWait, slots: map[string]*slot{}}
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
			s.holdUntil = later(s.holdUntil, now.Add(HoldRequest))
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

func (h *Hub) StartLogin(network string) (LoginStep, error) {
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
	n := s.net
	h.mu.Unlock()
	code, err := n.LoginQR()
	if err != nil {
		h.mu.Lock()
		s.login = false
		h.mu.Unlock()
		return LoginStep{}, errorf(CodeInternal, "%v", err)
	}
	return LoginStep{Network: network, Type: LoginQR, QR: code}, nil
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
	h.holdLocked(s, HoldRequest)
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
	wanted := !s.standby || now.Before(s.holdUntil)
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

// Send queues a text and returns at once; the outcome comes as a "send" event, the sent message first as a "message"
// event carrying localID, since neither network echoes what this device sends.
func (h *Hub) Send(network, chat, text, localID string) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	switch {
	case chat == "":
		return errorf(CodeBadRequest, "no chat")
	case text == "":
		return errorf(CodeBadRequest, "no text")
	case localID == "":
		return errorf(CodeBadRequest, "no localId")
	}
	h.mu.Lock()
	linked := s.info.linked
	h.mu.Unlock()
	if !linked {
		return errorf(CodeNotLoggedIn, "not logged in")
	}
	used, err := h.store.SendExists(network, localID)
	if err != nil {
		return err
	}
	if used {
		return errorf(CodeBadRequest, "localId already used")
	}
	if err := h.store.PutSend(network, localID, chat, sendQueued, "", "", h.now().UnixMilli()); err != nil {
		return err
	}
	h.mu.Lock()
	h.holdLocked(s, HoldRequest)
	n, gen, self := s.net, s.gen, s.info.id
	h.mu.Unlock()
	s.work <- func() {
		if !h.waitConnected(s, gen) {
			h.finishSend(s, localID, chat, "", "offline")
			return
		}
		id, err := n.SendText(chat, text)
		if err != nil {
			log.Printf("%s: send failed (%T)", network, err)
			h.finishSend(s, localID, chat, "", err.Error())
			return
		}
		h.putMessage(s, Message{Network: network, Chat: chat, ID: id, Sender: self, FromMe: true,
			Timestamp: h.now().UnixMilli(), Kind: "text", Text: text, LocalID: localID})
		h.finishSend(s, localID, chat, id, "")
	}
	return nil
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
	h.holdLocked(s, HoldRequest)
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
	if !isNew {
		return
	}
	h.emit("message", m)
	if !m.History {
		h.emitChat(s.id, m.Chat)
	}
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
	Group       bool   `json:"group"`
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
}

func (h *Hub) onEvent(s *slot, gen int, kind string, payload []byte) {
	h.mu.Lock()
	stale := s.gen != gen
	h.mu.Unlock()
	if stale {
		return
	}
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
		// Both networks are end-to-end encrypted.
		c := Chat{Network: s.id, ID: e.ID, Name: e.Name, Group: e.Group, Phone: e.Phone, LastMs: e.LastMs, Unread: unread, EndToEnd: true}
		if err := h.store.PutChat(c); err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
			return
		}
		h.emitChat(s.id, e.ID)
	case "message":
		h.putMessage(s, Message{Network: s.id, Chat: e.Chat, ID: e.ID, Sender: e.Sender, SenderName: e.PushName,
			SenderPhone: e.SenderPhone, FromMe: e.FromMe, Timestamp: e.Timestamp, Kind: kindOf(e.Kind), Text: e.Text,
			ReplyTo: e.ReplyTo, History: e.History})
	case "read":
		if err := h.store.MarkRead(s.id, e.Chat); err != nil {
			log.Printf("%s: store failed (%T)", s.id, err)
		}
		h.emit("read", ReadEvent{Network: s.id, Chat: e.Chat, MessageID: e.ID})
	}
	// "media": media isn't shown on the desktop yet (docs/DESKTOP.md).
}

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
