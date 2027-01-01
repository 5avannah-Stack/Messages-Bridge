package standby

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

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
		// One row per person and message; who is empty for the person's own. One taken back stays as an empty emoji, so an
		// older copy from history can't bring it back.
		`CREATE TABLE IF NOT EXISTS reaction (
			network TEXT NOT NULL, chat TEXT NOT NULL, message TEXT NOT NULL, who TEXT NOT NULL, emoji TEXT NOT NULL,
			time_ms INTEGER NOT NULL, PRIMARY KEY (network, chat, message, who))`,
		`CREATE TABLE IF NOT EXISTS network (
			network TEXT PRIMARY KEY, standby INTEGER NOT NULL DEFAULT 0, last_up_ms INTEGER NOT NULL DEFAULT 0)`,
		// An edit or a delete that came before its message, as history can bring them.
		`CREATE TABLE IF NOT EXISTS change (
			network TEXT NOT NULL, chat TEXT NOT NULL, id TEXT NOT NULL, text TEXT NOT NULL, time_ms INTEGER NOT NULL,
			by TEXT NOT NULL, deleted INTEGER NOT NULL, PRIMARY KEY (network, chat, id))`,
		// How far each of the others has read the person's messages.
		`CREATE TABLE IF NOT EXISTS seen (
			network TEXT NOT NULL, chat TEXT NOT NULL, who TEXT NOT NULL, name TEXT NOT NULL, up_to_ms INTEGER NOT NULL,
			PRIMARY KEY (network, chat, who))`,
		// What the phone's client hasn't confirmed yet (phone.go). A row names what happened; the store has the rest.
		`CREATE TABLE IF NOT EXISTS event (
			seq INTEGER PRIMARY KEY AUTOINCREMENT, event TEXT NOT NULL, network TEXT NOT NULL, chat TEXT NOT NULL, id TEXT NOT NULL,
			changed TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("store tables: %w", err)
		}
	}
	for _, add := range []struct {
		table   string
		columns []string
	}{
		// Protocol 2, then 3, then 4.
		{"message", []string{"source TEXT NOT NULL DEFAULT ''", "mime TEXT NOT NULL DEFAULT ''", "file_name TEXT NOT NULL DEFAULT ''", "size INTEGER NOT NULL DEFAULT 0",
			"seconds INTEGER NOT NULL DEFAULT 0", "media TEXT NOT NULL DEFAULT ''", "path TEXT NOT NULL DEFAULT ''"}},
		{"message", []string{"edited_ms INTEGER NOT NULL DEFAULT 0", "deleted INTEGER NOT NULL DEFAULT 0"}},
		{"message", []string{"link TEXT NOT NULL DEFAULT ''"}},
		{"chat", []string{"handle TEXT NOT NULL DEFAULT ''", "server_id TEXT NOT NULL DEFAULT ''", "preview_kind TEXT NOT NULL DEFAULT ''"}},
	} {
		if err := addColumns(db, add.table, add.columns); err != nil {
			db.Close()
			return nil, fmt.Errorf("store columns: %w", err)
		}
	}
	return &Store{db: db}, nil
}

// addColumns gives a table made before them its columns, all or none; what it holds stays.
func addColumns(db *sql.DB, table string, columns []string) error {
	first, _, _ := strings.Cut(columns[0], " ")
	var has int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, first).Scan(&has); err != nil || has > 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, column := range columns {
		if _, err := tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

// PutChat merges c in: empty fields keep what's stored, a negative unread keeps the count, and the last activity
// only moves forward. group is null when c doesn't say whether it is one.
func (s *Store) PutChat(c Chat, group *bool) error {
	_, err := s.db.Exec(`INSERT INTO chat (network, id, name, grp, phone, handle, server_id, last_ms, unread, e2ee)
		VALUES (?, ?, ?, COALESCE(?, 0), ?, ?, ?, ?, MAX(?, 0), ?)
		ON CONFLICT (network, id) DO UPDATE SET
			name = CASE WHEN excluded.name != '' THEN excluded.name ELSE name END,
			grp = COALESCE(?, grp),
			phone = CASE WHEN excluded.phone != '' THEN excluded.phone ELSE phone END,
			handle = CASE WHEN excluded.handle != '' THEN excluded.handle ELSE handle END,
			server_id = CASE WHEN excluded.server_id != '' THEN excluded.server_id ELSE server_id END,
			last_ms = MAX(last_ms, excluded.last_ms),
			unread = CASE WHEN ? >= 0 THEN excluded.unread ELSE unread END,
			e2ee = MAX(e2ee, excluded.e2ee)`,
		c.Network, c.ID, c.Name, group, c.Phone, c.Handle, c.ServerID, c.LastMs, c.Unread, c.EndToEnd, group, c.Unread)
	return err
}

const chatColumns = `network, id, name, grp, phone, last_ms, unread, e2ee, preview, preview_from_me,
	handle, server_id, preview_kind`

func (s *Store) Chat(network, id string) (Chat, bool, error) {
	rows, err := s.db.Query(`SELECT `+chatColumns+` FROM chat WHERE network = ? AND id = ?`, network, id)
	if err != nil {
		return Chat{}, false, err
	}
	chats, err := s.withSeen(scanChats(rows))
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
	return s.withSeen(scanChats(rows))
}

// withSeen adds how far the others have read the person's messages in each chat, and who has read the newest of those.
func (s *Store) withSeen(chats []Chat, err error) ([]Chat, error) {
	for i := range chats {
		c := &chats[i]
		c.SeenBy = []string{}
		if err != nil {
			return nil, err
		}
		if err = s.db.QueryRow(`SELECT COALESCE(MAX(up_to_ms), 0) FROM seen WHERE network = ? AND chat = ?`, c.Network, c.ID).Scan(&c.SeenMs); err != nil || c.SeenMs == 0 {
			continue
		}
		var rows *sql.Rows
		rows, err = s.db.Query(`SELECT COALESCE(NULLIF(name, ''), (SELECT sender_name FROM message WHERE network = seen.network AND chat = seen.chat
				AND sender = seen.who AND sender_name != '' ORDER BY time_ms DESC LIMIT 1), '') FROM seen
			WHERE network = ? AND chat = ? AND up_to_ms >= COALESCE((SELECT MAX(time_ms) FROM message
				WHERE network = seen.network AND chat = seen.chat AND from_me = 1 AND time_ms <= ?), 0) ORDER BY up_to_ms, who`, c.Network, c.ID, c.SeenMs)
		if err != nil {
			continue
		}
		for err == nil && rows.Next() {
			var name string
			if err = rows.Scan(&name); err == nil && name != "" {
				c.SeenBy = append(c.SeenBy, name)
			}
		}
		rows.Close()
	}
	return chats, err
}

// Seen records that who has read the person's messages up to the newest of ids, in whichever chats those are, or up to
// upToMs in chat. It returns the chats where that is news.
func (s *Store) Seen(network, chat, who, name string, ids []string, upToMs int64) ([]string, error) {
	upTo := map[string]int64{}
	if upToMs > 0 {
		upTo[chat] = upToMs
	}
	for _, id := range ids {
		rows, err := s.db.Query(`SELECT chat, time_ms FROM message WHERE network = ? AND id = ? AND from_me = 1 AND (? = '' OR chat = ?)`, network, id, chat, chat)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var in string
			var at int64
			if err := rows.Scan(&in, &at); err != nil {
				rows.Close()
				return nil, err
			}
			upTo[in] = max(upTo[in], at)
		}
		rows.Close()
	}
	var changed []string
	for in, at := range upTo {
		res, err := s.db.Exec(`INSERT INTO seen (network, chat, who, name, up_to_ms) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (network, chat, who) DO UPDATE SET up_to_ms = excluded.up_to_ms, name = excluded.name WHERE excluded.up_to_ms > up_to_ms`,
			network, in, who, name, at)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = append(changed, in)
		}
	}
	slices.Sort(changed)
	return changed, nil
}

// change is an edit of a message, or its delete for everyone. by is who made it: "me" for the person, and empty when the
// network has made sure of it.
type change struct {
	chat, id, text, by string
	atMs               int64
	deleted            bool
}

// fits says whether the one who made c may change m. WhatsApp leaves that to the receiver: only a message's sender edits
// it, and only they or a group's admin, whom WhatsApp checks, delete it.
func (c change) fits(m Message, group bool) bool {
	switch {
	case c.by == "":
		return true
	case c.by == "me":
		return m.FromMe
	case c.deleted && group:
		return true
	case m.FromMe:
		return false
	}
	// The same person can be named by number in one message and by WhatsApp's own id in the next.
	user, server, _ := strings.Cut(c.by, "@")
	was, on, _ := strings.Cut(m.Sender, "@")
	was, _, _ = strings.Cut(was, ":")
	return server != on || user == was
}

// with is m after c.
func (c change) with(m Message) Message {
	if !c.deleted {
		// The card was for the text before.
		m.Text, m.Edited, m.Link = c.text, c.atMs, nil
		return m
	}
	return Message{Network: m.Network, Chat: m.Chat, ID: m.ID, Sender: m.Sender, SenderName: m.SenderName, SenderPhone: m.SenderPhone,
		FromMe: m.FromMe, Timestamp: m.Timestamp, Kind: "text", History: m.History, LocalID: m.LocalID, Deleted: true}
}

// Change applies c to its message, and a delete to the rest of its album, or keeps it until the message comes. It returns
// the messages it changed and the files that are left without one.
func (s *Store) Change(network string, c change) (ids, files []string, err error) {
	rows, err := s.db.Query(`SELECT `+messageColumns+` FROM message WHERE network = ? AND chat = ? AND (id = ? OR (? AND substr(id, 1, length(?) + 1) = ? || '|'))`,
		network, c.chat, c.id, c.deleted, c.id, c.id)
	if err != nil {
		return nil, nil, err
	}
	msgs, err := scanMessages(rows)
	if err != nil {
		return nil, nil, err
	}
	if len(msgs) == 0 {
		_, err := s.db.Exec(`INSERT INTO change (network, chat, id, text, time_ms, by, deleted) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (network, chat, id) DO UPDATE SET text = excluded.text, time_ms = excluded.time_ms, by = excluded.by, deleted = excluded.deleted
			WHERE deleted = 0 AND (excluded.deleted = 1 OR excluded.time_ms >= time_ms)`, network, c.chat, c.id, c.text, c.atMs, c.by, c.deleted)
		return nil, nil, err
	}
	group, err := s.isGroup(s.db, network, c.chat)
	if err != nil {
		return nil, nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	for _, m := range msgs {
		if m.Deleted || !c.fits(m, group) || (!c.deleted && (m.Edited >= c.atMs || m.Text == c.text)) {
			continue
		}
		now := c.with(m)
		if _, err := tx.Exec(`UPDATE message SET text = ?, edited_ms = ?, deleted = ?, kind = ?, reply_to = ?, mime = ?, file_name = ?, size = ?, seconds = ?, media = ?,
			path = ?, source = ?, link = ? WHERE network = ? AND chat = ? AND id = ?`, now.Text, now.Edited, now.Deleted, now.Kind, now.ReplyTo, now.Mime, now.FileName, now.Size,
			now.Seconds, now.Media, now.path, now.source, now.Link.column(), network, c.chat, m.ID); err != nil {
			return nil, nil, err
		}
		if now.Deleted {
			if _, err := tx.Exec(`DELETE FROM reaction WHERE network = ? AND chat = ? AND message = ?`, network, c.chat, m.ID); err != nil {
				return nil, nil, err
			}
			if m.path != "" {
				files = append(files, m.path)
			}
		}
		if _, err := tx.Exec(`UPDATE chat SET preview = ?, preview_kind = ? WHERE network = ? AND id = ? AND preview_ms = ?`, previewOf(now), previewKind(now), network, c.chat, m.Timestamp); err != nil {
			return nil, nil, err
		}
		ids = append(ids, m.ID)
	}
	return ids, files, tx.Commit()
}

// waiting is m after the change that came before it, if any.
func (s *Store) waiting(tx *sql.Tx, m Message) (Message, error) {
	var c change
	err := tx.QueryRow(`SELECT text, by, time_ms, deleted FROM change WHERE network = ? AND chat = ? AND (id = ? OR (deleted = 1 AND substr(?, 1, length(id) + 1) = id || '|'))
		ORDER BY deleted DESC LIMIT 1`, m.Network, m.Chat, m.ID, m.ID).Scan(&c.text, &c.by, &c.atMs, &c.deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	group, err := s.isGroup(tx, m.Network, m.Chat)
	if err != nil || !c.fits(m, group) {
		return m, err
	}
	return c.with(m), nil
}

func (s *Store) isGroup(db interface {
	QueryRow(query string, args ...any) *sql.Row
}, network, chat string) (bool, error) {
	var group bool
	err := db.QueryRow(`SELECT grp FROM chat WHERE network = ? AND id = ?`, network, chat).Scan(&group)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return group, err
}

// previewOf is what the list of chats says of its newest message: its words, or its kind, such as "image", which the
// client labels.
func previewOf(m Message) string {
	switch {
	case m.Deleted:
		return "deleted"
	case m.Text != "":
		return m.Text
	}
	return m.Kind
}

func previewKind(m Message) string {
	if m.Deleted {
		return "deleted"
	}
	return m.Kind
}

func scanChats(rows *sql.Rows) ([]Chat, error) {
	defer rows.Close()
	chats := []Chat{}
	for rows.Next() {
		var c Chat
		if err := rows.Scan(&c.Network, &c.ID, &c.Name, &c.Group, &c.Phone, &c.LastMs, &c.Unread, &c.EndToEnd, &c.Preview,
			&c.PreviewFromMe, &c.Handle, &c.ServerID, &c.PreviewKind); err != nil {
			return nil, err
		}
		chats = append(chats, c)
	}
	return chats, rows.Err()
}

// PutMessage stores m unless it's already there, and moves its chat along: last activity, the preview when it's the
// newest message, and one more unread for a live message from someone else. It returns false for a repeat, which can
// still say how to fetch media the store had no source for.
func (s *Store) PutMessage(m Message) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if m, err = s.waiting(tx, m); err != nil {
		return false, err
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO message (network, chat, id, sender, sender_name, sender_phone, from_me,
		time_ms, kind, text, reply_to, history, local_id, mime, file_name, size, seconds, media, path, source, edited_ms, deleted, link)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Network, m.Chat, m.ID, m.Sender, m.SenderName, m.SenderPhone, m.FromMe, m.Timestamp, m.Kind, m.Text,
		m.ReplyTo, m.History, m.LocalID, m.Mime, m.FileName, m.Size, m.Seconds, m.Media, m.path, m.source, m.Edited, m.Deleted, m.Link.column())
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if m.source != "" {
			if _, err := tx.Exec(`UPDATE message SET source = ?, mime = ?, media = CASE WHEN path = '' THEN ? ELSE media END
				WHERE network = ? AND chat = ? AND id = ? AND source = '' AND deleted = 0`, m.source, m.Mime, MediaAway, m.Network, m.Chat, m.ID); err != nil {
				return false, err
			}
		}
		return false, tx.Commit()
	}
	unread := 0
	if !m.FromMe && !m.History {
		unread = 1
	}
	// SQLite evaluates every SET against the row as it was, so the order of the assignments doesn't matter.
	if _, err := tx.Exec(`INSERT INTO chat (network, id, last_ms, unread, preview, preview_from_me, preview_ms, preview_kind)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (network, id) DO UPDATE SET unread = unread + excluded.unread,
			last_ms = MAX(last_ms, excluded.last_ms),
			preview = CASE WHEN excluded.preview_ms >= preview_ms THEN excluded.preview ELSE preview END,
			preview_from_me = CASE WHEN excluded.preview_ms >= preview_ms THEN excluded.preview_from_me ELSE preview_from_me END,
			preview_kind = CASE WHEN excluded.preview_ms >= preview_ms THEN excluded.preview_kind ELSE preview_kind END,
			preview_ms = MAX(preview_ms, excluded.preview_ms)`,
		m.Network, m.Chat, m.Timestamp, unread, previewOf(m), m.FromMe, m.Timestamp, previewKind(m)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

const messageColumns = `network, chat, id, sender, sender_name, sender_phone, from_me, time_ms, kind, text, reply_to,
	history, local_id, mime, file_name, size, seconds, media, path, source, edited_ms, deleted, link`

func (s *Store) Message(network, chat, id string) (Message, bool, error) {
	rows, err := s.db.Query(`SELECT `+messageColumns+` FROM message WHERE network = ? AND chat = ? AND id = ?`,
		network, chat, id)
	if err != nil {
		return Message{}, false, err
	}
	msgs, err := s.withReactions(scanMessages(rows))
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
	msgs, err := s.withReactions(scanMessages(rows))
	if err != nil {
		return nil, false, err
	}
	if len(msgs) > limit {
		return msgs[:limit], true, nil
	}
	return msgs, false, nil
}

// column is how a message's row keeps its link: as JSON, "" without one.
func (l *Link) column() string {
	if l == nil {
		return ""
	}
	data, err := json.Marshal(l)
	if err != nil {
		panic(err) // strings and bytes always marshal
	}
	return string(data)
}

func scanMessages(rows *sql.Rows) ([]Message, error) {
	defer rows.Close()
	msgs := []Message{}
	for rows.Next() {
		var m Message
		var link string
		if err := rows.Scan(&m.Network, &m.Chat, &m.ID, &m.Sender, &m.SenderName, &m.SenderPhone, &m.FromMe,
			&m.Timestamp, &m.Kind, &m.Text, &m.ReplyTo, &m.History, &m.LocalID, &m.Mime, &m.FileName, &m.Size, &m.Seconds,
			&m.Media, &m.path, &m.source, &m.Edited, &m.Deleted, &link); err != nil {
			return nil, err
		}
		if link != "" {
			if err := json.Unmarshal([]byte(link), &m.Link); err != nil {
				return nil, fmt.Errorf("a message's link: %w", err)
			}
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// withReactions adds what people gave each message, oldest first. A reaction's name is the one its sender last wrote
// under, since the networks name only their id.
func (s *Store) withReactions(msgs []Message, err error) ([]Message, error) {
	for i := range msgs {
		if err != nil {
			return nil, err
		}
		msgs[i].Reactions, err = s.reactions(msgs[i])
	}
	return msgs, err
}

func (s *Store) reactions(m Message) ([]Reaction, error) {
	rows, err := s.db.Query(`SELECT who, emoji, time_ms, COALESCE((SELECT sender_name FROM message WHERE network = r.network
		AND chat = r.chat AND sender = r.who AND sender_name != '' ORDER BY time_ms DESC LIMIT 1), '') FROM reaction r
		WHERE network = ? AND chat = ? AND message = ? AND emoji != '' ORDER BY time_ms, who`, m.Network, m.Chat, m.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Reaction{}
	for rows.Next() {
		var r Reaction
		if err := rows.Scan(&r.Sender, &r.Emoji, &r.Timestamp, &r.SenderName); err != nil {
			return nil, err
		}
		r.FromMe = r.Sender == ""
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutReaction stores r in place of that person's reaction before it, unless that one is newer. The message may still be
// on its way. It returns whether anything changed.
func (s *Store) PutReaction(network, chat, message string, r Reaction) (bool, error) {
	who := r.Sender
	if r.FromMe {
		who = ""
	} else if who == "" {
		return false, nil
	}
	var before string
	var at int64
	err := s.db.QueryRow(`SELECT emoji, time_ms FROM reaction WHERE network = ? AND chat = ? AND message = ? AND who = ?`,
		network, chat, message, who).Scan(&before, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if at > r.Timestamp {
		return false, nil
	}
	_, err = s.db.Exec(`INSERT OR REPLACE INTO reaction (network, chat, message, who, emoji, time_ms) VALUES (?, ?, ?, ?, ?, ?)`,
		network, chat, message, who, r.Emoji, r.Timestamp)
	return err == nil && before != r.Emoji, err
}

// SetMedia records where a message's media was saved, or with no path what became of it.
func (s *Store) SetMedia(network, chat, id, media, path string) error {
	_, err := s.db.Exec(`UPDATE message SET media = ?, path = ? WHERE network = ? AND chat = ? AND id = ?`, media, path, network, chat, id)
	return err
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
	for _, table := range []string{"chat", "message", "reaction", "send", "network", "change", "seen", "event"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE network = ?`, network); err != nil {
			return err
		}
	}
	return tx.Commit()
}
