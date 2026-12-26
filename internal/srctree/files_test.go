package srctree

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile/osfiletest"
)

// tree lays files out in a new project directory beside an "outside" one, and opens it.
func tree(t *testing.T, files map[string]string) (*Tree, string) {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	write(t, filepath.Join(base, "outside", "secret.txt"), "outside\n")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, body := range files {
		write(t, filepath.Join(dir, filepath.FromSlash(rel)), body)
	}
	tr, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr, dir
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(filepath.FromSlash(target), link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("this account makes no symbolic link: %v", err)
		}
		t.Fatal(err)
	}
}

func reason(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return Reason(fmt.Sprint(err))
}

// refused checks that rel is refused for want by every way to read a file, and is in no listing.
func refused(t *testing.T, tr *Tree, rel string, want Reason) {
	t.Helper()
	if _, err := tr.Text(rel); reason(err) != want {
		t.Errorf("Text(%q): %v, want %s", rel, err, want)
	}
	f, err := tr.Raw(rel)
	if reason(err) != want {
		t.Errorf("Raw(%q): %v, want %s", rel, err, want)
	}
	if err == nil {
		f.Close()
	}
}

func names(l Listing) []string {
	var out []string
	for _, e := range l.Entries {
		n := e.Name
		if e.Dir {
			n += "/"
		}
		out = append(out, n)
	}
	return out
}

func TestTextAndList(t *testing.T) {
	tr, _ := tree(t, map[string]string{
		"main.go": "package main\n", "web/src/app.ts": "let x\n", "web/a b#ü.txt": "é\n",
		".github/workflows/ci.yml": "on: push\n", "latin.txt": "caf\xe9\n", "empty": "",
		"sub/target/x.txt": "a source directory of that name\n", "target/out.txt": "built\n",
	})
	for rel, want := range map[string]Text{
		"main.go":                  {Encoding: "utf-8", Content: "package main\n"},
		"web/a b#ü.txt":            {Encoding: "utf-8", Content: "é\n"},
		".github/workflows/ci.yml": {Encoding: "utf-8", Content: "on: push\n"},
		"latin.txt":                {Encoding: "iso-8859-1", Content: "café\n"},
		"empty":                    {Encoding: "utf-8"},
		"sub/target/x.txt":         {Encoding: "utf-8", Content: "a source directory of that name\n"},
	} {
		got, err := tr.Text(rel)
		if err != nil || got.Path != rel || got.Content != want.Content || got.Encoding != want.Encoding || got.ModifiedAt == 0 {
			t.Errorf("Text(%q) = %+v, %v", rel, got, err)
		}
	}
	for rel, want := range map[string][]string{
		"":    {".github/", "empty", "latin.txt", "main.go", "sub/", "web/"},
		".":   {".github/", "empty", "latin.txt", "main.go", "sub/", "web/"},
		"web": {"a b#ü.txt", "src/"},
	} {
		l, err := tr.List(rel)
		if err != nil || !slices.Equal(names(l), want) {
			t.Errorf("List(%q) = %v, %v; want %v", rel, names(l), err, want)
		}
	}
	if _, err := tr.List("main.go"); reason(err) != ReasonNotDirectory {
		t.Errorf("a listing of a file: %v", err)
	}
	if _, err := tr.List("target"); reason(err) != ReasonNotFound {
		t.Errorf("a listing of the output directory: %v", err)
	}
	refused(t, tr, "web", ReasonNotFile)
	refused(t, tr, "", ReasonNotFile)
	refused(t, tr, "target/out.txt", ReasonNotFound)
}

func TestRefusedPaths(t *testing.T) {
	tr, dir := tree(t, map[string]string{"a.txt": "a\n", "d/b.txt": "b\n"})
	outside := filepath.Join(filepath.Dir(dir), "outside", "secret.txt")
	for _, rel := range []string{"..", "../outside/secret.txt", "d/../../outside/secret.txt", "d/../a.txt", "./a.txt", "d//b.txt",
		"d/", "/etc/passwd", "/a.txt", filepath.ToSlash(outside), "a.txt\x00.png", "a\n.txt", strings.Repeat("x/", 3000) + "x"} {
		refused(t, tr, rel, ReasonPath)
		if _, err := tr.List(rel); reason(err) != ReasonPath {
			t.Errorf("List(%q): %v", rel, err)
		}
	}
	for _, rel := range []string{"nope", "d/nope", "a.txt/x", "D/b.txt", "A.TXT", "a.txt ", "%2e%2e/outside/secret.txt", `d\nope`} {
		refused(t, tr, rel, ReasonNotFound)
	}
	if runtime.GOOS == "windows" {
		// Names Windows opens as another: each is a.txt, d/b.txt or a device to a plain open.
		for _, rel := range []string{"a.txt.", "a.txt::$DATA", `d\b.txt`, `..\outside\secret.txt`, `C:\Windows\win.ini`, "C:a.txt", "NUL", "d/CON", "COM1"} {
			if _, err := tr.Text(rel); err == nil {
				t.Errorf("Text(%q) was served", rel)
			}
		}
	}
}

