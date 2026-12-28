package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
)

// A program a pack's describe file lists (the Java pack's mvn) runs as `jk tool run -- <name>
// ARGS...`: every argument after the name is the program's; a name no pack lists stays unknown.
func TestProgramVerbRunsThroughToolResolve(t *testing.T) {
	packs := t.TempDir()
	dir := filepath.Join(packs, "lang")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"pack.json":     `{"pack": "lang", "describe": "describe.json"}`,
		"describe.json": `{"pack": "lang", "programs": ["greet"]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (int, string) {
		h := newHarness(t, nil)
		h.c.environ = func() []string { return []string{"JK_PACKS=" + packs} }
		code := h.run(args...)
		return code, h.out.String() + h.err.String()
	}
	// No daemon answers here: the call reaching tool/resolve's dial is the proof of the dispatch.
	if code, out := run("greet", "-q", "--help"); code == 0 || !strings.Contains(out, "tool/resolve") {
		t.Errorf("jk greet: exit %d %q, want it run through jk tool run", code, out)
	}
	if code, out := run("nosuch", "-q"); code == 0 || strings.Contains(out, "tool/resolve") {
		t.Errorf("jk nosuch: exit %d %q, want an unknown command", code, out)
	}
}

// jk pack install asks the site the home's config.toml names, or the one JK_RELEASES_URL does.
func TestPackInstallAsksTheHomesSite(t *testing.T) {
	stub := filepath.Join("packs", "lang")
	for _, over := range []bool{false, true} {
		var asked [2][]string
		var urls [2]string
		for i := range urls {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked[i] = append(asked[i], r.URL.Path)
				http.NotFound(w, r)
			}))
			defer srv.Close()
			urls[i] = srv.URL
		}
		var env []string
		want := 0
		if over {
			env, want = []string{"JK_RELEASES_URL=" + urls[1]}, 1
		}
		h := newHarness(t, nil)
		h.c.environ = func() []string { return env }
		home := h.c.jkHome()
		if err := os.MkdirAll(filepath.Join(home, stub), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{
			"config.toml":                            "[release]\nsite = \"" + urls[0] + "\"\n",
			filepath.Join(stub, "pack.json"):         `{"pack": "lang", "host": {"argv": ["x"]}}`,
			filepath.Join(stub, release.PayloadFile): `{"pack":"lang","version":"1.2.3","archive":"jk-pack-lang-1.2.3.tar.gz","sha256":"` + strings.Repeat("a", 64) + `","size":1}`,
		} {
			if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if code := h.run("--no-ansi", "pack", "install", "lang"); code == 0 || !strings.Contains(strings.Join(strings.Fields(h.err.String()), ""), urls[want]+"/1.2.3/jk-pack-lang-1.2.3.tar.gz") {
			t.Errorf("exit %d: %s, want it to name %s", code, h.err.String(), urls[want])
		}
		if len(asked[want]) != 1 || len(asked[1-want]) != 0 {
			t.Errorf("JK_RELEASES_URL set %v: the home's site was asked %q, the variable's %q", over, asked[0], asked[1])
		}
	}
}
