// Package treekey digests a directory tree the way a test runner's own result cache checks what a
// test read (go test's does: cmd/go/internal/test, computeTestInputsID): every entry by path, type,
// mode, size, modification time and content, a symbolic link by its target and what it leads to, a
// directory by its mode, its listing being its entries. An action input of the whole tree
// (protocol.Input.Tree) is keyed by it, so a result replayed under the key is one such a cache
// would have answered too.
package treekey

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// Limit bounds the entries a digest walks: a larger tree is not keyed (ErrTooLarge).
const Limit = 100_000

// ErrTooLarge is a tree of more than Limit entries.
var ErrTooLarge = errors.New("tree too large to key")

// maxEntries is Limit, lowered by tests.
var maxEntries = Limit

// Digest is "sha256:" + the SHA-256 of the sorted lines of every entry under root: a regular file
// by its stat (type and mode, size, modification time) and content, a symbolic link by its target
// and the stat and content of what it leads to, a directory by its mode. .git directories below
// the root are left out (every git command writes there), and so is every path skip reports
// (a directory with all below it). Contents come from FileSum's memo: an unchanged tree is
// stat-ed, not read.
func Digest(root string, skip func(abs string) bool) (string, error) {
	var lines []string
	n := 0
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxEntries {
			return ErrTooLarge
		}
		if p != root && (de.IsDir() && de.Name() == ".git" || skip != nil && skip(p)) {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		info, err := de.Info()
		if err != nil {
			return err
		}
		switch {
		case de.IsDir():
			// By its mode: its listing is its entries' lines. Not its modification time, which
			// moves when a file is made and removed again (what a test that lists it sees is the
			// same).
			lines = append(lines, rel+fmt.Sprintf("\x00dir %x\n", uint32(info.Mode())))
		case de.Type()&fs.ModeSymlink != 0:
			t, _ := os.Readlink(p)
			line := rel + "\x00link:" + t + " " + statLine(info)
			if fi, err := os.Stat(p); err != nil {
				line += " -> err"
			} else {
				line += " -> " + statLine(fi)
				if fi.Mode().IsRegular() {
					line += " " + FileSum(p)
				}
			}
			lines = append(lines, line+"\n")
		case de.Type().IsRegular():
			lines = append(lines, rel+"\x00"+statLine(info)+" "+FileSum(p)+"\n")
		default:
			lines = append(lines, rel+"\x00other "+statLine(info)+"\n")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// statLine is what go's test cache keys of a path it checks (hashWriteStat): size, mode, and
// modification time to the nanosecond.
func statLine(fi fs.FileInfo) string {
	return fmt.Sprintf("%d %x %d", fi.Size(), uint32(fi.Mode()), fi.ModTime().UnixNano())
}

// sums remembers file digests while their stamps hold, so a digest re-reads only what moved.
// Bounded at twice Limit (about 200 bytes an entry), past which it starts again.
var sums struct {
	sync.Mutex
	m map[string]stampedSum
}

type stampedSum struct {
	stamp fstamp.Stamp
	sum   string
}

// FileSum is the SHA-256 (hex) of a file's content, "unreadable" when it cannot be read; it is
// remembered while the file's stamp holds.
func FileSum(f string) string {
	st, _, err := fstamp.Stat(f)
	if err != nil {
		return "unreadable"
	}
	sums.Lock()
	e, ok := sums.m[f]
	sums.Unlock()
	if ok && e.stamp == st {
		return e.sum
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "unreadable"
	}
	h := sha256.Sum256(b)
	sum := hex.EncodeToString(h[:])
	if !st.RacyNow(time.Now()) {
		sums.Lock()
		if sums.m == nil || len(sums.m) > 2*Limit {
			sums.m = map[string]stampedSum{}
		}
		sums.m[f] = stampedSum{stamp: st, sum: sum}
		sums.Unlock()
	}
	return sum
}
