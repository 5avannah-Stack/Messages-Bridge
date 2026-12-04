package standby

import "errors"

// ErrLocked means another helper holds the data folder's lock (docs/DESKTOP.md: exit code 3).
var ErrLocked = errors.New("another messages-standby runs on this folder")

// Lock takes the lock file at path for as long as the process runs; the system drops it when the process ends,
// however it ends. The returned function drops it earlier.
func Lock(path string) (func(), error) { return lock(path) }
