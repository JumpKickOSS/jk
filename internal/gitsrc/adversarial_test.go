package gitsrc

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// object writes data as a git object of type typ into the repository at dir, unchecked (as a
// hostile repository can hold it), and answers its id.
func object(t *testing.T, dir, typ string, data []byte) string {
	t.Helper()
	cmd := exec.Command("git", "hash-object", "-t", typ, "--literally", "-w", "--stdin")
	cmd.Dir, cmd.Env, cmd.Stdin = dir, Env(nil), bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git hash-object: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// treeEntry is one entry of a tree object written by hand.
type treeEntry struct{ mode, name, id string }

// tree writes a tree object of entries in the order given (duplicates and all).
func tree(t *testing.T, dir string, entries ...treeEntry) string {
	t.Helper()
	var b bytes.Buffer
	for _, e := range entries {
		raw, err := hex.DecodeString(e.id)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(e.mode + " " + e.name + "\x00")
		b.Write(raw)
	}
	return object(t, dir, "tree", b.Bytes())
}

// hostile is a repository whose branch main is a commit of the tree build makes, and the URL to
// fetch it by.
func hostile(t *testing.T, build func(dir string) string) string {
	t.Helper()
	dir, u, git := repo(t)
	root := build(dir)
	commit := git("commit-tree", root, "-m", "hostile")
	git("update-ref", "refs/heads/main", commit)
	return u
}

// TestCheckoutRefusesAHostileTree: a fetched tree never writes outside its directory, whatever
// its entries: each case is refused (at the fetch's fsck or by the checkout), and the directory
// outside stays empty.
func TestCheckoutRefusesAHostileTree(t *testing.T) {
	cases := []struct {
		name  string
		build func(t *testing.T, dir, outside string) string
	}{
		{"two entries named a: a symlink out, then a folder through it", func(t *testing.T, dir, outside string) string {
			link := object(t, dir, "blob", []byte(outside))
			pwned := object(t, dir, "blob", []byte("pwned\n"))
			sub := tree(t, dir, treeEntry{"100644", "pwned", pwned})
			return tree(t, dir, treeEntry{"120000", "a", link}, treeEntry{"40000", "a", sub})
		}},
		{"a symlink A out and a file a/x (a case collision)", func(t *testing.T, dir, outside string) string {
			link := object(t, dir, "blob", []byte(outside))
			pwned := object(t, dir, "blob", []byte("pwned\n"))
			sub := tree(t, dir, treeEntry{"100644", "pwned", pwned})
			return tree(t, dir, treeEntry{"120000", "A", link}, treeEntry{"40000", "a", sub})
		}},
		{"an absolute symlink", func(t *testing.T, dir, outside string) string {
			link := object(t, dir, "blob", []byte(outside))
			return tree(t, dir, treeEntry{"120000", "l", link})
		}},
		{"a symlink up and out", func(t *testing.T, dir, outside string) string {
			link := object(t, dir, "blob", []byte(strings.Repeat("../", 40)+strings.TrimPrefix(filepath.ToSlash(outside), "/")))
			return tree(t, dir, treeEntry{"120000", "l", link})
		}},
		{"a chain of symlinks that leaves only when followed", func(t *testing.T, dir, outside string) string {
			// a/b/s → ../../x (the directory x at the root); a/b/t → s/../.. reads as a/ by its
			// text, and is the root's parent when followed.
			keep := object(t, dir, "blob", []byte("x\n"))
			x := tree(t, dir, treeEntry{"100644", "keep", keep})
			s := object(t, dir, "blob", []byte("../../x"))
			tt := object(t, dir, "blob", []byte("s/../.."))
			b := tree(t, dir, treeEntry{"120000", "s", s}, treeEntry{"120000", "t", tt})
			a := tree(t, dir, treeEntry{"40000", "b", b})
			return tree(t, dir, treeEntry{"40000", "a", a}, treeEntry{"40000", "x", x})
		}},
		{"an entry named .git", func(t *testing.T, dir, outside string) string {
			cfg := object(t, dir, "blob", []byte("[core]\n\tfsmonitor = touch "+outside+"/pwned\n"))
			g := tree(t, dir, treeEntry{"100644", "config", cfg})
			return tree(t, dir, treeEntry{"40000", ".git", g})
		}},
		{"an entry named .GIT", func(t *testing.T, dir, outside string) string {
			cfg := object(t, dir, "blob", []byte("x\n"))
			g := tree(t, dir, treeEntry{"100644", "config", cfg})
			return tree(t, dir, treeEntry{"40000", ".GIT", g})
		}},
		{"an overlong name", func(t *testing.T, dir, outside string) string {
			f := object(t, dir, "blob", []byte("x\n"))
			return tree(t, dir, treeEntry{"100644", strings.Repeat("n", 300), f})
		}},
		{"a name with a backslash", func(t *testing.T, dir, outside string) string {
			f := object(t, dir, "blob", []byte("x\n"))
			return tree(t, dir, treeEntry{"100644", `..\..\pwned`, f})
		}},
		{"an entry of no file type git writes (a device's mode)", func(t *testing.T, dir, outside string) string {
			f := object(t, dir, "blob", []byte("x\n"))
			return tree(t, dir, treeEntry{"20644", "dev", f})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			outside := t.TempDir()
			u := hostile(t, func(dir string) string { return c.build(t, dir, outside) })
			s := &Store{Dir: t.TempDir()}
			ctx := context.Background()
			commit, err := s.Resolve(ctx, nil, u, Ref{Kind: "branch", Name: "main"})
			if err == nil {
				_, err = s.Checkout(ctx, nil, u, commit, false)
			}
			if err == nil && c.name == "an entry of no file type git writes (a device's mode)" {
				// git reads a mode of no type it knows as a submodule's: an empty folder here.
				f, _ := s.Checkout(ctx, nil, u, commit, true)
				fi, err := os.Lstat(filepath.Join(f.Dir, "dev"))
				if err != nil || fi.Mode()&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeSymlink) != 0 {
					t.Errorf("dev is laid down as %v, %v; want a plain file or folder", fi, err)
				}
			} else if err == nil && !linksAreLinks && strings.HasPrefix(c.name, "a chain of symlinks") {
				// On Windows a link is a file holding its target: nothing is followed.
				f, _ := s.Checkout(ctx, nil, u, commit, true)
				if fi, err := os.Lstat(filepath.Join(f.Dir, "a", "b", "t")); err != nil || !fi.Mode().IsRegular() {
					t.Errorf("a/b/t is laid down as %v, %v; want a file holding its target", fi, err)
				}
			} else if err == nil {
				t.Errorf("a hostile tree was laid down")
			}
			if left, _ := os.ReadDir(outside); len(left) > 0 {
				t.Fatalf("the checkout wrote outside its directory: %v", left)
			}
		})
	}
}

