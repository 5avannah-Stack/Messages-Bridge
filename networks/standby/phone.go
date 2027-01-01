package standby

import (
	"context"
	"fmt"
	"log"
	"time"
)

// Timing on a phone (docs/DESKTOP.md, On a phone).
const (
	// holdPhone keeps a network connected after a request; each one starts it again.
	holdPhone = time.Minute
	// A catch-up ends once nothing came for quiet, which is longer than the pause between two of Instagram's pages, five
	// seconds, with a slow answer on top, and after catchUpMax in any case.
	quiet      = 15 * time.Second
	catchUpMax = 90 * time.Second
	maxWake    = 5 * time.Minute
)

// NewPhoneHub is NewHub for a phone, where nothing may stay connected by itself: the networks connect while the client
// listens, for a while after a wake or a request, and for a catch-up. The client can be gone at any moment, so events
// wait in the store until it confirms them.
func NewPhoneHub(dir string, store *Store, factories []Factory, push func(event string, seq int64, data any), now func() time.Time) (*Hub, error) {
	return newHub(&Hub{dir: dir, store: store, push: push, now: now, hold: holdPhone, phone: true}, factories)
}

// Event is one that waited, as it's pushed.
type Event struct {
	Seq   int64  `json:"seq"`
	Event string `json:"event"`
	Data  any    `json:"data"`
}

// emit pushes an event. On a phone it's stored first, unless it means nothing later: a login's step, or someone typing.
func (h *Hub) emit(event string, data any) {
	if !h.phone {
		h.push(event, 0, data)
		return
	}
	h.log.Lock()
	defer h.log.Unlock()
	var seq int64
	if r, kept := reference(data); kept {
		r.event = event
		var err error
		if seq, err = h.store.PutEvent(r); err != nil {
			log.Printf("%s: event not stored (%T)", r.network, err)
		}
	}
	h.push(event, seq, data)
}

// reference is what of data its stored event names, and whether it's stored at all.
func reference(data any) (eventRow, bool) {
	switch d := data.(type) {
	case Account:
		return eventRow{network: d.Network}, true
	case Chat:
		return eventRow{network: d.Network, chat: d.ID}, true
	case Message:
		return eventRow{network: d.Network, chat: d.Chat, id: d.ID, changed: d.Changed}, true
	case SendResult:
		return eventRow{network: d.Network, chat: d.Chat, id: d.LocalID}, true
	case ReadEvent:
		return eventRow{network: d.Network, chat: d.Chat, id: d.MessageID}, true
	}
	return eventRow{}, false
}

// Events are the unconfirmed ones after a seq, oldest first, with what they name as it is now. A logout takes its
// network's with it (Store.Wipe), so none is about something that is gone.
func (h *Hub) Events(after int64, limit int) ([]Event, error) {
	if !h.phone {
		return nil, errorf(CodeUnsupported, "events aren't kept")
	}
	rows, err := h.store.events(after, pageLimit(limit))
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		data, err := h.data(r)
		if err != nil {
			return nil, err
		}
		if data != nil {
			out = append(out, Event{Seq: r.seq, Event: r.event, Data: data})
		}
	}
	return out, nil
}

func (h *Hub) data(r eventRow) (any, error) {
	s, ok := h.slots[r.network]
	if !ok {
		return nil, nil
	}
	switch r.event {
	case "account":
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.accountLocked(s), nil
	case "chat":
		c, ok, err := h.store.Chat(r.network, r.chat)
		if err != nil || !ok {
			return nil, err
		}
		return c, nil
	case "message", "messageChanged":
		m, ok, err := h.store.Message(r.network, r.chat, r.id)
		if err != nil || !ok {
			return nil, err
		}
		m.Changed = r.changed
		return m, nil
	case "send":
		r, ok, err := h.store.sendResult(r.network, r.id)
		if err != nil || !ok {
			return nil, err
		}
		return r, nil
	case "read":
		return ReadEvent{Network: r.network, Chat: r.chat, MessageID: r.id}, nil
	}
	return nil, fmt.Errorf("unknown stored event %q", r.event)
}

