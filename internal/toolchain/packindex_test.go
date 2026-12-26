package toolchain

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// A kind whose catalog says fromPack is served by the pack's toolchain/catalog (Request.Index):
// asked once per TTL, kept on disk, used offline and when the pack fails.
func TestPackServedCatalog(t *testing.T) {
	s, clk := newSvc(t, linuxAMD, nil)
	d := Descriptor{Kind: "jdkx", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}",
		Catalog: protocol.ToolchainCatalog{FromPack: true, TTLMs: int64(time.Hour / time.Millisecond)}}
	if err := s.Register(d); err != nil {
		t.Fatal(err)
	}
	asked := 0
	fail := false
	index := askOnly(func(context.Context) (protocol.CatalogResult, error) {
		asked++
		if fail {
			return protocol.CatalogResult{}, errors.New("feed unreachable")
		}
		return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{
			{Vendor: "temurin", Version: "25.0.5", Platform: linuxAMD, URL: "https://example.invalid/t25.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"},
			{Vendor: "temurin", Version: "26.0.1", Platform: linuxAMD, URL: "https://example.invalid/t26.tar.xz", SHA256: strings.Repeat("b", 64), Archive: "tar.xz"},
			{Vendor: "bad", Version: "not a version", Platform: linuxAMD, URL: "x", Archive: "tar.gz"},
		}}, nil
	})
	ctx := context.Background()
	sel := func(r Request) (Selection, error) {
		r.Kind, r.Index, r.NoDiscover = "jdkx", index, true
		return s.Select(ctx, r)
	}
	got, err := sel(Request{Requirement: "25"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Download == nil || got.Pin.Identity != "temurin-25.0.5" {
		t.Fatalf("selection %+v", got)
	}
	if _, err := sel(Request{Requirement: "26"}); err != nil || asked != 1 {
		t.Fatalf("second select: err %v, asked %d (want the cached answer)", err, asked)
	}
	// Offline: only the copy on disk, never the pack.
	clk.advance(2 * time.Hour)
	if got, err := sel(Request{Requirement: "26", Offline: true}); !errors.Is(err, ErrOffline) || asked != 1 {
		t.Fatalf("offline: %+v %v, asked %d", got, err, asked)
	}
	// Stale and the pack fails: the old copy still answers.
	fail = true
	if got, err := sel(Request{Requirement: "26"}); err != nil || got.Pin.Identity != "temurin-26.0.1" || asked != 2 {
		t.Fatalf("pack failing: %+v %v, asked %d", got, err, asked)
	}
	// Without an Index the kind has no entries at all.
	if _, err := s.Select(ctx, Request{Kind: "jdkx", Requirement: "25", NoDiscover: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no index: %v", err)
	}
}

// A select that comes while another asks the pack's catalog waits for it and reads its answer: the
// pack is asked once between them.
func TestSelectsAskThePackCatalogOnce(t *testing.T) {
	s, _ := newSvc(t, linuxAMD, nil)
	d := Descriptor{Kind: "jdkx", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}",
		Catalog: protocol.ToolchainCatalog{FromPack: true}}
	if err := s.Register(d); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	index := askOnly(func(context.Context) (protocol.CatalogResult, error) {
		if asked.Add(1) == 1 {
			close(started)
		}
		<-release
		return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{
			{Vendor: "temurin", Version: "25.0.5", Platform: linuxAMD, URL: "https://example.invalid/t25.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"},
		}}, nil
	})
	ctx := context.Background()
	selected := make(chan error, 2)
	sel := func() {
		got, err := s.Select(ctx, Request{Kind: "jdkx", Requirement: "25", Index: index, NoDiscover: true})
		if err == nil && (got.Download == nil || got.Pin.Identity != "temurin-25.0.5") {
			err = errors.New("selection " + got.Pin.Identity)
		}
		selected <- err
	}
	go sel()
	<-started
	go sel()
	time.Sleep(50 * time.Millisecond) // the second is waiting on the first, not asking itself
	close(release)
	for range 2 {
		if err := <-selected; err != nil {
			t.Fatal(err)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("the pack was asked %d times, want once", n)
	}
}

// An install that satisfies the request is chosen without the kind's catalog, which may be a
// request to the network; a channel, a pin's digests and a request nothing installed satisfies
// read it.
func TestAnInstallThatSatisfiesReadsNoCatalog(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "acme-25.0.4")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "VERSION"), []byte("25.0.4 acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Descriptor{Kind: "jdkx", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}", Channels: []string{"lts"},
		Discover: protocol.ToolchainDiscovery{Dirs: []string{filepath.Join(root, "*")}},
		Inspect: protocol.ToolchainInspection{Markers: []string{"VERSION"},
			VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^(\S+)`, Vendor: `^\S+ (\S+)`}},
		Catalog: protocol.ToolchainCatalog{FromPack: true}}
	for _, c := range []struct {
		name string
		r    Request
		asks int32
	}{
		{"the installed line", Request{Requirement: "25"}, 0},
		{"the default", Request{}, 0},
		{"a line that is not installed", Request{Requirement: "26"}, 1},
		{"a channel", Request{Requirement: "lts"}, 1},
		{"digests to write down", Request{Requirement: "25", Digests: true}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newSvc(t, linuxAMD, nil)
			if err := s.Register(d); err != nil {
				t.Fatal(err)
			}
			var asked atomic.Int32
			c.r.Kind = "jdkx"
			c.r.Index = askOnly(func(context.Context) (protocol.CatalogResult, error) {
				asked.Add(1)
				return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{
					{Vendor: "acme", Version: "25.0.4", Channels: []string{"lts"}, Platform: linuxAMD, URL: "https://example.invalid/t25.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"},
					{Vendor: "acme", Version: "26.0.1", Platform: linuxAMD, URL: "https://example.invalid/t26.tar.gz", SHA256: strings.Repeat("b", 64), Archive: "tar.gz"},
				}}, nil
			})
			got, err := s.Select(context.Background(), c.r)
			if err != nil {
				t.Fatal(err)
			}
			if asked.Load() != c.asks {
				t.Errorf("the pack's catalog was asked %d times, want %d", asked.Load(), c.asks)
			}
			if installed := c.r.Requirement != "26"; (got.Installed != nil) != installed {
				t.Errorf("selection %+v, want an install: %v", got, installed)
			}
			if c.r.Digests && got.Pin.SHA256[PlatformKey(linuxAMD)] != strings.Repeat("a", 64) {
				t.Errorf("pin %+v, want the catalog's digest", got.Pin)
			}
		})
	}
}

// askOnly is a PackIndex with nothing to ready: ask is f.
func askOnly(f func(context.Context) (protocol.CatalogResult, error)) PackIndex {
	return func(context.Context) (func(context.Context) (protocol.CatalogResult, error), func(), error) {
		return f, func() {}, nil
	}
}

// A caller whose pack is still being readied (its host waits for a memory lease) holds nothing
// the others need: a select whose pack is ready asks it and answers, and the waiting caller, once
// ready, finds that answer on disk and asks nothing (ticket JK-ZTP8N: one held the kind's
// catalog lock while its host waited for room the others' own hosts held).
func TestAPackBeingReadiedHoldsNoCatalogLock(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ready bool // the stuck caller's pack becomes ready in the end (else its readying fails)
	}{
		{"readied later", true},
		{"readying fails", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newSvc(t, linuxAMD, nil)
			if err := s.Register(Descriptor{Kind: "jdkx", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}",
				Catalog: protocol.ToolchainCatalog{FromPack: true}}); err != nil {
				t.Fatal(err)
			}
			var asked, readied, released atomic.Int32
			answer := func(context.Context) (protocol.CatalogResult, error) {
				asked.Add(1)
				return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{
					{Vendor: "temurin", Version: "25.0.5", Platform: linuxAMD, URL: "https://example.invalid/t25.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"},
				}}, nil
			}
			readying, unblock := make(chan struct{}), make(chan struct{})
			stuck := func(ctx context.Context) (func(context.Context) (protocol.CatalogResult, error), func(), error) {
				close(readying)
				select {
				case <-unblock:
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				}
				if !tc.ready {
					return nil, nil, errors.New("no room for the host")
				}
				readied.Add(1)
				return answer, func() { released.Add(1) }, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			first := make(chan error, 1)
			go func() {
				_, err := s.Select(ctx, Request{Kind: "jdkx", Requirement: "25", Index: stuck, NoDiscover: true})
				first <- err
			}()
			<-readying
			ready := func(context.Context) (func(context.Context) (protocol.CatalogResult, error), func(), error) {
				readied.Add(1)
				return answer, func() { released.Add(1) }, nil
			}
			got, err := s.Select(ctx, Request{Kind: "jdkx", Requirement: "25", Index: ready, NoDiscover: true})
			if err != nil || got.Download == nil || got.Pin.Identity != "temurin-25.0.5" {
				t.Fatalf("the ready select behind a caller still readying: %+v %v", got, err)
			}
			close(unblock)
			if err := <-first; err != nil {
				t.Fatalf("the caller readied later: %v", err)
			}
			if n := asked.Load(); n != 1 {
				t.Fatalf("the pack was asked %d times, want once (the later caller reads the answer on disk)", n)
			}
			if r, d := readied.Load(), released.Load(); r != d {
				t.Fatalf("%d readied, %d released", r, d)
			}
		})
	}
}