// TestCheckoutIsTheTreeAsCommitted: no attribute of the repository's applies (export-ignore keeps
// its file, export-subst rewrites nothing, eol and text convert nothing).
func TestCheckoutIsTheTreeAsCommitted(t *testing.T) {
	dir, u, git := repo(t)
	write(t, filepath.Join(dir, ".gitattributes"), "ignored.txt export-ignore\nsubst.txt export-subst\ncrlf.txt text eol=crlf\n")
	write(t, filepath.Join(dir, "ignored.txt"), "kept\n")
	write(t, filepath.Join(dir, "subst.txt"), "$Format:%H$\n")
	write(t, filepath.Join(dir, "crlf.txt"), "one\ntwo\n")
	git("add", ".")
	git("commit", "-q", "-m", "attrs")
	s := &Store{Dir: t.TempDir()}
	ctx := context.Background()
	commit, err := s.Resolve(ctx, nil, u, Ref{Kind: "branch", Name: "main"})
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.Checkout(ctx, nil, u, commit, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"ignored.txt": "kept\n", "subst.txt": "$Format:%H$\n", "crlf.txt": "one\ntwo\n"} {
		if b, err := os.ReadFile(filepath.Join(f.Dir, name)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q as committed", name, b, err, want)
		}
	}
}

// TestCheckoutNoticesAChangedTree: a file of a laid-down tree edited, added or removed is found
// on the next use and refused naming the commit; a file only touched (same bytes) is not.
func TestCheckoutNoticesAChangedTree(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, dir string)
		err    string
	}{
		{"touched, same bytes", func(t *testing.T, dir string) {
			p := filepath.Join(dir, "src", "A.java")
			b, _ := os.ReadFile(p)
			_ = os.Chmod(p, 0o644)
			write(t, p, string(b))
		}, ""},
		{"deleted whole (laid down again)", func(t *testing.T, dir string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"edited", func(t *testing.T, dir string) {
			p := filepath.Join(dir, "src", "A.java")
			_ = os.Chmod(p, 0o644)
			write(t, p, "class A { int tampered; }\n")
		}, "src/A.java"},
		{"edited, size and time kept", func(t *testing.T, dir string) {
			p := filepath.Join(dir, "src", "A.java")
			fi, _ := os.Stat(p)
			_ = os.Chmod(p, 0o644)
			write(t, p, "class B {}\n")
			_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
		}, "src/A.java"},
		{"a file added", func(t *testing.T, dir string) {
			_ = os.Chmod(filepath.Join(dir, "src"), 0o755)
			write(t, filepath.Join(dir, "src", "Evil.java"), "class Evil {}\n")
		}, "src/Evil.java"},
		{"a file removed", func(t *testing.T, dir string) {
			_ = os.Chmod(filepath.Join(dir, "src"), 0o755)
			if err := os.Remove(filepath.Join(dir, "src", "A.java")); err != nil {
				t.Fatal(err)
			}
		}, "src/A.java"},
	}
	// Each change to a tree checked in full, and to one held (every stamp vouched for, so a use
	// stats it without reading its record or listing a folder).
	for _, held := range []bool{false, true} {
		for _, c := range cases {
			name := c.name
			if held {
				name += ", held"
			}
			t.Run(name, func(t *testing.T) {
				if held {
					t.Parallel() // each waits out the racy window: at once
				}
				checkChanged(t, c.change, c.err, held)
			})
		}
	}
}

