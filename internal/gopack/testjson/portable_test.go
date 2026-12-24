package testjson

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPortable: only the line a testing.T message starts with is written without the machine's
// directories; everything else in the stream, and what a test prints about other paths, is kept.
func TestPortable(t *testing.T) {
	top := t.TempDir()
	member, other := filepath.Join(top, "w", "m"), filepath.Join(top, "elsewhere", "m")
	goroot, modcache := filepath.Join(top, "sdk"), filepath.Join(top, "w", "m", "modcache")
	for _, f := range []string{"w/m/a/a_test.go", "elsewhere/m/a/a_test.go", "w/lib/l.go", "elsewhere/lib/l.go", "w/m/gone.go", "sdk/src/testing/testing.go", "w/m/modcache/example.com/d@v1.0.0/d.go"} {
		p := filepath.Join(top, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := NewDirs(member, goroot, modcache)
	at := func(dir, rest string) string { return "    " + filepath.ToSlash(dir) + rest }
	for _, c := range []struct{ name, out, there string }{
		{"in the member", at(member, "/a/a_test.go:3: x\n"), at(other, "/a/a_test.go:3: x\n")},
		{"in another member", at(top, "/w/lib/l.go:3: x\n"), at(top, "/elsewhere/lib/l.go:3: x\n")},
		{"not in the other checkout", at(member, "/gone.go:3: x\n"), "    gone.go:3: x\n"},
		{"the toolchain's", at(goroot, "/src/testing/testing.go:1: x\n"), "    $GOROOT/src/testing/testing.go:1: x\n"},
		{"a dependency's, its cache in the member", at(modcache, "/example.com/d@v1.0.0/d.go:3: x\n"), "    $GOMODCACHE/example.com/d@v1.0.0/d.go:3: x\n"},
		{"a path the test prints", "see " + filepath.ToSlash(member) + "/a/a_test.go:3: x\n", ""},
		{"a message's later line", "    " + at(member, "/a/a_test.go:3: x\n"), ""},
		{"a file that is not there", at(member, "/no.go:3: x\n"), ""},
		{"a base name", "    a_test.go:3: <x>\n", ""},
		{"a relative path the test prints", "    a/a_test.go:3: x\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			line, err := json.Marshal(Event{Action: "output", Package: "p", Test: "T", Output: c.out, OutputType: "error"})
			if err != nil {
				t.Fatal(err)
			}
			line = append(line, '\n')
			kept := d.Portable(line)
			if c.there == "" {
				if string(kept) != string(line) {
					t.Fatalf("changed to %s", kept)
				}
				c.there = c.out
			} else if strings.Contains(string(kept), filepath.ToSlash(top)) {
				t.Errorf("kept with this machine's directory: %s", kept)
			}
			var ev Event
			if err := json.Unmarshal(kept, &ev); err != nil {
				t.Fatal(err)
			}
			if got := ev.local(other); got != c.there {
				t.Errorf("read elsewhere: %q, want %q", got, c.there)
			}
			if got := ev.local(member); !strings.Contains(got, "$GO") && got != c.out {
				t.Errorf("read here: %q, want %q", got, c.out)
			}
			if ev.OutputType != "error" || ev.Package != "p" {
				t.Errorf("the event %+v", ev)
			}
		})
	}
}