func TestLeftOut(t *testing.T) {
	tr, _ := tree(t, map[string]string{
		".gitignore": "dist/\n*.log\n/local.txt\n", ".git/config": "[remote]\n", ".git/info/exclude": "mine.txt\n",
		".env": "K=v\n", ".npmrc": "token\n", "conf/.env.local": "K=v\n", "prod.env": "K=v\n", "PROD.ENV.txt": "fine\n",
		"dist/app.js": "x\n", "web/dist/app.js": "x\n", "a.log": "x\n", "local.txt": "x\n", "mine.txt": "x\n",
		"web/.gitignore": "gen\n!keep.log\n", "web/gen/x.ts": "x\n", "web/keep.log": "x\n",
		"tls/server.pem": "k\n", "tls/Server.KEY": "k\n", "tls/app.p12": "k\n", "ssh/id_rsa": "k\n", "ssh/id_ed25519.bak": "k\n",
		"ssh/id_rsa.pub": "public\n", "ssh/id_rsa_test.go": "package ssh\n", "key/key.go": "package key\n",
	})
	for _, rel := range []string{".gitignore", ".git/config", ".env", ".npmrc", "conf/.env.local", "prod.env", "dist/app.js", "web/dist/app.js",
		"a.log", "local.txt", "mine.txt", "web/gen/x.ts", "tls/server.pem", "tls/Server.KEY", "tls/app.p12", "ssh/id_rsa", "ssh/id_ed25519.bak"} {
		refused(t, tr, rel, ReasonNotFound)
	}
	for dir, want := range map[string][]string{
		"": {"PROD.ENV.txt", "conf/", "key/", "ssh/", "tls/", "web/"}, "web": {"keep.log"}, "tls": nil, "conf": nil,
		"ssh": {"id_rsa.pub", "id_rsa_test.go"},
	} {
		if l, err := tr.List(dir); err != nil || !slices.Equal(names(l), want) {
			t.Errorf("List(%q) = %v, %v; want %v", dir, names(l), err, want)
		}
		for _, n := range want {
			if p := strings.TrimPrefix(dir+"/"+n, "/"); !strings.HasSuffix(p, "/") {
				if _, err := tr.Text(p); err != nil {
					t.Errorf("listed, and not served: %v", err)
				}
			}
		}
	}
	for _, dir := range []string{".git", "dist", "web/gen"} {
		if _, err := tr.List(dir); reason(err) != ReasonNotFound {
			t.Errorf("List(%q): %v", dir, err)
		}
	}
}

