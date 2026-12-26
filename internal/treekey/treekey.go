// Package treekey digests a directory tree for a test runner's results: every entry by path, type,
// mode, size and content, a symbolic link by its target and what it leads to, a directory by its
// mode, its listing being its entries. An action input of the whole tree (protocol.Input.Tree) is
// keyed by it.
//
// It checks what go test's own result cache checks of what a test read (cmd/go/internal/test,
// computeTestInputsID), with one difference: go takes a file's modification time for its content,
// which it does not read, and this reads the content. So a file rewritten with the bytes it had (a
// formatter, an editor's save, another checkout) keeps the key, and an edit that puts the old time
// back, which go misses, moves it. A test that asserts on a modification time itself is the one that
// can tell the two apart.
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
	"jumpkick.build/jk/internal/osfile"
)

// Limit bounds the entries a digest walks: a larger tree is not keyed (ErrTooLarge).
const Limit = 100_000

// ErrTooLarge is a tree of more than Limit entries.
var ErrTooLarge = errors.New("tree too large to key")

// maxEntries is Limit, lowered by tests.
var maxEntries = Limit

// Digest is "sha256:" + the SHA-256 of the sorted lines of every entry under root, itself followed
// when it is a link: a regular file by its type and mode, size and content, a symbolic link by its
// target and what it leads to (a file as a file; a directory, which is not walked, by its mode and
// modification time), a directory by its mode. .git directories below
// the root are left out (every git command writes there), and so is every path skip reports
// (a directory with all below it). Contents come from FileSum's memo: an unchanged tree is
// stat-ed, not read.
func Digest(root string, skip func(abs string) bool) (string, error) {
	var lines []string
	n := 0
	real := osfile.FollowDir(root)
	err := filepath.WalkDir(real, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(real, p)
		if real != root {
			p = filepath.Join(root, rel) // as the caller spells it, for skip and FileSum's memo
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
				switch {
				case fi.Mode().IsRegular():
					line += " " + FileSum(p)
				case fi.IsDir():
					line += fmt.Sprintf(" %d", fi.ModTime().UnixNano())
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

// statLine is a path's size and mode: what go's test cache keys of a path it checks
// (hashWriteStat), but the modification time.
func statLine(fi fs.FileInfo) string {
	return fmt.Sprintf("%d %x", fi.Size(), uint32(fi.Mode()))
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