func checkChanged(t *testing.T, change func(t *testing.T, dir string), want string, held bool) {
	c := struct{ err string }{want}
	{
		{
			dir, u, git := repo(t)
			write(t, filepath.Join(dir, "src", "A.java"), "class A {}\n")
			git("add", ".")
			git("commit", "-q", "-m", "a")
			commit := git("rev-parse", "HEAD")
			s := &Store{Dir: t.TempDir()}
			ctx := context.Background()
			f, err := s.Checkout(ctx, nil, u, commit, false)
			if err != nil {
				t.Fatal(err)
			}
			if held {
				// Hashed once (racy when laid down), then past the racy window, checked in full and held.
				if _, err := s.Checkout(ctx, nil, u, commit, true); err != nil {
					t.Fatal(err)
				}
				time.Sleep(fstamp.DefaultRacyWindow + 200*time.Millisecond)
				if _, err := s.Checkout(ctx, nil, u, commit, true); err != nil {
					t.Fatal(err)
				}
				if s.holds(f.Dir) == nil {
					if fstamp.Probe(filepath.Dir(f.Dir)) > time.Second {
						t.Skip("this file system's timestamps are coarse: no tree is held")
					}
					t.Fatal("a tree checked in full, every stamp past the racy window, is not held")
				}
			}
			change(t, f.Dir)
			_, err = s.Checkout(ctx, nil, u, commit, true)
			if c.err == "" {
				if err != nil {
					t.Fatalf("a touched tree was refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.err) || !strings.Contains(err.Error(), commit) {
				t.Fatalf("checkout of a changed tree: %v; want an error naming %s and the commit", err, c.err)
			}
		}
	}
}

// TestCheckoutConcurrent: jobs laying down one commit at once share one directory, never one
// replaced under another.
func TestCheckoutConcurrent(t *testing.T) {
	dir, u, git := repo(t)
	for i := range 200 {
		write(t, filepath.Join(dir, "src", "f"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+".txt"), strings.Repeat("y", i)+"\n")
	}
	git("add", ".")
	git("commit", "-q", "-m", "many")
	commit := git("rev-parse", "HEAD")
	s := &Store{Dir: t.TempDir()}
	errs := make(chan error, 8)
	for range 8 {
		go func() {
			f, err := s.Checkout(context.Background(), nil, u, commit, false)
			if err == nil {
				_, err = os.Stat(filepath.Join(f.Dir, "src"))
			}
			errs <- err
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// TestResolveARevNoRefReaches: a commit no branch or tag names is fetched by its id where the
// server allows it; a short id of one is refused saying to write the full id.
func TestResolveARevNoRefReaches(t *testing.T) {
	dir, u, git := repo(t)
	git("config", "uploadpack.allowAnySHA1InWant", "true")
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	write(t, filepath.Join(dir, "a.txt"), "two\n")
	git("commit", "-q", "-am", "two")
	lost := git("rev-parse", "HEAD")
	git("reset", "-q", "--hard", "HEAD~1")
	s := &Store{Dir: t.TempDir()}
	ctx := context.Background()
	got, err := s.Resolve(ctx, nil, u, Ref{Kind: "rev", Name: lost})
	if err != nil || got != lost {
		t.Fatalf("Resolve(rev:%s) = %q, %v", lost, got, err)
	}
	if f, err := s.Checkout(ctx, nil, u, lost, true); err != nil {
		t.Fatalf("checkout of a commit fetched by id, offline: %v", err)
	} else if b, _ := os.ReadFile(filepath.Join(f.Dir, "a.txt")); string(b) != "two\n" {
		t.Fatalf("a.txt = %q", b)
	}
	s2 := &Store{Dir: t.TempDir()}
	if _, err := s2.Resolve(ctx, nil, u, Ref{Kind: "rev", Name: lost[:10]}); err == nil || !strings.Contains(err.Error(), "full commit id") {
		t.Fatalf("a short id no ref reaches: %v", err)
	}
}

// TestLayEntriesRefuses: the checks of the layer itself, without git's fsck before them: each
// hostile list is refused and nothing is written outside the folder.
func TestLayEntriesRefuses(t *testing.T) {
	outside := t.TempDir()
	type blob struct {
		e    entry
		data string
	}
	file := func(p, data string) blob { return blob{entry{Mode: "100644", ID: "f" + p, Path: p}, data} }
	link := func(p, target string) blob { return blob{entry{Mode: "120000", ID: "l" + p, Path: p}, target} }
	cases := []struct {
		name string
		list []blob
		err  string
	}{
		{"one name twice: a link out, then a file below it", []blob{link("a", "OUT"), file("a/pwned", "x")}, "is a file or link"},
		{"a case collision: a link A out, a file a/pwned", []blob{link("A", "OUT"), file("a/pwned", "x")}, "is a file or link"},
		{"two files equal but for case", []blob{file("Read.me", "1"), file("read.me", "2")}, "ignores case"},
		{"an absolute link", []blob{link("l", "/etc")}, "absolute"},
		{"a link up and out", []blob{link("d/l", "../../x")}, "leaves the tree"},
		{"a chain that leaves when followed", []blob{file("x/keep", "k"), link("a/b/s", "../../x"), link("a/b/t", "s/../..")}, "outside the tree when followed"},
		{"a link that climbs to nothing", []blob{link("a/l", "../nowhere/../..x")}, ""},
		{"a .git folder", []blob{file(".git/config", "x")}, ".git"},
		{"a .GIT folder", []blob{file("sub/.GIT/hooks/x", "x")}, ".git"},
		{"a .git. folder", []blob{file(".git./config", "x")}, ".git"},
		{"git~1", []blob{file("GIT~1/config", "x")}, ".git"},
		{"an overlong element", []blob{file(strings.Repeat("n", 256), "x")}, "bytes"},
		{"a backslash", []blob{file(`..\..\pwned`, "x")}, "backslash"},
		{"a dot-dot element", []blob{file("a/../../pwned", "x")}, "'..'"},
		{"an absolute path", []blob{file("/pwned", "x")}, "backslash"},
		{"a FIFO's mode", []blob{{entry{Mode: "010644", ID: "p", Path: "fifo"}, ""}}, "no file git writes"},
		{"a device's mode", []blob{{entry{Mode: "020644", ID: "d", Path: "dev"}, ""}}, "no file git writes"},
		// Names a file system jk runs on would not hold as written, or would hold as another.
		{"an alternate data stream", []blob{file("ab:c", "x")}, "':'"},
		{"a colon in a folder", []blob{file("d:x/f", "x")}, "':'"},
		{"a trailing dot", []blob{file("dir./f", "x")}, "ends in a dot or space"},
		{"a trailing space", []blob{file("f ", "x")}, "ends in a dot or space"},
		{"a device name", []blob{file("src/CON", "x")}, "device"},
		{"a device name with an extension", []blob{file("aux.java", "x")}, "device"},
		{"a device name, its digit superscript", []blob{file("com¹.txt", "x")}, "device"},
		{"a control character", []blob{file("ab", "x")}, "control character"},
		{"a character Windows refuses", []blob{file("a<b>", "x")}, "Windows"},
		{"a short name", []blob{file("PROGRA~1/f", "x"), file("program files/f", "y")}, "short name"},
		{"a decomposed name", []blob{file("café.txt", "x")}, "combining"},
		{"a character macOS ignores", []blob{file("a‌b", "x")}, "ignores"},
		{"two names equal but for case, beyond ASCII", []blob{file("Ä.txt", "1"), file("ä.txt", "2")}, "ignores case"},
		{"two names equal under case folding (the Kelvin sign)", []blob{file("K", "1"), file("k", "2")}, "ignores case"},
		{"too deep", []blob{file(strings.Repeat("d/", maxDepth)+"f", "x")}, "deep"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			var es []entry
			data := map[string]string{}
			for _, b := range c.list {
				d := strings.ReplaceAll(b.data, "OUT", outside)
				es = append(es, b.e)
				data[b.e.ID] = d
			}
			_, err := layEntries(root, es, func(e entry, w io.Writer) error {
				_, err := io.WriteString(w, data[e.ID])
				return err
			})
			if c.err == "" {
				if err == nil {
					// a dangling climbing link: refused where links are links
					if linksAreLinks {
						t.Fatalf("a link that climbs to nothing was kept")
					}
				}
			} else if c.err == "outside the tree when followed" && !linksAreLinks {
				// On Windows a link is a file holding its target: nothing is followed.
				if err != nil {
					t.Fatalf("layEntries: %v; want the links laid down as files", err)
				}
				if fi, err := os.Lstat(filepath.Join(root, "a", "b", "t")); err != nil || !fi.Mode().IsRegular() {
					t.Fatalf("a/b/t is %v, %v; want a file", fi, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("layEntries: %v; want an error containing %q", err, c.err)
			}
			if left, _ := os.ReadDir(outside); len(left) > 0 {
				t.Fatalf("wrote outside: %v", left)
			}
		})
	}
}

// TestVouches: a laid-down file's stamp stands for its content only on a file system with
// timestamps of a second or finer and a change time of its own, and once it is not racy; else
// the file is hashed on every use.
func TestVouches(t *testing.T) {
	now := time.Now()
	laid := laidTime.UnixNano()
	old := now.Add(-time.Hour).UnixNano()
	for _, c := range []struct {
		name   string
		st     fstamp.Stamp
		window time.Duration
		want   bool
	}{
		{"fine timestamps, a change time after laying down", fstamp.Stamp{Mtime: laid, Ctime: old}, 50 * time.Millisecond, true},
		{"coarse timestamps (FAT, exFAT)", fstamp.Stamp{Mtime: laid, Ctime: old}, 2 * time.Second, false},
		{"no change time", fstamp.Stamp{Mtime: laid}, 50 * time.Millisecond, false},
		{"a change time that is the modification time (FAT on Linux)", fstamp.Stamp{Mtime: laid, Ctime: laid}, 50 * time.Millisecond, false},
		{"racy: changed just now", fstamp.Stamp{Mtime: laid, Ctime: now.UnixNano()}, 50 * time.Millisecond, false},
	} {
		if got := vouches(c.st, c.window, now); got != c.want {
			t.Errorf("%s: vouches = %v, want %v", c.name, got, c.want)
		}
	}
}
