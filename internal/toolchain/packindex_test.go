package toolchain

import (
	"context"
	"errors"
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
	index := func(context.Context) (protocol.CatalogResult, error) {
		asked++
		if fail {
			return protocol.CatalogResult{}, errors.New("feed unreachable")
		}
		return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{
			{Vendor: "temurin", Version: "25.0.5", Platform: linuxAMD, URL: "https://example.invalid/t25.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"},
			{Vendor: "temurin", Version: "26.0.1", Platform: linuxAMD, URL: "https://example.invalid/t26.tar.xz", SHA256: strings.Repeat("b", 64), Archive: "tar.xz"},
			{Vendor: "bad", Version: "not a version", Platform: linuxAMD, URL: "x", Archive: "tar.gz"},
		}}, nil
	}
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

// A job warms the pack's catalog beside its plan (WarmPackCatalog); a select that comes while the
// warm is asking waits for it and reads its answer: the pack is asked once between them.
func TestWarmPackCatalogIsTheBindsAnswer(t *testing.T) {
	s, _ := newSvc(t, linuxAMD, nil)
	d := Descriptor{Kind: "jdkx", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}",
		Catalog: protocol.ToolchainCatalog{FromPack: true}}
	if err := s.Register(d); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	index := func(context.Context) (protocol.CatalogResult, error) {
		if asked.Add(1) == 1 {
			close(started)
		}
		<-release
		return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{
			{Vendor: "temurin", Version: "25.0.5", Platform: linuxAMD, URL: "https://example.invalid/t25.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"},
		}}, nil
	}
	ctx := context.Background()
	warmed := make(chan error, 1)
	go func() { warmed <- s.WarmPackCatalog(ctx, "jdkx", index) }()
	<-started
	selected := make(chan error, 1)
	go func() {
		got, err := s.Select(ctx, Request{Kind: "jdkx", Requirement: "25", Index: index, NoDiscover: true})
		if err == nil && (got.Download == nil || got.Pin.Identity != "temurin-25.0.5") {
			err = errors.New("selection " + got.Pin.Identity)
		}
		selected <- err
	}()
	time.Sleep(50 * time.Millisecond) // the select is waiting on the warm, not asking itself
	close(release)
	if err := <-warmed; err != nil {
		t.Fatal(err)
	}
	if err := <-selected; err != nil {
		t.Fatal(err)
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("the pack was asked %d times, want once", n)
	}
	// A kind whose catalog is not the pack's: nothing asked.
	if err := s.WarmPackCatalog(ctx, "nosuch", index); err != nil || asked.Load() != 1 {
		t.Fatalf("unknown kind: %v, asked %d", err, asked.Load())
	}
}
