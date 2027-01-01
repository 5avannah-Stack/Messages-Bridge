// Package sqlite opens the networks' stores, the same way for each.
package sqlite

import (
	"database/sql"
	"fmt"

	_ "github.com/mattn/go-sqlite3"
)

// Open opens a store with SQLite's own C code. A Go translation of it ends at once on an x86_64 Android as a program of
// its own, since it asks the system in ways Android's filter forbids there. whatsmeow refuses a store without foreign
// keys; WAL lets reads run while a sync writes.
func Open(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	return db, nil
}
