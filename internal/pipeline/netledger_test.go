package pipeline

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// A Retry-After past jkd's bound is a cooldown of at most an hour: a header does not wedge a host.
func TestHostLedgerBoundsACooldown(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	l := newHostLedger()
	l.now = func() time.Time { return now }
	until := l.rateLimited("Registry.Example.org", 7200*time.Second)
	if want := now.Add(time.Hour); !until.Equal(want) {
		t.Fatalf("cooldown until %v, want %v", until, want)
	}
	if got := l.coolUntil("registry.example.org"); !got.Equal(until) {
		t.Errorf("the host's other spelling cools until %v, want %v", got, until)
	}
	now = now.Add(time.Hour)
	if got := l.coolUntil("registry.example.org"); !got.IsZero() {
		t.Errorf("a lapsed cooldown still holds: %v", got)
	}
}

// A cooldown outlives the daemon: the next jkd of the home, and one that runs beside it, asks the host
// no sooner, and a file that says longer than a cooldown may last, or does not read, wedges nothing.
func TestACooldownOutlivesTheDaemon(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	file := filepath.Join(t.TempDir(), "cooldowns.json")
	start := func() *hostLedger {
		l := newHostLedger()
		l.now = func() time.Time { return now }
		l.keepIn(file)
		return l
	}
	first, beside := start(), start()
	until := first.rateLimited("Registry.example.org", 10*time.Minute)
	beside.rateLimited("other.example.org", time.Minute)
	next := start()
	if got := next.coolUntil("registry.example.org"); !got.Equal(until) {
		t.Errorf("the next daemon's cooldown is until %v, want %v", got, until)
	}
	if next.coolUntil("other.example.org").IsZero() {
		t.Error("the cooldown a second daemon kept is lost")
	}
	if ts := next.since(nil); len(ts) != 0 {
		t.Errorf("a cooldown taken over counts as traffic: %+v", ts)
	}
	now = now.Add(11 * time.Minute)
	if got := start().coolUntil("registry.example.org"); !got.IsZero() {
		t.Errorf("a lapsed cooldown is taken over: %v", got)
	}
	for _, c := range []struct {
		text string
		want time.Time
	}{{`{"registry.example.org":99999999999999}`, now.Add(maxCooldown)}, {`{"registry`, time.Time{}}} {
		if err := os.WriteFile(file, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := start().coolUntil("registry.example.org"); !got.Equal(c.want) {
			t.Errorf("%s: cooling until %v, want %v", c.text, got, c.want)
		}
	}
}

// One ledger serves every workspace's fetch/get: a host that rate-limited one workspace's pack is
// not asked by the next workspace's, and both jobs' traffic is counted where a run can read it.
func TestRegistryFetchCooldownIsDaemonWide(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	host := hostOf(t, srv.URL)
	ledger := newHostLedger()
	a := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, ledger)
	b := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, ledger)
	mark := ledger.mark()
	if _, err := a.fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + "/a.pom"}); err == nil {
		t.Fatal("a refusing host answered")
	}
	_, err := b.fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + "/b.pom"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("the other workspace's fetch: %v, want the cooldown's 429", err)
	}
	if hits.Load() != 1 {
		t.Errorf("%d requests reached the host, want 1: the cooldown is the daemon's", hits.Load())
	}
	got := ledger.since(mark)
	if len(got) != 1 || got[0].Host != host || got[0].Requests != 1 || got[0].RateLimited != 1 || got[0].Refused != 1 || got[0].CoolingUntil == 0 {
		t.Fatalf("traffic %+v, want one request, one 429, one not sent, cooling", got)
	}
	notes := trafficNotes(got)
	if len(notes) != 1 || !strings.Contains(notes[0], host+" is rate-limiting this network (HTTP 429: 1 refusal, 1 request not sent") ||
		!strings.Contains(notes[0], "jkd sends it nothing until") || !strings.Contains(notes[0], "a pack with a mirror asks that") {
		t.Errorf("notes %q", notes)
	}
}

// A short Retry-After is waited out and the wait counted, so a run can say how long it waited.
func TestRegistryFetchCountsAShortWait(t *testing.T) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	f := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, nil)
	f.sleep = func(context.Context, time.Duration) error { return nil }
	if _, err := f.fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + "/x"}); err != nil {
		t.Fatal(err)
	}
	got := f.net.since(nil)
	if len(got) != 1 || got[0].Requests != 2 || got[0].RateLimited != 1 || got[0].WaitedMs != 3000 || got[0].CoolingUntil != 0 {
		t.Fatalf("traffic %+v, want two requests, one 429, 3 s waited, no cooldown", got)
	}
}

// After a 429 a host gets fewer requests at once.
func TestHostLedgerSlotsNarrowAfterARefusal(t *testing.T) {
	l := newHostLedger()
	ended, cancel := context.WithCancel(context.Background())
	cancel() // a free slot is given whatever the context; a wait for one ends at once
	held := func() int {
		var rel []func()
		for {
			r, err := l.acquire(ended, "h")
			if err != nil {
				break
			}
			rel = append(rel, r)
		}
		for _, r := range rel {
			r()
		}
		return len(rel)
	}
	if got := held(); got != hostSlots {
		t.Fatalf("%d slots, want %d", got, hostSlots)
	}
	l.rateLimited("h", 0)
	if got := held(); got != hostSlotsLimited {
		t.Fatalf("%d slots after a 429, want %d", got, hostSlotsLimited)
	}
}

// A package file's 429 with no Retry-After (Maven Central sends none) costs one request: the host
// cools down and the download fails at once instead of being tried again for seconds, and the next
// file from that host sends nothing; a file from another host (the mirror) is fetched as usual.
func TestPackageDownloadHonoursTheCooldown(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer refusing.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "bytes")
	}))
	defer mirror.Close()
	var slept []time.Duration
	tools, err := toolchain.New(toolchain.Config{Sync: noSync, Root: filepath.Join(t.TempDir(), "tc"),
		Sleep: func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{tools: tools, net: newHostLedger(), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()
	dir := t.TempDir()

	_, err = p.downloadCounted(ctx, refusing.URL+"/a.jar", filepath.Join(dir, "a"), 0, nil)
	if err == nil || !strings.Contains(err.Error(), "rate-limiting") {
		t.Fatalf("download from a refusing host: %v", err)
	}
	_, err = p.downloadCounted(ctx, refusing.URL+"/b.jar", filepath.Join(dir, "b"), 0, nil)
	if err == nil || !strings.Contains(err.Error(), "rate-limiting") {
		t.Fatalf("download during the cooldown: %v", err)
	}
	if n, err := p.downloadCounted(ctx, mirror.URL+"/a.jar", filepath.Join(dir, "m"), 0, nil); err != nil || n != 5 {
		t.Fatalf("download from the mirror: %d %v", n, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits["/a.jar"] != 1 || hits["/b.jar"] != 0 {
		t.Errorf("requests %v, want one for the refusal and none during the cooldown", hits)
	}
	if len(slept) != 0 {
		t.Errorf("waited %v on a quota refusal", slept)
	}
	by := map[string]protocol.HostTraffic{}
	for _, h := range p.net.since(nil) {
		by[h.Host] = h
	}
	r, m := by[hostOf(t, refusing.URL)], by[hostOf(t, mirror.URL)]
	if r.Requests != 1 || r.RateLimited != 1 || r.Refused != 1 || r.CoolingUntil == 0 || m.Requests != 1 || m.RateLimited != 0 {
		t.Errorf("traffic %+v", by)
	}
}

func hostOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}
