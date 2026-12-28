package pipeline

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gitsrc"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// TestSourceFetch: a git include is fetched at the lock's pin, at its reference's commit when
// the lock has none or update moves it, and refused offline with no pin, on a path leaving the
// repository and on a tree the lock does not name.
func TestSourceFetch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	dir, home := t.TempDir(), t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir, cmd.Env = dir, append(gitsrc.Env(nil), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	if err := os.MkdirAll(filepath.Join(dir, "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "core", "jk.toml"), []byte("name = \"core\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "one")
	one := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "two")
	two := git("rev-parse", "HEAD")
	u := fileURL(dir)
	in := protocol.Include{Name: "core", Git: u, Ref: "branch:main", Path: "core"}
	tree := git("rev-parse", one+"^{tree}")
	locked := &workspace.Lock{Sources: []workspace.SourcePin{{Name: "core", Git: u, Ref: "branch:main", Path: "core", Commit: one, Tree: tree}}}

	cases := []struct {
		name    string
		lock    *workspace.Lock
		in      protocol.Include
		update  bool
		offline bool
		commit  string
		err     string
	}{
		{"no pin: the reference's commit", nil, in, false, false, two, ""},
		{"the lock's pin", locked, in, false, false, one, ""},
		{"update moves it", locked, in, true, false, two, ""},
		{"offline keeps the pin", locked, in, true, true, one, ""},
		{"offline with no pin", nil, in, false, true, "", "the lock pins no commit for it and jk is offline: run the same command once without --offline"},
		{"path leaving the repository", nil, protocol.Include{Name: "core", Git: u, Ref: "branch:main", Path: "../x"}, false, false, "", "is not a directory inside the repository"},
		{"path ./.. (the cache's folder)", nil, protocol.Include{Name: "core", Git: u, Ref: "branch:main", Path: "./.."}, false, false, "", "is not a directory inside the repository"},
		{"path with backslashes", nil, protocol.Include{Name: "core", Git: u, Ref: "branch:main", Path: `core\..\..`}, false, false, "", "is not a directory inside the repository"},
		{"path core/../..", nil, protocol.Include{Name: "core", Git: u, Ref: "branch:main", Path: "core/../.."}, false, false, "", "is not a directory inside the repository"},
		{"path C:/x", nil, protocol.Include{Name: "core", Git: u, Ref: "branch:main", Path: "C:/x"}, false, false, "", "is not a directory inside the repository"},
		{"a URL with a password", nil, protocol.Include{Name: "core", Git: "https://user:TOKEN-SECRET@example.invalid/r.git", Ref: "branch:main"}, false, false, "", "carries a credential"},
		{"an HTTP URL with a token as its user", nil, protocol.Include{Name: "core", Git: "https://TOKEN-SECRET@example.invalid/r.git", Ref: "branch:main"}, false, false, "", "carries a credential"},
		{"bad reference", nil, protocol.Include{Name: "core", Git: u, Ref: "main"}, false, false, "", "want tag:<name>"},
		{"a tree the lock does not name", &workspace.Lock{Sources: []workspace.SourcePin{{Name: "core", Git: u, Ref: "branch:main", Path: "core", Commit: one, Tree: strings.Repeat("0", 40)}}}, in, false, false, "", "the repository is not the one locked; jk update core"},
	}
	store := &gitsrc.Store{Dir: t.TempDir()}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &sourceFetch{lock: c.lock, update: c.update, offline: c.offline, note: func(string) {}, warn: func(string) {}}
			got, err := f.fetch(context.Background(), store, []protocol.Include{c.in})
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("fetch: %v; want an error containing %q", err, c.err)
				}
				if strings.Contains(err.Error(), "TOKEN-SECRET") {
					t.Fatalf("the error repeats the credential: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(f.pinned) != 1 || f.pinned[0].Commit != c.commit {
				t.Fatalf("pinned %+v, want commit %s", f.pinned, c.commit)
			}
			if _, err := os.Stat(filepath.Join(got[0].Dir, "jk.toml")); err != nil || filepath.Base(got[0].Dir) != "core" {
				t.Fatalf("include dir %s: %v", got[0].Dir, err)
			}
		})
	}
	t.Run("a cache reached through a link", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "link")
		osfiletest.DirLink(t, t.TempDir(), link)
		f := &sourceFetch{note: func(string) {}, warn: func(string) {}}
		got, err := f.fetch(context.Background(), &gitsrc.Store{Dir: filepath.Join(link, "git")}, []protocol.Include{in})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(got[0].Dir, "jk.toml")); err != nil {
			t.Fatal(err)
		}
	})
}

// fileURL is the file:// URL of an absolute directory (file:///C:/... on Windows).
func fileURL(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// A dependency's path through a link is where the link leads: inside the checkout it is used, out of
// it it is refused as such, not as missing. On Windows the links are junctions.
func TestInsideTree(t *testing.T) {
	base := t.TempDir()
	top, out := filepath.Join(base, "top"), filepath.Join(base, "out")
	for _, d := range []string{filepath.Join(top, "real", "x"), filepath.Join(out, "x")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	osfiletest.DirLink(t, filepath.Join(top, "real"), filepath.Join(top, "stays"))
	osfiletest.DirLink(t, out, filepath.Join(top, "leaves"))
	for _, c := range []struct {
		sub            string
		exists, inside bool
	}{
		{"real", true, true},
		{"stays", true, true},
		{"stays/x", true, true},
		{"leaves", true, false},
		{"leaves/x", true, false},
		{"gone", false, false},
	} {
		dir, exists, inside := insideTree(top, c.sub)
		if want := filepath.Join(top, filepath.FromSlash(c.sub)); dir != want || exists != c.exists || inside != c.inside {
			t.Errorf("%s: %s, exists %v, inside %v; want %s, %v, %v", c.sub, dir, exists, inside, want, c.exists, c.inside)
		}
	}
}

// TestSourceFetchSubmodules: jk fetches no submodule, so a commit newly pinned whose built
// directory holds one warns with its path; with the pin held it is a note.
func TestSourceFetchSubmodules(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	dir, home := t.TempDir(), t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir, cmd.Env = dir, append(gitsrc.Env(nil), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	for _, d := range []string{"core", "docs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, d, "jk.toml"), []byte("name = \"x\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",core/vendor/proto")
	git("commit", "-q", "-m", "one")
	store := &gitsrc.Store{Dir: t.TempDir()}
	for _, c := range []struct {
		path string
		want bool
	}{{"", true}, {"core", true}, {"docs", false}} {
		in := protocol.Include{Name: "core", Git: fileURL(dir), Ref: "branch:main", Path: c.path}
		var notes, warns []string
		fetch := func(l *workspace.Lock) *sourceFetch {
			notes, warns = nil, nil
			f := &sourceFetch{lock: l, note: func(s string) { notes = append(notes, s) }, warn: func(s string) { warns = append(warns, s) }}
			if _, err := f.fetch(context.Background(), store, []protocol.Include{in}); err != nil {
				t.Fatal(err)
			}
			return f
		}
		said := func(l []string) bool { return len(l) == 1 && strings.Contains(l[0], "core/vendor/proto") }
		f := fetch(nil)
		if said(warns) != c.want || len(notes) > 0 {
			t.Errorf("path %q, newly pinned: warnings %q, notes %q; want a warning: %v", c.path, warns, notes, c.want)
		}
		fetch(&workspace.Lock{Sources: f.pinned})
		if said(notes) != c.want || len(warns) > 0 {
			t.Errorf("path %q, pin held: warnings %q, notes %q; want a note: %v", c.path, warns, notes, c.want)
		}
	}
}
