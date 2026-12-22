package bsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile/osfiletest"
)

// An editor and jkd may name one file by two paths where a link is on the way (macOS's
// /var/tmp is /private/var/tmp, a junction on Windows): inverseSources finds the target either way round.
func TestInverseSourcesThroughALink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	src := filepath.Join(real, "svc", "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "B.java"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	osfiletest.DirLink(t, real, link)
	cases := []struct{ name, root, file string }{
		{"same names", filepath.Join(real, "svc", "src"), filepath.Join(real, "svc", "src", "B.java")},
		{"the editor names the link", filepath.Join(real, "svc", "src"), filepath.Join(link, "svc", "src", "B.java")},
		{"jkd names the link", filepath.Join(link, "svc", "src"), filepath.Join(real, "svc", "src", "B.java")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := &Answers{SourceRoots: map[string][]string{"file:///w#svc": {c.root}}}
			params, _ := json.Marshal(map[string]any{"textDocument": map[string]string{"uri": fileURI(c.file)}})
			got, err := inverseSources(a, params)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(got)
			if !strings.Contains(string(b), "file:///w#svc") {
				t.Fatalf("targets %s, want the svc target", b)
			}
		})
	}
}
