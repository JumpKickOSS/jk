package pipeline

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// The files kept across daemons are bounded: one not written for a month goes, then the least
// recently written past the budget, and a write's temporary file an hour old.
func TestPruneKept(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name   string
		files  map[string]time.Duration // name -> age
		budget int64
		left   []string
	}{
		{"recent files stay", map[string]time.Duration{"a": time.Hour, "b": time.Minute}, 1 << 20, []string{"a", "b"}},
		{"a month unused goes", map[string]time.Duration{"a": 31 * 24 * time.Hour, "b": time.Minute}, 1 << 20, []string{"b"}},
		{"past the budget the oldest go", map[string]time.Duration{"a": 3 * time.Hour, "b": 2 * time.Hour, "c": time.Hour}, 25, []string{"b", "c"}},
		{"a temporary file an hour old goes", map[string]time.Duration{"a.tmp123": 2 * time.Hour, "b.tmp9": time.Minute}, 1 << 20, []string{"b.tmp9"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, age := range c.files {
				p := filepath.Join(dir, name)
				if err := os.WriteFile(p, make([]byte, 10), 0o600); err != nil {
					t.Fatal(err)
				}
				at := now.Add(-age)
				if err := os.Chtimes(p, at, at); err != nil {
					t.Fatal(err)
				}
			}
			pruneKept(context.Background(), dir, c.budget, now)
			var left []string
			ents, _ := os.ReadDir(dir)
			for _, e := range ents {
				left = append(left, e.Name())
			}
			slices.Sort(left)
			if !reflect.DeepEqual(left, c.left) {
				t.Fatalf("left %v, want %v", left, c.left)
			}
		})
	}
}

// countingDescribe is describeOnly counting its describes: each is a start of the pack's host.
type countingDescribe struct {
	describeOnly
	n *atomic.Int32
}

func (h countingDescribe) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	h.n.Add(1)
	return h.describeOnly.Serve(ctx, rwc)
}

// A binding outlives the daemon: the next one binds the request without the pack's host while the
// installs of its kind are those it was made among and its home exists; an install added or a
// home removed while no daemon ran binds it again; a file of another kind is ignored.
func TestBindingsKeptAcrossDaemons(t *testing.T) {
	cases := []struct {
		name    string
		between func(t *testing.T, home, runtimes string)
		want    string // the home's base name the next daemon binds
		kept    bool   // without the host
	}{
		{"nothing moved", func(*testing.T, string, string) {}, "acme-3.4.0", true},
		{"an install added", func(t *testing.T, _, runtimes string) {
			writeFiles(t, filepath.Join(runtimes, "acme-3.9.1"), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.9.1\n"})
		}, "acme-3.9.1", false},
		{"the home removed", func(t *testing.T, _, runtimes string) {
			if err := os.RemoveAll(filepath.Join(runtimes, "acme-3.4.0")); err != nil {
				t.Fatal(err)
			}
		}, "acme-3.2.0", false},
		{"another kind of file", func(t *testing.T, home, _ string) {
			if err := os.WriteFile(filepath.Join(home, "cache", "plan", "bindings"), []byte("junk"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "acme-3.4.0", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("JK_TOOLCHAIN_DISCOVER", "")
			root := t.TempDir()
			runtimes := filepath.Join(root, "runtimes")
			for _, v := range []string{"3.2.0", "3.4.0"} {
				writeFiles(t, filepath.Join(runtimes, "acme-"+v), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": v + "\n"})
			}
			d := staticDescriptor(t, runtimes)
			d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
			home := filepath.Join(root, "home")
			var starts atomic.Int32
			daemon := func() (*Pipeline, *pack.Host) {
				p, err := New(Config{Home: home, HelperDir: t.TempDir(),
					InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost { return countingDescribe{describeOnly{d}, &starts} }}}})
				if err != nil {
					t.Fatal(err)
				}
				mgr, err := p.managerAt(filepath.Join(root, "ws"))
				if err != nil {
					t.Fatal(err)
				}
				h, err := mgr.Host("acme")
				if err != nil {
					t.Fatal(err)
				}
				return p, h
			}
			bind := func(p *Pipeline, h *pack.Host) string {
				t.Helper()
				got, err := (&binder{p: p, offline: true}).Bind(context.Background(), h, "app",
					[]protocol.ToolchainRequest{{Kind: "acmert", Request: "3", Level: "3"}, {Kind: "acmert", Request: ">=3 <3.5", Level: "3", Role: "test"}})
				if err != nil || len(got) != 2 {
					t.Fatalf("bind: %v %+v", err, got)
				}
				return filepath.Base(got[0].Home)
			}
			p, h := daemon()
			if got := bind(p, h); got != "acme-3.4.0" {
				t.Fatalf("first daemon bound %s", got)
			}
			if err := p.Close(context.Background()); err != nil {
				t.Fatal(err)
			}
			c.between(t, home, runtimes)
			starts.Store(0)
			p, h = daemon()
			defer p.Close(context.Background())
			if got := bind(p, h); got != c.want {
				t.Fatalf("the next daemon bound %s, want %s", got, c.want)
			}
			if kept := starts.Load() == 0; kept != c.kept {
				t.Fatalf("bound without the host: %v, want %v (%d starts)", kept, c.kept, starts.Load())
			}
		})
	}
}

// A binder memo key gives back the hints it was made under (the kind's discovery variables).
func TestMemoHints(t *testing.T) {
	cases := []struct {
		key  string
		want toolchain.Hints
	}{
		{"java\x00jdk\x0025\x00false\x00\x00", nil},
		{"java\x00jdk\x0025\x00false\x00\x00JAVA_HOME=/opt/jdk\x00", toolchain.Hints{"JAVA_HOME": "/opt/jdk"}},
		{"java\x00jdk\x0025\x00true\x00toolchain:jdk:temurin-25true\x00JAVA_HOME=/a\x00JDK_HOME=/b\x00", toolchain.Hints{"JAVA_HOME": "/a", "JDK_HOME": "/b"}},
	}
	for _, c := range cases {
		if got := memoHints(c.key); !reflect.DeepEqual(got, c.want) {
			t.Errorf("memoHints(%q) = %v, want %v", c.key, got, c.want)
		}
		if memoKind(c.key) != "jdk" {
			t.Errorf("memoKind(%q) = %q", c.key, memoKind(c.key))
		}
	}
}
