// Package ownwrite records the project files jk writes by itself (the lock, the agent wiring), so
// that a watch (jk watch, jk dev) can tell jk's own write from a person's edit: a file whose bytes
// are what jk last wrote to it is jk's, and wakes nothing; any other bytes are an edit. The record
// is one small file per path under the jk home, written before the file itself, so a watch that
// sees the new file finds its record already there. Client and daemon share it through the home.
package ownwrite

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/cas"
)

// Dir is the records' directory under the jk home.
const Dir = "own-writes"

func record(home, file string) string {
	abs, err := filepath.Abs(file)
	if err != nil {
		abs = file
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return filepath.Join(home, Dir, hex.EncodeToString(sum[:16]))
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Note records that jk is about to write data to file. Without a home it records nothing.
func Note(home, file string, data []byte) error {
	if home == "" {
		return nil
	}
	return cas.WriteFileAtomic(record(home, file), []byte(digest(data)), 0o600)
}

// Mine reports whether file holds the bytes jk last noted for it: a write of jk's own. A file
// with no record, a missing file, or other bytes is not.
func Mine(home, file string) bool {
	if home == "" {
		return false
	}
	want, err := os.ReadFile(record(home, file))
	if err != nil {
		return false
	}
	data, err := os.ReadFile(file)
	return err == nil && digest(data) == string(want)
}
