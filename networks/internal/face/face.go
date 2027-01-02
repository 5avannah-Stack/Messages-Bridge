// Package face keeps the pictures of a network's people and groups in a folder, and asks the network for each at most
// once a day.
package face

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const fresh = 24 * time.Hour

// Limit is the largest picture taken, far above what the networks send.
const Limit = 4 << 20

// Store is one network's pictures.
type Store struct {
	Dir string

	one sync.Mutex // a list that opens asks for many at once, and the network gets them one by one
}

// Get is the file with id's picture, or "" when it has none. fetch gets the picture, or nothing for none; it is nil while
// the network isn't connected, and then, as when it fails, the picture from before stays.
func (s *Store) Get(id string, fetch func() ([]byte, error)) (string, error) {
	sum := sha256.Sum256([]byte(id))
	path := filepath.Join(s.Dir, "face-"+hex.EncodeToString(sum[:16])+".jpg")
	if at, ok := kept(path); ok && time.Since(at) < fresh {
		return shown(path), nil
	}
	s.one.Lock()
	defer s.one.Unlock()
	at, ok := kept(path)
	if fetch == nil || ok && time.Since(at) < fresh {
		return shown(path), nil
	}
	data, err := fetch()
	if err != nil {
		if ok {
			return shown(path), nil
		}
		return "", err
	}
	if len(data) > Limit {
		data = nil
	}
	// Whole or not at all: the app may be reading the one from before.
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return "", err
	}
	return shown(path), nil
}

func kept(path string) (time.Time, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// shown is path when it holds a picture; an empty file says that there is none.
func shown(path string) string {
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		return ""
	}
	return path
}
