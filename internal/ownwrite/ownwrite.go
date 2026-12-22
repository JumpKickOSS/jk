// Package ownwrite records the project files jk writes by itself (the lock, the agent wiring), so
// that a watch (jk watch, jk dev) can tell jk's own write from a person's edit: a file whose bytes
// are what jk last wrote to it is jk's, and wakes nothing; any other bytes are an edit. The record
// is one small file per path under the jk home (the digest, then the path), written before the
// file itself, so a watch that sees the new file finds its record already there; the watch
// consumes it (Mine), and the cache retention prunes what no watch did (Prune). Client and daemon
// share it through the home.
package ownwrite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	abs, err := filepath.Abs(file)
	if err != nil {
		abs = file
	}
	return cas.WriteFileAtomic(record(home, file), []byte(digest(data)+"\n"+filepath.Clean(abs)+"\n"), 0o600)
}

// Drop takes back the record Note made for file: the write it announced did not land.
func Drop(home, file string) {
	if home == "" {
		return
	}
	_ = os.Remove(record(home, file))
}

// Mine reports whether file holds the bytes jk last noted for it: a write of jk's own, which
// excuses one change. The record is consumed either way: once a watch has seen the file, a later
// change is a person's, even one back to the bytes jk wrote (an edit reverted). A missing file
// drops its record.
func Mine(home, file string) bool {
	if home == "" {
		return false
	}
	held := Holds(home, file)
	_ = os.Remove(record(home, file))
	return held
}

// MaxAge is how long a record no watch consumed is kept: the home's cache retention (Prune) takes
// it after that, and at once when its file is gone.
const MaxAge = 14 * 24 * time.Hour

// Prune removes the records under home older than MaxAge at now, and those whose file is gone.
func Prune(home string, now time.Time) {
	dir := filepath.Join(home, Dir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if now.Sub(fi.ModTime()) > MaxAge {
			_ = os.Remove(p)
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		_, file, _ := strings.Cut(string(b), "\n")
		if file = strings.TrimSpace(file); file == "" {
			_ = os.Remove(p)
			continue
		}
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			_ = os.Remove(p)
		}
	}
}

// Holds reports whether file holds the bytes jk last noted for it, as Mine does, and leaves the
// record for the watch it is meant for.
func Holds(home, file string) bool {
	if home == "" {
		return false
	}
	b, err := os.ReadFile(record(home, file))
	if err != nil {
		return false
	}
	want, _, _ := strings.Cut(string(b), "\n")
	data, err := os.ReadFile(file)
	return err == nil && digest(data) == want
}
