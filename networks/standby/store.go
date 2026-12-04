package standby

import (
	"database/sql"
	"errors"
	"fmt"

	"cz.teous/messages-bridge/networks/internal/sqlite"
)

// Store is standby.db: every network's chats, messages and sends, and each network's settings. It mirrors the
// Android app's NetworkStore, with a network column instead of one database per network's folder.
type Store struct {
	db *sql.DB
}

// A send's state while it runs; it ends as sent or failed.
const (
	sendQueued = 0
	sendSent   = 1
	sendFailed = 2
)

// OpenStore opens (or creates) the store at path.
func OpenStore(path string) (*Store, error) {
	db, err := sqlite.Open(path)
	if err != nil {
		return nil, err
	}
	// One connection: writes come from several network goroutines, and SQLite takes one writer at a time anyway.
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS chat (
			network TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', grp INTEGER NOT NULL DEFAULT 0,
			phone TEXT NOT NULL DEFAULT '', last_ms INTEGER NOT NULL DEFAULT 0, unread INTEGER NOT NULL DEFAULT 0,
			e2ee INTEGER NOT NULL DEFAULT 0, preview TEXT NOT NULL DEFAULT '', preview_from_me INTEGER NOT NULL DEFAULT 0,
			preview_ms INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (network, id))`,
		`CREATE INDEX IF NOT EXISTS chat_last ON chat (network, last_ms)`,
		`CREATE TABLE IF NOT EXISTS message (
			network TEXT NOT NULL, chat TEXT NOT NULL, id TEXT NOT NULL, sender TEXT NOT NULL DEFAULT '',
			sender_name TEXT NOT NULL DEFAULT '', sender_phone TEXT NOT NULL DEFAULT '', from_me INTEGER NOT NULL,
			time_ms INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', reply_to TEXT NOT NULL DEFAULT '',
			history INTEGER NOT NULL DEFAULT 0, local_id TEXT NOT NULL DEFAULT '', PRIMARY KEY (network, chat, id))`,
		`CREATE INDEX IF NOT EXISTS message_time ON message (network, chat, time_ms, id)`,
		`CREATE TABLE IF NOT EXISTS send (
			network TEXT NOT NULL, local_id TEXT NOT NULL, chat TEXT NOT NULL, state INTEGER NOT NULL,
			message_id TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', time_ms INTEGER NOT NULL,
			PRIMARY KEY (network, local_id))`,
		`CREATE TABLE IF NOT EXISTS network (
			network TEXT PRIMARY KEY, standby INTEGER NOT NULL DEFAULT 0, last_up_ms INTEGER NOT NULL DEFAULT 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("store tables: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// PutChat merges c in: empty fields keep what's stored, a negative unread keeps the count, and the last activity
// only moves forward.
func (s *Store) PutChat(c Chat) error {
	_, err := s.db.Exec(`INSERT INTO chat (network, id, name, grp, phone, last_ms, unread, e2ee)
		VALUES (?, ?, ?, ?, ?, ?, MAX(?, 0), ?)
		ON CONFLICT (network, id) DO UPDATE SET
			name = CASE WHEN excluded.name != '' THEN excluded.name ELSE name END,
			grp = excluded.grp,
			phone = CASE WHEN excluded.phone != '' THEN excluded.phone ELSE phone END,
			last_ms = MAX(last_ms, excluded.last_ms),
			unread = CASE WHEN ? >= 0 THEN excluded.unread ELSE unread END,
			e2ee = MAX(e2ee, excluded.e2ee)`,
		c.Network, c.ID, c.Name, c.Group, c.Phone, c.LastMs, c.Unread, c.EndToEnd, c.Unread)
	return err
}

const chatColumns = `network, id, name, grp, phone, last_ms, unread, e2ee, preview, preview_from_me`

func (s *Store) Chat(network, id string) (Chat, bool, error) {
	rows, err := s.db.Query(`SELECT `+chatColumns+` FROM chat WHERE network = ? AND id = ?`, network, id)
	if err != nil {
		return Chat{}, false, err
	}
	chats, err := scanChats(rows)
	if err != nil || len(chats) == 0 {
		return Chat{}, false, err
	}
	return chats[0], true, nil
}

// Chats lists a network's chats, newest activity first.
func (s *Store) Chats(network string, offset, limit int) ([]Chat, error) {
	rows, err := s.db.Query(`SELECT `+chatColumns+` FROM chat WHERE network = ? ORDER BY last_ms DESC, id LIMIT ? OFFSET ?`,
		network, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanChats(rows)
}

func scanChats(rows *sql.Rows) ([]Chat, error) {
	defer rows.Close()
	chats := []Chat{}
	for rows.Next() {
		var c Chat
		if err := rows.Scan(&c.Network, &c.ID, &c.Name, &c.Group, &c.Phone, &c.LastMs, &c.Unread, &c.EndToEnd, &c.Preview,
			&c.PreviewFromMe); err != nil {
			return nil, err
		}
		chats = append(chats, c)
	}
	return chats, rows.Err()
}

// PutMessage stores m unless it's already there, and moves its chat along: last activity, the preview when it's the
// newest message, and one more unread for a live message from someone else. It returns false for a repeat.
func (s *Store) PutMessage(m Message) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO message (network, chat, id, sender, sender_name, sender_phone, from_me,
		time_ms, kind, text, reply_to, history, local_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Network, m.Chat, m.ID, m.Sender, m.SenderName, m.SenderPhone, m.FromMe, m.Timestamp, m.Kind, m.Text,
		m.ReplyTo, m.History, m.LocalID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	unread := 0
	if !m.FromMe && !m.History {
		unread = 1
	}
	// A message without text shows its kind, such as "image"; the client labels it.
	preview := m.Text
	if preview == "" {
		preview = m.Kind
	}
	// SQLite evaluates every SET against the row as it was, so the order of the assignments doesn't matter.
	if _, err := tx.Exec(`INSERT INTO chat (network, id, last_ms, unread, preview, preview_from_me, preview_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (network, id) DO UPDATE SET unread = unread + excluded.unread,
			last_ms = MAX(last_ms, excluded.last_ms),
			preview = CASE WHEN excluded.preview_ms >= preview_ms THEN excluded.preview ELSE preview END,
			preview_from_me = CASE WHEN excluded.preview_ms >= preview_ms THEN excluded.preview_from_me ELSE preview_from_me END,
			preview_ms = MAX(preview_ms, excluded.preview_ms)`,
		m.Network, m.Chat, m.Timestamp, unread, preview, m.FromMe, m.Timestamp); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

const messageColumns = `network, chat, id, sender, sender_name, sender_phone, from_me, time_ms, kind, text, reply_to,
	history, local_id`

func (s *Store) Message(network, chat, id string) (Message, bool, error) {
	rows, err := s.db.Query(`SELECT `+messageColumns+` FROM message WHERE network = ? AND chat = ? AND id = ?`,
		network, chat, id)
	if err != nil {
		return Message{}, false, err
	}
	msgs, err := scanMessages(rows)
	if err != nil || len(msgs) == 0 {
		return Message{}, false, err
	}
	return msgs[0], true, nil
}

// History is one page of a chat older than (beforeMs, beforeID), newest first; beforeMs 0 starts at the newest.
func (s *Store) History(network, chat string, beforeMs int64, beforeID string, limit int) ([]Message, bool, error) {
	var rows *sql.Rows
	var err error
	if beforeMs == 0 {
		rows, err = s.db.Query(`SELECT `+messageColumns+` FROM message WHERE network = ? AND chat = ?
			ORDER BY time_ms DESC, id DESC LIMIT ?`, network, chat, limit+1)
	} else {
		rows, err = s.db.Query(`SELECT `+messageColumns+` FROM message WHERE network = ? AND chat = ?
			AND (time_ms < ? OR (time_ms = ? AND id < ?)) ORDER BY time_ms DESC, id DESC LIMIT ?`,
			network, chat, beforeMs, beforeMs, beforeID, limit+1)
	}
	if err != nil {
		return nil, false, err
	}
	msgs, err := scanMessages(rows)
	if err != nil {
		return nil, false, err
	}
	if len(msgs) > limit {
		return msgs[:limit], true, nil
	}
	return msgs, false, nil
}

func scanMessages(rows *sql.Rows) ([]Message, error) {
	defer rows.Close()
	msgs := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Network, &m.Chat, &m.ID, &m.Sender, &m.SenderName, &m.SenderPhone, &m.FromMe,
			&m.Timestamp, &m.Kind, &m.Text, &m.ReplyTo, &m.History, &m.LocalID); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// MarkRead clears a chat's unread count.
func (s *Store) MarkRead(network, chat string) error {
	_, err := s.db.Exec(`UPDATE chat SET unread = 0 WHERE network = ? AND id = ?`, network, chat)
	return err
}

type sendRow struct {
	LocalID, Chat string
	State         int
}

// PutSend records a send's state.
func (s *Store) PutSend(network, localID, chat string, state int, messageID, errText string, timeMs int64) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO send (network, local_id, chat, state, message_id, error, time_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, network, localID, chat, state, messageID, errText, timeMs)
	return err
}

// SendExists says whether a localId was used before on this network.
func (s *Store) SendExists(network, localID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM send WHERE network = ? AND local_id = ?`, network, localID).Scan(&n)
	return n > 0, err
}

// QueuedSends are sends still running, such as those a killed helper left behind.
func (s *Store) QueuedSends(network string) ([]sendRow, error) {
	rows, err := s.db.Query(`SELECT local_id, chat, state FROM send WHERE network = ? AND state = ?`, network, sendQueued)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sendRow
	for rows.Next() {
		var r sendRow
		if err := rows.Scan(&r.LocalID, &r.Chat, &r.State); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Settings are a network's standby flag and when it last connected, in ms.
func (s *Store) Settings(network string) (standby bool, lastUpMs int64, err error) {
	err = s.db.QueryRow(`SELECT standby, last_up_ms FROM network WHERE network = ?`, network).Scan(&standby, &lastUpMs)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, nil
	}
	return standby, lastUpMs, err
}

func (s *Store) SetStandby(network string, standby bool) error {
	_, err := s.db.Exec(`INSERT INTO network (network, standby) VALUES (?, ?)
		ON CONFLICT (network) DO UPDATE SET standby = excluded.standby`, network, standby)
	return err
}

func (s *Store) SetLastUp(network string, ms int64) error {
	_, err := s.db.Exec(`INSERT INTO network (network, last_up_ms) VALUES (?, ?)
		ON CONFLICT (network) DO UPDATE SET last_up_ms = excluded.last_up_ms`, network, ms)
	return err
}

// Wipe deletes everything a network has here, settings included: what a logout leaves.
func (s *Store) Wipe(network string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"chat", "message", "send", "network"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE network = ?`, network); err != nil {
			return err
		}
	}
	return tx.Commit()
}
