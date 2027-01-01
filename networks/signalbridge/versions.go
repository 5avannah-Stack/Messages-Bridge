package signalbridge

import (
	"strings"
)

// Signal names a message by its sender and time, and an edit gives it a new time: whoever reacts to it, deletes, answers
// or reads it afterwards names the edit. The app knows a message by one id, so the bridge keeps which message each edit
// is of. A message may be edited ten times.
const versionsTable = `
	CREATE TABLE IF NOT EXISTS bridge_version (
		id       TEXT PRIMARY KEY, -- the edit, as a message id
		original TEXT NOT NULL,    -- the id the message came with
		ts       INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS bridge_version_original ON bridge_version (original, ts);`

func (b *Bridge) noteVersion(id, original string) {
	if _, ts, err := parseMessageID(id); err == nil && id != original {
		_, _ = b.db.Exec(`INSERT OR IGNORE INTO bridge_version (id, original, ts) VALUES (?, ?, ?)`, id, original, int64(ts))
	}
}

// original is the id the app knows a message by.
func (b *Bridge) original(id string) string {
	var original string
	if b.db.QueryRow(`SELECT original FROM bridge_version WHERE id = ?`, id).Scan(&original) != nil {
		return id
	}
	return original
}

// latest is the id Signal knows a message by now.
func (b *Bridge) latest(id string) string {
	if parts := strings.SplitN(id, "|", 3); len(parts) == 3 {
		id = parts[0] + "|" + parts[1]
	}
	var latest string
	if b.db.QueryRow(`SELECT id FROM bridge_version WHERE original = ? ORDER BY ts DESC LIMIT 1`, id).Scan(&latest) != nil {
		return id
	}
	return latest
}