// A link is judged by what it is called and by what it leads to, through every link on the way.
func TestLinks(t *testing.T) {
	tr, dir := tree(t, map[string]string{
		".gitignore": "ignored.txt\n", ".env": "K=v\n", ".git/config": "x\n", "ignored.txt": "x\n", "tls/server.pem": "k\n",
		"src/main.go": "package main\n", "docs/a.md": "# a\n",
	})
	at := func(p string) string { return filepath.Join(dir, filepath.FromSlash(p)) }
	for link, target := range map[string]string{
		"main.go": "src/main.go", "docs/up.go": "../src/main.go", "s": "src", "two.go": "s/main.go",
		"out.txt": "../outside/secret.txt", "outdir": "../outside", "docs/far.txt": "../../outside/secret.txt",
		"via.txt": "s/../../outside/secret.txt", "env.txt": ".env", "env2.txt": "env.txt", "cfg": ".git", "cert.txt": "tls/server.pem",
		"ign.txt": "ignored.txt", "gone.txt": "nope", "loop": "loop", "self": ".", "notes.key": "docs/a.md",
	} {
		symlink(t, target, at(link))
	}
	symlink(t, filepath.Join(dir, "src", "main.go"), at("abs.go"))
	symlink(t, filepath.Join(filepath.Dir(dir), "outside", "secret.txt"), at("absout.txt"))
	for rel, real := range map[string]string{"main.go": "src/main.go", "docs/up.go": "src/main.go", "s/main.go": "src/main.go",
		"two.go": "src/main.go", "self/self/docs/a.md": "docs/a.md"} {
		if got, err := tr.Text(rel); err != nil || got.Path != real {
			t.Errorf("Text(%q) = %+v, %v; want the file %s", rel, got, err, real)
		}
	}
	for _, rel := range []string{"out.txt", "outdir/secret.txt", "docs/far.txt", "via.txt", "env.txt", "env2.txt", "cfg/config", "cert.txt", "ign.txt",
		"gone.txt", "loop", "notes.key", "abs.go", "absout.txt"} {
		refused(t, tr, rel, ReasonNotFound)
	}
	l, err := tr.List("")
	if want := []string{"docs/", "main.go", "s/", "self/", "src/", "tls/", "two.go"}; err != nil || !slices.Equal(names(l), want) {
		t.Errorf("List = %v, %v; want %v", names(l), err, want)
	}
	if l, err := tr.List("s"); err != nil || l.Path != "src" {
		t.Errorf("a linked directory: %+v, %v", l, err)
	}
}

// A directory junction (Windows' link that needs no privilege; a symbolic link elsewhere) out of
// the project leads nowhere.
func TestDirLinkOutside(t *testing.T) {
	tr, dir := tree(t, map[string]string{"a.txt": "a\n"})
	osfiletest.DirLink(t, filepath.Join(filepath.Dir(dir), "outside"), filepath.Join(dir, "j"))
	refused(t, tr, "j/secret.txt", ReasonNotFound)
	if l, err := tr.List(""); err != nil || !slices.Equal(names(l), []string{"a.txt"}) {
		t.Errorf("List = %v, %v", names(l), err)
	}
}

func TestLargeAndBinary(t *testing.T) {
	tr, dir := tree(t, map[string]string{
		"fits.txt": strings.Repeat("a", MaxTextBytes), "over.txt": strings.Repeat("a", MaxTextBytes+1),
		"late.bin": strings.Repeat("a", 100_000) + "\x00",
	})
	if got, err := tr.Text("fits.txt"); err != nil || got.Size != MaxTextBytes {
		t.Errorf("a file of the bound: %d, %v", got.Size, err)
	}
	_, err := tr.Text("over.txt")
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonTooLarge || e.Size != MaxTextBytes+1 || e.Max != MaxTextBytes {
		t.Errorf("a file over the bound: %+v", err)
	}
	if _, err := tr.Text("late.bin"); reason(err) != ReasonBinary {
		t.Errorf("a NUL late in a file: %v", err)
	}
	f, err := tr.Raw("late.bin")
	if err != nil || f.Size != 100_001 {
		t.Fatalf("Raw: %v", err)
	}
	f.Close()
	// Sparse: no 32 MiB written.
	if err := os.Truncate(filepath.Join(dir, "over.txt"), MaxRawBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Raw("over.txt"); reason(err) != ReasonTooLarge {
		t.Errorf("bytes over the bound: %v", err)
	}
}

func TestListingIsBounded(t *testing.T) {
	files := map[string]string{}
	for i := range MaxEntries + 3 {
		files[fmt.Sprintf("many/f%05d", i)] = ""
	}
	tr, _ := tree(t, files)
	l, err := tr.List("many")
	if err != nil || len(l.Entries) != MaxEntries || !l.Truncated || l.Entries[0].Name != "f00000" {
		t.Errorf("%d entries, truncated %v, %v", len(l.Entries), l.Truncated, err)
	}
}

func TestErrorsNameThePath(t *testing.T) {
	for _, r := range []Reason{ReasonPath, ReasonNotFound, ReasonNotFile, ReasonNotDirectory, ReasonTooLarge, ReasonBinary} {
		if s := (&Error{Reason: r, Path: "a/b.c"}).Error(); !bytes.Contains([]byte(s), []byte("a/b.c")) {
			t.Errorf("%s: %s", r, s)
		}
	}
}