// Ack confirms every event up to seq.
func (h *Hub) Ack(seq int64) error { return h.store.dropEvents(seq) }

// Listen says whether the client is there for the networks: while it is, those not on standby stay connected.
func (h *Hub) Listen(on bool) error {
	if !h.phone {
		return errorf(CodeUnsupported, "always listening")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listening = on
	for _, s := range h.order {
		h.reconcileLocked(s)
	}
	return nil
}

// dueLocked is whether a wake is for s: one on standby skips it, unless it hasn't been connected for Keepalive, which
// keeps a linked device from being unlinked and shows an ended session before the client needs it.
func (h *Hub) dueLocked(s *slot) bool {
	return s.info.linked && s.state != StateBadCredentials && (!s.standby || h.now().UnixMilli()-s.lastUpMs >= Keepalive.Milliseconds())
}

// Wake keeps a network connected for d from now, since its own app on the phone heard something.
func (h *Hub) Wake(network string, d time.Duration) error {
	s, err := h.slot(network)
	if err != nil {
		return err
	}
	if d <= 0 || d > maxWake {
		return errorf(CodeBadRequest, "no such time")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dueLocked(s) {
		h.holdLocked(s, d)
	}
	return nil
}

// CatchUp connects every network that's due, waits until they have nothing more to say, and lets go. It catches what
// no notification announced, such as muted chats. False when there is none to connect.
func (h *Hub) CatchUp(ctx context.Context) bool {
	h.mu.Lock()
	var due []*slot
	for _, s := range h.order {
		if h.dueLocked(s) {
			s.catchingUp = true
			due = append(due, s)
			h.reconcileLocked(s)
		}
	}
	h.mu.Unlock()
	if len(due) == 0 {
		return false
	}
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, s := range due {
			s.catchingUp = false
			h.reconcileLocked(s)
		}
	}()
	start := h.now()
	up := start
	t := time.NewTicker(catchUpTick)
	defer t.Stop()
	for h.now().Sub(start) < catchUpMax {
		select {
		case <-ctx.Done():
			return true
		case <-t.C:
		}
		// Quiet counts only once every network is up, since a slow connection says nothing meanwhile.
		if h.comingUp(due) {
			up = h.now()
		}
		if h.now().Sub(later(up, time.UnixMilli(h.lastAct.Load()))) >= quiet {
			break
		}
	}
	return true
}

var catchUpTick = time.Second

func (h *Hub) comingUp(slots []*slot) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range slots {
		if s.state == StateConnecting || s.state == StateTransientDisconnect {
			return true
		}
	}
	return false
}

type eventRow struct {
	seq                      int64
	event, network, chat, id string
	changed                  string // Message.Changed
}

// PutEvent stores an event and returns its seq, which grows even after confirmed ones are gone.
func (s *Store) PutEvent(r eventRow) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO event (event, network, chat, id, changed) VALUES (?, ?, ?, ?, ?)`, r.event, r.network, r.chat, r.id, r.changed)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) events(after int64, limit int) ([]eventRow, error) {
	rows, err := s.db.Query(`SELECT seq, event, network, chat, id, changed FROM event WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []eventRow
	for rows.Next() {
		var r eventRow
		if err := rows.Scan(&r.seq, &r.event, &r.network, &r.chat, &r.id, &r.changed); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) dropEvents(upTo int64) error {
	_, err := s.db.Exec(`DELETE FROM event WHERE seq <= ?`, upTo)
	return err
}

// sendResult is how a send ended; false for one still on its way.
func (s *Store) sendResult(network, localID string) (SendResult, bool, error) {
	rows, err := s.db.Query(`SELECT chat, state, message_id, error FROM send WHERE network = ? AND local_id = ? AND state != ?`, network, localID, sendQueued)
	if err != nil {
		return SendResult{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return SendResult{}, false, rows.Err()
	}
	var state int
	r := SendResult{LocalID: localID, Network: network}
	if err := rows.Scan(&r.Chat, &state, &r.ID, &r.Error); err != nil {
		return SendResult{}, false, err
	}
	r.OK = state == sendSent
	return r, true, nil
}
