package packsdk

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestFileDigest(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FileDigest(f); got != "sha256:2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881" {
		t.Errorf("digest %q", got)
	}
	if got := FileDigest(f + "-not-there"); got != Absent {
		t.Errorf("a missing file's digest %q", got)
	}
	if item := Personal("n", FileDigest(f)); !item.Personal || *item.Value != FileDigest(f) {
		t.Errorf("%+v", item)
	}
	if Personal("n", Absent).Personal {
		t.Error("a file that is not there holds a login")
	}
}

func TestSkips(t *testing.T) {
	for _, c := range []struct {
		pattern string
		want    bool
	}{{"p:test", true}, {"p:*", true}, {"p:build", false}, {"q:test", false}, {"[", false}} {
		if got := Skips(&protocol.BuildRequest{SkipKinds: []string{"x:y", c.pattern}}, "p:test"); got != c.want {
			t.Errorf("%s: %v", c.pattern, got)
		}
	}
	if Skips(nil, "p:test") {
		t.Error("no request skips")
	}
}

func TestErrDiag(t *testing.T) {
	d := ErrDiag("p:plan", "", "no %s", "x")
	if d.Severity != protocol.SeverityError || d.Code != "p:plan" || d.Message != "no x" || d.Location != nil {
		t.Errorf("%+v", d)
	}
	if d := ErrDiag("p:plan", "f", "x"); d.Location == nil || d.Location.File != "f" {
		t.Errorf("%+v", d)
	}
}

// A root is one workspace however it is written (the node pack's copy compared its text), and
// reports handed over with no root are the innermost member's of the id, "..x" being a name like
// any other.
func TestMembers(t *testing.T) {
	var ms Members[string]
	root, other := filepath.FromSlash("/w"), filepath.FromSlash("/o")
	ms.Put(root, "b", filepath.Join(root, "b"), "w b")
	ms.Put(root+string(filepath.Separator), "a", filepath.Join(root, "a"), "w a")
	ms.Put(other, "a", other, "o a")
	ms.Put(filepath.Join(other, "..x"), "a", filepath.Join(other, "..x"), "inner a")
	if got := ms.Get(filepath.FromSlash("/w/x/.."), "a"); got != "w a" {
		t.Errorf("another spelling of the root: %q", got)
	}
	if got := ms.Get(root, "c"); got != "" {
		t.Errorf("never read: %q", got)
	}
	if got := ms.In(root); !slices.Equal(got, []string{"w a", "w b"}) {
		t.Errorf("In: %v", got)
	}
	for _, c := range []struct{ root, id, report, want string }{
		{root, "a", "/elsewhere/r.xml", "w a"},
		{"", "a", "/w/a/r.xml", "w a"},
		{"", "a", "/o/r.xml", "o a"},
		{"", "a", "/o/..x/r.xml", "inner a"},
		{"", "b", "/o/r.xml", ""},
	} {
		in := protocol.CollectParams{Root: c.root, Member: c.id, Reports: []string{filepath.FromSlash(c.report)}}
		if got := ms.Collected(in); got != c.want {
			t.Errorf("Collected(%q, %q, %q) = %q, want %q", c.root, c.id, c.report, got, c.want)
		}
	}
	if got := ms.Collected(protocol.CollectParams{Member: "a"}); got != "" {
		t.Errorf("no root and no report: %q", got)
	}
}

func TestFetchIndex(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer s.Close()
	if b, err := FetchIndex(t.Context(), nil, s.URL+"/index"); err != nil || string(b) != "[]" {
		t.Errorf("%q, %v", b, err)
	}
	if _, err := FetchIndex(t.Context(), nil, s.URL+"/gone"); err == nil || !strings.Contains(err.Error(), "/gone: 404") {
		t.Errorf("a missing index: %v", err)
	}
}
