package pack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Config.PackDir: a pack complete elsewhere runs from there as soon as it is registered; one not
// present yet is made present when its host starts, with the job's notes on the context, and a
// failure is the host's start error naming the pack. The identity follows the directory it runs
// from.
func TestPackDirHook(t *testing.T) {
	stub, full := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(full, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(full, "lib", "host.jar"), []byte("jar"), 0o644)
	present := false
	var fetches []bool
	var heard []string
	fail := error(nil)
	m := New(Config{WorkspaceRoot: t.TempDir(), PackDir: func(ctx context.Context, d *Descriptor, fetch bool) (string, error) {
		fetches = append(fetches, fetch)
		if d.Dir != stub {
			t.Errorf("asked about %s", d.Dir)
		}
		if fetch {
			if fail != nil {
				return "", fail
			}
			NotesOf(ctx)("fetching")
			present = true
		}
		if present {
			return full, nil
		}
		return "", nil
	}})
	d := Descriptor{Pack: "demo", Dir: stub, Host: HostLaunch{Argv: []string{"x"}}, Identity: []string{"lib"}}
	if err := m.Register(d); err != nil {
		t.Fatal(err)
	}
	h, _ := m.Host("demo")
	if h.dir() != stub || len(fetches) != 1 || fetches[0] {
		t.Fatalf("registered: dir %s, calls %v", h.dir(), fetches)
	}
	before := m.packIdentity(h, protocol.Descriptor{})
	fail = errors.New("no network")
	if err := h.ensureDir(context.Background()); err == nil || !strings.Contains(err.Error(), "pack demo: no network") {
		t.Errorf("a failed fetch: %v", err)
	}
	fail = nil
	ctx := WithNotes(context.Background(), func(s string) { heard = append(heard, s) })
	if err := h.ensureDir(ctx); err != nil {
		t.Fatal(err)
	}
	if h.dir() != full || len(heard) != 1 {
		t.Errorf("after the fetch: dir %s, notes %q", h.dir(), heard)
	}
	if after := m.packIdentity(h, protocol.Descriptor{}); after == before || after == "" {
		t.Error("the identity did not follow the directory the pack runs from")
	}
	n := len(fetches)
	if err := h.ensureDir(ctx); err != nil || len(fetches) != n {
		t.Errorf("a second start asked again: %v %v", err, fetches)
	}
	// Registered once it is present: runs from there at once.
	m2 := New(Config{WorkspaceRoot: t.TempDir(), PackDir: m.cfg.PackDir})
	_ = m2.Register(d)
	if h2, _ := m2.Host("demo"); h2.dir() != full {
		t.Errorf("a second manager runs it from %s", h2.dir())
	}
}
