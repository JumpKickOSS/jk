package treekey

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// TestNames: the names digest moves when an entry is made, removed, renamed or changes kind, at
// any depth, and with a link's target; never with a file's content, time or mode, nor with .git or
// what skip leaves out. A root that is not there digests as absent; a tree past the limit is not
// keyed.
func TestNames(t *testing.T) {
	root := t.TempDir()
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	put := func(rel, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rm := func(rel string) {
		t.Helper()
		if err := os.RemoveAll(at(rel)); err != nil {
			t.Fatal(err)
		}
	}
	skip := func(abs, rel string, dir bool) bool {
		return rel == "target" || dir && strings.HasSuffix(rel, "node_modules")
	}
	key := func() string {
		t.Helper()
		d, err := Names(root, "test", skip)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	put("jk.toml", "name = \"a\"\n")
	put("src/test/data/keep.txt", "k")
	put("web/index.html", "w")
	steps := []struct {
		name  string
		edit  func()
		moves bool
	}{
		{"nothing", func() {}, false},
		{"content", func() { put("src/test/data/keep.txt", "changed") }, false},
		{"time", func() {
			if err := os.Chtimes(at("jk.toml"), time.Now(), time.Now().Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"mode", func() {
			if err := os.Chmod(at("jk.toml"), 0o444); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a skipped output", func() { put("target/classes/A.class", "x") }, false},
		{".git", func() { put(".git/HEAD", "ref") }, false},
		{"a nested skipped directory", func() { put("web/node_modules/x/index.js", "x") }, false},
		{"a file made at the root", func() { put("opt.conf", "x") }, true},
		{"a file made deep", func() { put("src/test/data/sub/opt.conf", "x") }, true},
		{"a rename", func() {
			if err := os.Rename(at("src/test/data/keep.txt"), at("src/test/data/kept.txt")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a removal", func() { rm("opt.conf") }, true},
		{"an empty directory", func() {
			if err := os.Mkdir(at("empty"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a kind change", func() { rm("empty"); put("empty", "") }, true},
	}
	if runtime.GOOS != "windows" {
		steps = append(steps,
			struct {
				name  string
				edit  func()
				moves bool
			}{"a link", func() {
				if err := os.Symlink("jk.toml", at("ln")); err != nil {
					t.Fatal(err)
				}
			}, true},
			struct {
				name  string
				edit  func()
				moves bool
			}{"a link's target", func() {
				rm("ln")
				if err := os.Symlink("src", at("ln")); err != nil {
					t.Fatal(err)
				}
			}, true})
	}
	prev := key()
	for _, s := range steps {
		s.edit()
		got := key()
		if (got != prev) != s.moves {
			t.Errorf("%s: moved %v, want %v", s.name, got != prev, s.moves)
		}
		// Asked again with nothing changed: the same digest, memo or not.
		if again := key(); again != got {
			t.Errorf("%s: asked again, the digest moved", s.name)
		}
		prev = got
	}

	if d, err := Names(filepath.Join(root, "missing"), "", nil); err != nil || d != "names:absent" {
		t.Errorf("a missing root: %q %v", d, err)
	}
	namesMax = 3
	defer func() { namesMax = NamesLimit }()
	if _, err := Names(root, "none", nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("past the limit: %v, want ErrTooLarge", err)
	}
}

// A listing slow enough to carry a directory out of its racy window is not remembered: an entry
// made in the same tick while it was read moves no stamp.
func TestSlowListingIsNotRemembered(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Changed a moment from now, so the test's own pace does not take it out of its window first.
	at := time.Now().Add(200 * time.Millisecond)
	if err := os.Chtimes(root, at, at); err != nil {
		t.Fatal(err)
	}
	st, _, err := fstamp.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	slow := func(string, string, bool) bool {
		time.Sleep(time.Until(at) + fstamp.WindowFor(st) + 50*time.Millisecond)
		return false
	}
	if _, err := Names(root, "slow", slow); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadNames(root + "\x00slow"); ok {
		t.Error("a listing made while the directory could still change unseen was remembered")
	}
}
