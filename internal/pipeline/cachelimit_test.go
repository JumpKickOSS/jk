package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

const (
	gb  = int64(1_000_000_000) // a disk's gigabyte, as it is sold
	gib = int64(1 << 30)
)

// The default limit is 2% of the volume within 4 and 16 GiB; JK_MAX_CACHE_SIZE_GB over [cache]
// max-size-gb over the default; a value that is not a number of GiB from 0.1 to 2^20 is ignored
// and said.
func TestReadCacheLimit(t *testing.T) {
	unreadable := errors.New("statfs: no such volume")
	for _, c := range []struct {
		name    string
		env     string
		config  string // the [cache] table's body; "" for no file
		vol     int64
		volErr  error
		want    int64
		source  string
		problem bool
	}{
		{name: "a 100 GB disk: the floor", vol: 100 * gb, want: 4 * gib, source: LimitFromVolume},
		{name: "a 256 GB disk", vol: 256 * gb, want: 256 * gb / 50, source: LimitFromVolume},
		{name: "a 500 GB disk", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume},
		{name: "a 1 TB disk: the ceiling", vol: 1000 * gb, want: 16 * gib, source: LimitFromVolume},
		{name: "a 4 TB disk: the ceiling", vol: 4000 * gb, want: 16 * gib, source: LimitFromVolume},
		{name: "an unreadable volume: the floor", volErr: unreadable, want: 4 * gib, source: LimitFromFloor},
		{name: "a volume of no size: the floor", vol: 0, want: 4 * gib, source: LimitFromFloor},
		{name: "the environment", env: "0.5", vol: 500 * gb, want: gib / 2, source: LimitFromEnv},
		{name: "the environment over the file", env: "8", config: "max-size-gb = 2", vol: 500 * gb, want: 8 * gib, source: LimitFromEnv},
		{name: "the file", config: "max-size-gb = 2", vol: 500 * gb, want: 2 * gib, source: LimitFromConfig},
		{name: "the file, a fraction", config: "max-size-gb = 1.5", vol: 500 * gb, want: 3 * gib / 2, source: LimitFromConfig},
		{name: "the file over an unreadable volume", config: "max-size-gb = 6", volErr: unreadable, want: 6 * gib, source: LimitFromConfig},
		{name: "a bad environment value falls to the file", env: "lots", config: "max-size-gb = 3", vol: 500 * gb, want: 3 * gib, source: LimitFromConfig, problem: true},
		{name: "a zero falls to the default", env: "0", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "a negative file value falls to the default", config: "max-size-gb = -1", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "a string in the file is not a number", config: `max-size-gb = "8"`, vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "a CI changes nothing", env: "", vol: 256 * gb, want: 256 * gb / 50, source: LimitFromVolume},
		{name: "under a tenth of a GiB is refused", env: "0.05", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "a billionth of a GiB is not a byte", env: "1e-9", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "a tenth of a GiB is the least", env: "0.1", vol: 500 * gb, want: gib / 10, source: LimitFromEnv},
		{name: "over 2^20 GiB is refused", config: "max-size-gb = 2e6", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "2^20 GiB is the most", config: "max-size-gb = 1048576", vol: 500 * gb, want: 1 << 50, source: LimitFromConfig},
		{name: "not a number", env: "NaN", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "an infinity", env: "+Inf", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
		{name: "a config file that is not TOML is said", config: "max-size-gb = = 3", vol: 500 * gb, want: 500 * gb / 50, source: LimitFromVolume, problem: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if c.config != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[cache]\n"+c.config+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}
			if c.env != "" {
				env[MaxCacheSizeEnv] = c.env
			}
			l, err := ReadCacheLimit(home, func(k string) string { return env[k] }, osfile.Space{Total: c.vol, Free: c.vol / 2}, c.volErr)
			if l.Bytes != c.want || l.Source != c.source {
				t.Fatalf("limit %d (%s: %s), want %d (%s)", l.Bytes, l.Source, l.From, c.want, c.source)
			}
			if (err != nil) != c.problem {
				t.Errorf("problem %v, want %v", err, c.problem)
			}
			if l.From == "" {
				t.Error("no word on where the limit came from")
			}
		})
	}
}

// The low line is max(2 GiB, min(10 GiB, 5% of the volume)).
func TestLowSpaceLine(t *testing.T) {
	for _, c := range []struct {
		vol, want int64
	}{
		{16 * gb, 2 * gib},
		{64 * gb, 64 * gb / 20},
		{100 * gb, 5 * gb},
		{256 * gb, 10 * gib},
		{2000 * gb, 10 * gib},
	} {
		if got := LowSpaceLine(c.vol); got != c.want {
			t.Errorf("a %d GB volume: low under %d, want %d", c.vol/gb, got, c.want)
		}
	}
}

// When a pass is due, and its target.
func TestPassDue(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	vol := 500 * gb
	ok := osfile.Space{Total: vol, Free: 200 * gb}
	low := osfile.Space{Total: vol, Free: 5 * gib}
	recent := lastPass{At: now.Add(-time.Hour), CacheBytes: 3 * gib}
	limit := 8 * gib
	for _, c := range []struct {
		name   string
		in     passInputs
		why    string
		target int64
	}{
		{"never ran", passInputs{Now: now, Limit: limit, Space: ok}, passDaily, limit},
		{"a day since", passInputs{Now: now, Last: lastPass{At: now.Add(-25 * time.Hour)}, Limit: limit, Estimate: gib, Space: ok}, passDaily, limit},
		{"the clock went back", passInputs{Now: now, Last: lastPass{At: now.Add(time.Hour)}, Limit: limit, Space: ok}, passDaily, limit},
		{"an hour since, under the limit", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 4 * gib, Space: ok}, "", limit},
		{"grown by a quarter of the limit, not more", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 5 * gib, Space: ok}, "", limit},
		{"grown by more than a quarter of the limit", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 5*gib + 1, Space: ok}, passSize, limit},
		{"left over the limit by the last pass, not grown since", passInputs{Now: now, Last: lastPass{At: now.Add(-time.Hour), CacheBytes: 12 * gib},
			Limit: limit, Estimate: 12 * gib, Space: ok}, "", limit},
		{"left over the limit, grown a little", passInputs{Now: now, Last: lastPass{At: now.Add(-time.Hour), CacheBytes: 12 * gib},
			Limit: limit, Estimate: 13 * gib, Space: ok}, "", limit},
		{"an unreadable volume is not low", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 4 * gib, SpaceErr: errors.New("x")}, "", limit},
		{"low: half the limit", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 5 * gib, Space: low}, passLow, limit / 2},
		{"low, but the cache is already under half", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 3 * gib, Space: low}, "", limit / 2},
		{"low, a low pass ran 20 minutes ago", passInputs{Now: now, Last: lastPass{At: now.Add(-20 * time.Minute), CacheBytes: 4 * gib, LowAt: now.Add(-20 * time.Minute), LowFree: 5 * gib},
			Limit: limit, Estimate: 5 * gib, Space: low}, "", limit / 2},
		{"low, a low pass ran 20 minutes ago and free space fell 1 GiB", passInputs{Now: now, Last: lastPass{At: now.Add(-20 * time.Minute), LowAt: now.Add(-20 * time.Minute), LowFree: 6*gib + 1},
			Limit: limit, Estimate: 5 * gib, Space: low}, passLow, limit / 2},
		{"low, the last low pass an hour ago", passInputs{Now: now, Last: lastPass{At: now.Add(-time.Hour), LowAt: now.Add(-time.Hour), LowFree: 5 * gib},
			Limit: limit, Estimate: 5 * gib, Space: low}, passLow, limit / 2},
		{"low and a day since: the daily pass to half", passInputs{Now: now, Last: lastPass{At: now.Add(-25 * time.Hour)}, Limit: limit, Estimate: gib, Space: low}, passDaily, limit / 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			why, target := passDue(c.in)
			if why != c.why || target != c.target {
				t.Fatalf("passDue = %q, %d; want %q, %d", why, target, c.why, c.target)
			}
		})
	}
}

// fakeVolume is a volume whose free space a test sets.
type fakeVolume struct {
	mu          sync.Mutex
	total, free int64
	err         error
}

func (v *fakeVolume) read(string) (osfile.Space, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return osfile.Space{Total: v.total, Free: v.free}, v.err
}

func (v *fakeVolume) set(free int64) {
	v.mu.Lock()
	v.free = free
	v.mu.Unlock()
}

// limitFixture is a pipeline over a home in a temporary directory, a fake volume and a limit of
// its own (JK_MAX_CACHE_SIZE_GB, in bytes here).
type limitFixture struct {
	t    *testing.T
	p    *Pipeline
	home string
	vol  *fakeVolume
	env  map[string]string
	old  time.Time
}

func newLimitFixture(t *testing.T, limit int64) *limitFixture {
	t.Helper()
	// A fixture's cache is of KiB: a limit under the tenth of a GiB a setting may give.
	was := minLimitGiB
	minLimitGiB = 0
	t.Cleanup(func() { minLimitGiB = was })
	f := &limitFixture{t: t, home: filepath.Join(t.TempDir(), "home"), vol: &fakeVolume{total: 500 * gb, free: 200 * gb},
		env: map[string]string{}, old: time.Now().Add(-3 * 24 * time.Hour)}
	if limit > 0 {
		f.env[MaxCacheSizeEnv] = fmt.Sprintf("%.12f", float64(limit)/float64(gib))
	}
	p, err := New(Config{Home: f.home, Packs: []string{}, VolumeSpace: f.vol.read,
		LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	f.p = p
	return f
}

// second is another daemon's pipeline on the fixture's home and volume.
func (f *limitFixture) second(t *testing.T) *Pipeline {
	t.Helper()
	p, err := New(Config{Home: f.home, Packs: []string{}, VolumeSpace: f.vol.read,
		LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	return p
}

func (f *limitFixture) age(path string, at time.Time) {
	f.t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		f.t.Fatal(err)
	}
}

// blob stores body and ages it.
func (f *limitFixture) blob(body string, at time.Time) cas.Digest {
	f.t.Helper()
	info, err := f.p.store.PutBytes([]byte(body))
	if err != nil {
		f.t.Fatal(err)
	}
	f.age(f.p.store.Path(info.Digest), at)
	return info.Digest
}

// record stores an action record of task naming one blob of body, used at.
func (f *limitFixture) record(task, body string, at time.Time) *action.Record {
	f.t.Helper()
	d := f.blob(body, at)
	k := action.Key(sha256.Sum256([]byte(task)))
	r, err := f.p.cache.StoreOutputs(context.Background(), action.Spec{Key: k, Task: task, Kind: "toy:compile"}, map[string]cas.Digest{"out": d}, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.age(f.p.cache.Local().RecordPath(r.Key), at)
	return r
}

func (f *limitFixture) hasRecord(r *action.Record) bool {
	_, err := os.Stat(f.p.cache.Local().RecordPath(r.Key))
	return err == nil
}

// goEntry stores a go command entry of body through the helper's index, used at.
func (f *limitFixture) goEntry(n int, body string, at time.Time) (cas.Digest, string) {
	f.t.Helper()
	srv, err := cacheprog.OpenWith(filepath.Join(f.home, "cache", "go"), f.p.store.Root())
	if err != nil {
		f.t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	aid := sha256.Sum256([]byte{byte(n), 'g'})
	if r := srv.Put(aid[:], sum[:], int64(len(body)), strings.NewReader(body)); r.Err != "" {
		f.t.Fatal(r.Err)
	}
	d := cas.Digest(sum)
	f.age(f.p.store.Path(d), at)
	var entry string
	_ = filepath.WalkDir(filepath.Join(f.home, "cache", "go", "index"), func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && strings.HasSuffix(p, fmt.Sprintf("%x", aid[:])) {
			entry = p
		}
		return nil
	})
	if entry == "" {
		f.t.Fatal("no index entry")
	}
	f.age(entry, at)
	return d, entry
}

// pkg lays a package file of body down from the store (a hard link where the file system
// allows, as builds do), used at.
func (f *limitFixture) pkg(body string, at time.Time) (cas.Digest, string) {
	f.t.Helper()
	d := f.blob(body, at)
	hx := d.String()
	dir := filepath.Join(f.home, "cache", "packages", hx[:2], hx)
	if _, err := f.p.store.Materialize(d, filepath.Join(dir, "x.jar"), cas.MaterializeOptions{Mode: cas.CloneLinkOrCopy}); err != nil {
		f.t.Fatal(err)
	}
	f.age(f.p.store.Path(d), at)
	f.age(dir, at)
	return d, dir
}

// planFile writes a planning file of size bytes, written at.
func (f *limitFixture) planFile(name string, size int, at time.Time) string {
	f.t.Helper()
	p := filepath.Join(f.home, "cache", "plan", name)
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(strings.Repeat("p", size)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.age(p, at)
	return p
}

// toolchainInstall lays a store install of size bytes down by hand (its marker, its tree, its
// use mark), last used at.
func (f *limitFixture) toolchainInstall(id string, size int, at time.Time) string {
	f.t.Helper()
	root := filepath.Join(f.home, "toolchains", "rt", id)
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	m, _ := json.Marshal(map[string]any{"kind": "rt", "identity": id, "version": id, "installedMs": at.UnixMilli()})
	os.WriteFile(filepath.Join(root, ".jk-toolchain.json"), m, 0o644)
	os.WriteFile(filepath.Join(root, "bin", "rt"), []byte(strings.Repeat("t", size)), 0o755)
	used := root + ".used"
	os.WriteFile(used, nil, 0o600)
	f.age(used, at)
	return root
}

// graphUser is a cache user standing for the graph service: graphs of a size each, taken least
// recently used first.
type graphUser struct {
	graphs []int64
	taken  int
	dir    string
}

func (g *graphUser) user() CacheUser {
	return CacheUser{Name: TierGraph, Evict: func(_ context.Context, need int64, _ time.Duration) (int, int64) {
		var n int
		var freed int64
		for g.taken < len(g.graphs) && freed < need {
			os.Remove(filepath.Join(g.dir, fmt.Sprint(g.taken)))
			freed += g.graphs[g.taken]
			g.taken++
			n++
		}
		return n, freed
	}}
}

func (g *graphUser) write(t *testing.T, home string) {
	g.dir = filepath.Join(home, "graph", "ws")
	os.MkdirAll(g.dir, 0o755)
	for i, b := range g.graphs {
		if err := os.WriteFile(filepath.Join(g.dir, fmt.Sprint(i)), []byte(strings.Repeat("g", int(b))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The limit takes the tiers in order (heavy outputs, action records, go entries, packages,
// planning files, git sources, graphs, toolchains), least recently used first in each, one victim at a time as
// the limit comes down, and never takes a toolchain this daemon holds or what the grace protects.
func TestTheLimitTakesTheTiersInOrder(t *testing.T) {
	const kib = 1024
	day := 24 * time.Hour
	now := time.Now()
	f := newLimitFixture(t, 1<<40)
	heavy := f.record("lib:heavy", strings.Repeat("H", 48*kib), now.Add(-2*time.Hour))
	oldR := f.record("lib:old", strings.Repeat("o", 40*kib), now.Add(-5*day))
	newR := f.record("lib:new", strings.Repeat("n", 40*kib), now.Add(-3*day))
	_, goOld := f.goEntry(1, strings.Repeat("G", 40*kib), now.Add(-4*day))
	_, goNew := f.goEntry(2, strings.Repeat("g", 40*kib), now.Add(-2*day))
	_, pkgDir := f.pkg(strings.Repeat("P", 40*kib), now.Add(-10*day))
	plan := f.planFile("ws", 40*kib, now.Add(-4*day))
	gitOld := f.gitTree("r1", 12*kib, now.Add(-9*day))
	gitNew := f.gitTree("r2", 12*kib, now.Add(-2*day))
	gitToday := f.gitTree("r3", kib, now.Add(-3*time.Hour))
	g := &graphUser{graphs: []int64{40 * kib}}
	g.write(t, f.home)
	f.p.AddCacheUser(g.user())
	tcOld := f.toolchainInstall("1.0.0", 40*kib, now.Add(-40*day))
	tcNew := f.toolchainInstall("2.0.0", 40*kib, now.Add(-2*day))
	tcHeld := f.toolchainInstall("3.0.0", 40*kib, now.Add(-50*day))
	f.p.useToolchain(tcHeld)
	fresh := f.record("lib:fresh", strings.Repeat("f", 40*kib), now.Add(-10*time.Minute))
	gone := func(p string) bool { _, err := os.Stat(p); return err != nil }
	victims := []struct {
		name string
		gone func() bool
	}{
		{"the heavy record, though used last", func() bool { return !f.hasRecord(heavy) }},
		{"the older record", func() bool { return !f.hasRecord(oldR) }},
		{"the newer record", func() bool { return !f.hasRecord(newR) }},
		{"the older go entry", func() bool { return gone(goOld) }},
		{"the newer go entry", func() bool { return gone(goNew) }},
		{"the package", func() bool { return gone(pkgDir) }},
		{"the planning file", func() bool { return gone(plan) }},
		{"the older git tree", func() bool { return gone(gitOld) }},
		{"the newer git tree", func() bool { return gone(gitNew) }},
		{"the graph", func() bool { return g.taken == 1 }},
		{"the older toolchain", func() bool { return gone(tcOld) }},
		{"the newer toolchain", func() bool { return gone(tcNew) }},
	}
	never := []struct {
		name string
		gone func() bool
	}{
		{"a toolchain this daemon holds", func() bool { return gone(tcHeld) }},
		{"a git tree used today", func() bool { return gone(gitToday) }},
		{"a record within the grace", func() bool { return !f.hasRecord(fresh) }},
	}
	pol := cachePolicy()
	pol.Heavy.Bytes = 44 * kib // the 32 MiB rule, scaled down
	for k := range len(victims) + 1 {
		usage, err := f.p.StorageUsage(context.Background(), protocol.StorageParams{})
		if err != nil {
			t.Fatal(err)
		}
		// Just under what the cache holds: one more victim must go (each is 12 KiB or more).
		f.env[MaxCacheSizeEnv] = fmt.Sprintf("%.12f", float64(usage.Cache.Bytes-10*kib)/float64(gib))
		rep, err := f.p.maintainWith(context.Background(), pol)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range victims {
			if want := i <= k && k < len(victims); v.gone() != want && !(k == len(victims) && v.gone()) {
				t.Fatalf("pass %d: %s gone %v, want %v (tiers %+v, cache %d of %d)", k, v.name, v.gone(), want, rep.Tiers, rep.CacheBytes, rep.Limit.Bytes)
			}
		}
		for _, v := range never {
			if v.gone() {
				t.Fatalf("pass %d: %s went", k, v.name)
			}
		}
		if k < len(victims) && rep.CacheBytes > rep.Limit.Bytes {
			t.Errorf("pass %d: the cache holds %d, over its limit %d", k, rep.CacheBytes, rep.Limit.Bytes)
		}
	}
}

// gitTree is a tree of repository key in the git store, last used at used.
func (f *limitFixture) gitTree(key string, size int, used time.Time) string {
	f.t.Helper()
	dir := filepath.Join(f.home, "cache", "git", "co", key, strings.Repeat("a", 40))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	for p, text := range map[string]string{filepath.Join(dir, "a.txt"): strings.Repeat("s", size), dir + ".complete": "{}", dir + ".used": ""} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := os.Chtimes(dir+".used", used, used); err != nil {
		f.t.Fatal(err)
	}
	return dir
}

// A git dependency's tree goes 30 days after its last use, whatever the limit, and not before;
// jk storage usage lists the git sources and what of them the limit could take now.
func TestGitSourcesUnusedForAMonthGo(t *testing.T) {
	f := newLimitFixture(t, 1<<40)
	now, day := time.Now(), 24*time.Hour
	old := f.gitTree("old", 5000, now.Add(-31*day))
	kept := f.gitTree("kept", 700, now.Add(-29*day))
	today := f.gitTree("today", 90, now.Add(-time.Hour))
	part := func() protocol.StoragePart {
		t.Helper()
		res, err := f.p.StorageUsage(context.Background(), protocol.StorageParams{})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range res.Parts {
			if p.Name == "cache/git" {
				return p
			}
		}
		t.Fatalf("no part for the git sources: %+v", res.Parts)
		return protocol.StoragePart{}
	}
	if p := part(); !p.Cache || p.What == "" || p.Bytes < 5790 || p.ReclaimableBytes != 5700 {
		t.Errorf("before the pass: %+v, want 5700 bytes reclaimable", p)
	}
	rep, err := f.p.Maintain(context.Background(), true)
	if err != nil || rep.GitSources != 1 || rep.FreedBytes < 5000 {
		t.Fatalf("the pass: %d git sources, %d bytes freed, %v", rep.GitSources, rep.FreedBytes, err)
	}
	for dir, want := range map[string]bool{old: false, kept: true, today: true} {
		if _, err := os.Stat(dir); (err == nil) != want {
			t.Errorf("%s there %v, want %v", dir, err == nil, want)
		}
	}
	if p := part(); p.ReclaimableBytes != 700 {
		t.Errorf("after the pass: %+v, want 700 bytes reclaimable", p)
	}
}

// The report's figures are a real walk of the home: each part's bytes, the cache's total (a
// package laid down as a hard link to its blob counted once), the limit and where it came from,
// the volume, and the last pass.
func TestStorageUsageIsTheTruth(t *testing.T) {
	f := newLimitFixture(t, 0)
	now := time.Now()
	f.record("lib:a", strings.Repeat("a", 5000), now.Add(-time.Hour))
	_, pkgDir := f.pkg(strings.Repeat("p", 7000), now)
	f.planFile("ws", 300, now)
	f.toolchainInstall("1.0.0", 900, now)
	os.MkdirAll(filepath.Join(f.home, "journal"), 0o755)
	os.WriteFile(filepath.Join(f.home, "journal", "run"), []byte(strings.Repeat("j", 1234)), 0o600)
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	res, err := f.p.StorageUsage(context.Background(), protocol.StorageParams{})
	if err != nil {
		t.Fatal(err)
	}
	// An independent walk: every regular file under the cache's parts, a file with two names
	// once.
	seen := map[string]bool{}
	var cache int64
	parts := map[string]int64{}
	for _, part := range []string{"cache", "graph", "toolchains", "own-writes"} {
		_ = filepath.WalkDir(filepath.Join(f.home, part), func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || filepath.Dir(p) == filepath.Join(f.home, "cache") {
				return nil // the cache's own record of its last pass is bookkeeping, in no part
			}
			fi, _ := d.Info()
			if id, ok := osfile.HardLinkID(fi); ok {
				key := fmt.Sprint(id)
				if seen[key] {
					return nil
				}
				seen[key] = true
			}
			cache += fi.Size()
			rel, _ := filepath.Rel(f.home, p)
			el := strings.Split(filepath.ToSlash(rel), "/")
			name := el[0]
			if el[0] == "cache" {
				name += "/" + el[1]
			}
			parts[name] += fi.Size()
			return nil
		})
	}
	if res.Cache.Bytes != cache {
		t.Errorf("the cache's total %d, a walk %d", res.Cache.Bytes, cache)
	}
	for _, p := range res.Parts {
		if p.Cache && p.Bytes != parts[p.Name] {
			t.Errorf("%s: %d, a walk %d", p.Name, p.Bytes, parts[p.Name])
		}
		if p.Name == "journal" && (p.Cache || p.Bytes != 1234) {
			t.Errorf("the journal: %+v (history: reported, not counted)", p)
		}
	}
	linked := false
	if fi, err := os.Stat(filepath.Join(pkgDir, "x.jar")); err == nil {
		_, linked = osfile.HardLinkID(fi)
	}
	if linked && parts["cache/packages"] != 0 {
		t.Errorf("a linked package counted twice: packages %d", parts["cache/packages"])
	}
	c := res.Cache
	if c.LimitSource != LimitFromVolume || c.LimitBytes != 500*gb/50 || c.VolumeBytes != 500*gb || c.FreeBytes != 200*gb || c.LowSpace {
		t.Errorf("account %+v", c)
	}
	if c.LastPass == nil || c.LastPass.Why != passAsked || c.LastPass.CacheBytes <= 0 {
		t.Errorf("last pass %+v", c.LastPass)
	}
}

// A low volume makes a pass due at once, to half the limit; after it, no other runs within the
// quiet unless free space fell further.
func TestLowSpacePrunesToHalfWithHysteresis(t *testing.T) {
	const kib = 1024
	now := time.Now()
	f := newLimitFixture(t, 400*kib)
	for i := range 8 {
		f.record(fmt.Sprintf("lib:r%d", i), strings.Repeat(string(rune('a'+i)), 40*kib), now.Add(-time.Duration(10+i)*time.Hour))
	}
	// A pass in calm: everything fits, the record is written.
	if rep, err := f.p.Maintain(context.Background(), false); err != nil || rep.Why != passDaily {
		t.Fatalf("first pass: %+v %v", rep, err)
	}
	f.vol.set(5 * gib) // under 10 GiB on a 500 GB disk
	rep, err := f.p.Maintain(context.Background(), false)
	if err != nil || rep.Why != passLow || rep.Target != 200*kib || rep.CacheBytes > 200*kib {
		t.Fatalf("low pass: why %q, target %d, cache %d, %v", rep.Why, rep.Target, rep.CacheBytes, err)
	}
	// More written (less than a quarter of the limit), still low: within the quiet, no pass.
	for i := range 2 {
		f.record(fmt.Sprintf("lib:s%d", i), strings.Repeat(string(rune('k'+i)), 40*kib), now.Add(-2*time.Hour))
	}
	if rep, _ := f.p.Maintain(context.Background(), false); rep.Ran {
		t.Fatalf("a pass within the quiet: %s", rep.Why)
	}
	// Free space fell by more than a GiB: a pass at once.
	f.vol.set(3*gib - 1)
	if rep, _ := f.p.Maintain(context.Background(), false); rep.Why != passLow {
		t.Fatalf("free space fell further, no pass: %+v", rep)
	}
	// jk cache clean on a low disk prunes to half the limit too.
	if rep, err := f.p.maintainWith(context.Background(), cachePolicy()); err != nil || rep.Target != 200*kib {
		t.Fatalf("an asked pass on a low disk: target %d, %v", rep.Target, err)
	}
	f.vol.set(100 * gb)
	if rep, err := f.p.maintainWith(context.Background(), cachePolicy()); err != nil || rep.Target != 400*kib {
		t.Fatalf("an asked pass with room: target %d, %v", rep.Target, err)
	}
}

// The low-space warning is given once per episode, and the episode is on disk: a daemon that
// starts inside it (jkd exits when idle) does not give it again. It is given again when free
// space falls a further GiB under the last warning, and when a new episode begins after room.
func TestTheLowSpaceWarningOncePerEpisode(t *testing.T) {
	f := newLimitFixture(t, 0)
	var other *Pipeline
	second := func() *Pipeline {
		if other == nil {
			other = f.second(t)
		}
		return other
	}
	steps := []struct {
		name string
		free int64
		p    func() *Pipeline
		warn bool
	}{
		{"room", 200 * gb, func() *Pipeline { return f.p }, false},
		{"low", 5 * gib, func() *Pipeline { return f.p }, true},
		{"still low, the same daemon", 5 * gib, func() *Pipeline { return f.p }, false},
		{"still low, a new daemon", 5*gib - 512<<20, second, false},
		{"a further GiB down", 4*gib - 1, second, true},
		{"room again", 100 * gb, second, false},
		{"a new episode, yet another daemon", 5 * gib, second, true},
	}
	for _, st := range steps {
		f.vol.set(st.free)
		d := st.p().spaceCheck()
		if (d != nil) != st.warn {
			t.Fatalf("%s: warning %+v, want one %v", st.name, d, st.warn)
		}
		if d != nil && (d.Severity != protocol.SeverityWarning || d.Code != CodeDiskLow || !strings.Contains(d.Message, "free")) {
			t.Fatalf("%s: %+v", st.name, d)
		}
	}
}

// A record of a warning given with a byte free silences every later one: what e2e's golden runs put
// in their home (quietDisk), so that their output does not depend on the machine's disk.
func TestAWarningAtNoRoomIsTheLast(t *testing.T) {
	f := newLimitFixture(t, 0)
	f.vol.set(3 << 30)
	path := f.p.lowEpisodePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"since":"2026-01-01T00:00:00Z","warnedFree":1}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := f.p.spaceCheck(); d != nil {
		t.Fatalf("warned again: %+v", d)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if d := f.p.spaceCheck(); d == nil {
		t.Fatal("no warning without the record")
	}
}

// The running estimate (the last pass's figure and what was stored since) makes a pass due once
// the cache grew by a quarter of the limit, not only once a day.
func TestTheEstimateTriggersAPass(t *testing.T) {
	const kib = 1024
	now := time.Now()
	f := newLimitFixture(t, 200*kib)
	if rep, err := f.p.Maintain(context.Background(), false); err != nil || !rep.Ran {
		t.Fatalf("first pass: %+v %v", rep, err)
	}
	f.record("lib:a", strings.Repeat("a", 40*kib), now.Add(-2*time.Hour))
	if rep, _ := f.p.Maintain(context.Background(), false); rep.Ran {
		t.Fatalf("a pass with the cache grown under a quarter of the limit: %s", rep.Why)
	}
	// The go command's helper stores another 20 KiB in a process of its own.
	cacheprog.RecordWritten(filepath.Join(f.home, "cache", "go"), 20*kib)
	rep, err := f.p.Maintain(context.Background(), false)
	if err != nil || rep.Why != passSize {
		t.Fatalf("grown by a quarter: %+v %v", rep, err)
	}
	if n, _ := cacheprog.Written(filepath.Join(f.home, "cache", "go")); n != 0 {
		t.Errorf("the helper's record outlived the pass that counted it: %d", n)
	}
	if rep, _ := f.p.Maintain(context.Background(), false); rep.Ran {
		t.Fatalf("a pass again right after: %s", rep.Why)
	}
}

// A pass that cannot take the cache under its limit (everything in it within the grace, here)
// says why, in the report and in jk cache usage, and the idle boundaries after it do not run one
// pass after another while the cache does not grow.
func TestAPassThatCannotMeetTheLimitSaysWhyAndIsNotRepeated(t *testing.T) {
	const kib = 1024
	now := time.Now()
	f := newLimitFixture(t, 100*kib)
	for i := range 6 {
		f.record(fmt.Sprintf("lib:fresh%d", i), strings.Repeat(string(rune('a'+i)), 40*kib), now.Add(-time.Minute))
	}
	rep, err := f.p.Maintain(context.Background(), false)
	if err != nil || !rep.Ran || rep.CacheBytes <= 100*kib || rep.Unmet == "" {
		t.Fatalf("first pass: ran %v, cache %d, unmet %q, %v", rep.Ran, rep.CacheBytes, rep.Unmet, err)
	}
	for range 3 {
		if rep, _ := f.p.Maintain(context.Background(), false); rep.Ran {
			t.Fatalf("an idle boundary ran another pass (%s) though the cache did not grow", rep.Why)
		}
	}
	u, err := f.p.StorageUsage(context.Background(), protocol.StorageParams{})
	if err != nil || u.Cache.LastPass == nil || u.Cache.LastPass.Unmet == "" {
		t.Fatalf("jk cache usage does not say the limit was not met: %+v %v", u.Cache.LastPass, err)
	}
}

// Large tiers outside the store (here graphs nothing may take) never make the store go under its
// share, a quarter of the target: the old records past it stay, and the pass says the limit was
// not met.
func TestTheStoreKeepsItsShareWhenOtherTiersAreLarge(t *testing.T) {
	const kib = 1024
	now := time.Now()
	f := newLimitFixture(t, 400*kib)
	var recs []*action.Record
	for i := range 6 {
		recs = append(recs, f.record(fmt.Sprintf("lib:r%d", i), strings.Repeat(string(rune('a'+i)), 30*kib), now.Add(-time.Duration(48+i)*time.Hour)))
	}
	g := &graphUser{graphs: []int64{1000 * kib}}
	g.write(t, f.home)
	f.p.AddCacheUser(CacheUser{Name: TierGraph, Evict: func(context.Context, int64, time.Duration) (int, int64) { return 0, 0 }})
	rep, err := f.p.Maintain(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	kept := 0
	for _, r := range recs {
		if f.hasRecord(r) {
			kept++
		}
	}
	if rep.Actions.FinalBytes < 60*kib || kept < 2 { // at most one record under its share
		t.Fatalf("the store went under its share (a quarter of 400 KiB): %d bytes, %d records kept", rep.Actions.FinalBytes, kept)
	}
	if kept == len(recs) {
		t.Fatal("the store kept everything: it was over its share")
	}
	if rep.Unmet == "" {
		t.Fatal("the pass did not say the limit was not met")
	}
}

// Nothing outside the home is ever deleted: a cache part that is a link out of the home is
// neither counted nor pruned, and said; a link inside a store is not followed.
func TestLinksOutOfTheHomeAreNeverFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	now := time.Now()
	old := now.Add(-90 * 24 * time.Hour)
	outside := t.TempDir()
	keep := func(rel string) string {
		p := filepath.Join(outside, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("not jk's"), 0o644)
		os.Chtimes(p, old, old)
		os.Chtimes(filepath.Dir(p), old, old)
		return p
	}
	for _, c := range []struct {
		name string
		link string // under the home
		to   string // under outside
		file string // a file under outside that must stay
	}{
		{"the packages store", "cache/packages", "pkgs", "pkgs/ab/" + strings.Repeat("ab", 32) + "/x.jar"},
		{"a package shard", "cache/packages/ab", "shard", "shard/" + strings.Repeat("ab", 32) + "/x.jar"},
		{"the planning files", "cache/plan", "plan", "plan/old-ws"},
		{"the toolchains", "toolchains", "tc", "tc/rt/1.0.0/bin/rt"},
		{"the graphs", "graph", "graph", "graph/ws/table.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newLimitFixture(t, 1)
			kept := keep(c.file)
			if c.name == "the toolchains" {
				m, _ := json.Marshal(map[string]any{"kind": "rt", "identity": "1.0.0", "version": "1.0.0", "installedMs": old.UnixMilli()})
				os.WriteFile(filepath.Join(outside, "tc/rt/1.0.0/.jk-toolchain.json"), m, 0o644)
			}
			link := filepath.Join(f.home, filepath.FromSlash(c.link))
			os.MkdirAll(filepath.Dir(link), 0o755)
			os.RemoveAll(link)
			if err := os.Symlink(filepath.Join(outside, c.to), link); err != nil {
				t.Fatal(err)
			}
			f.record("lib:a", strings.Repeat("a", 4000), old)
			rep, err := f.p.Maintain(context.Background(), true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(kept); err != nil {
				t.Fatalf("a file outside the home went: %v (report %+v)", err, rep)
			}
			res, _ := f.p.StorageUsage(context.Background(), protocol.StorageParams{})
			if strings.Count(c.link, "/") <= 1 && !strings.HasPrefix(c.link, "cache/packages/") {
				found := false
				for _, u := range res.Cache.Unmanaged {
					found = found || u == c.link
				}
				if !found {
					t.Errorf("the link %s is not said: %v", c.link, res.Cache.Unmanaged)
				}
			}
		})
	}
	// The store itself a link out of the home: the pass refuses, deleting nothing there.
	f := newLimitFixture(t, 1)
	f.record("lib:a", strings.Repeat("a", 4000), old)
	cas := filepath.Join(f.home, "cache", "cas")
	moved := filepath.Join(outside, "cas")
	if err := os.Rename(cas, moved); err != nil {
		t.Fatal(err)
	}
	os.Symlink(moved, cas)
	before, _ := treeSize(moved)
	if _, err := f.p.Maintain(context.Background(), true); err == nil {
		t.Error("a pass over a store outside the home did not say so")
	}
	if after, _ := treeSize(moved); after != before {
		t.Errorf("the store outside the home changed: %d -> %d bytes", before, after)
	}
}

// A toolchain download is refused only when it would not fit: four times its archive (the
// archive and its tree) and 256 MiB; a low disk with room for it proceeds (the low-space warning
// asks for room). The refusal says what it needs, what is free, and the remedy.
func TestRoomForADownload(t *testing.T) {
	f := newLimitFixture(t, 0)
	f.vol.total = 1000 * gb
	for _, c := range []struct {
		name string
		free int64
		size int64
		ok   bool
	}{
		{"plenty of room", 200 * gb, 200 << 20, true},
		{"a 200 MB JDK on a low 1 TB disk with 9.9 GiB free", 99 * gib / 10, 200 << 20, true},
		{"unknown size", 1 << 20, 0, true},
		{"just room", 4*(200<<20) + 256<<20, 200 << 20, true},
		{"one byte short", 4*(200<<20) + 256<<20 - 1, 200 << 20, false},
		{"no room", 500 << 20, 200 << 20, false},
	} {
		f.vol.set(c.free)
		err := f.p.roomFor(c.size, "rt 1.0.0")
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
		if err != nil && (!strings.Contains(err.Error(), "free") || !strings.Contains(err.Error(), "needs about") || !strings.Contains(err.Error(), "jk cache clean")) {
			t.Errorf("%s: the refusal does not say what it needs, what is free and the remedy: %v", c.name, err)
		}
	}
}

// What a job pays for the volume check at its start: one statfs and a lock.
func BenchmarkSpaceCheck(b *testing.B) {
	p, err := New(Config{Home: b.TempDir(), Packs: []string{}})
	if err != nil {
		b.Fatal(err)
	}
	defer p.Close(context.Background())
	for b.Loop() {
		_ = p.spaceCheck()
	}
}

// A toolchain a job uses is stamped as used through whichever path handed its home on (a
// binding, a pack host's runtime, a token resolved to the store), so a toolchain installed long
// ago and used every day is never aged out by the next daemon's first pass; one nothing used is.
func TestAToolchainInUseIsNotAgedOut(t *testing.T) {
	for _, c := range []struct {
		name string
		use  func(p *Pipeline, home string)
		kept bool
	}{
		{"unused", func(*Pipeline, string) {}, false},
		{"bound to a job or a host (the binder, the pack's own select, a host's runtime)", func(p *Pipeline, home string) {
			p.mu.Lock()
			p.homes["toolchain:rt:1.0.0"] = home
			p.mu.Unlock()
			if err := p.handOut(home); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a token resolved to the store", func(p *Pipeline, home string) {
			if got, err := p.resolveToolchain(context.Background(), "toolchain:rt:1.0.0"); err != nil || got != home {
				t.Fatalf("resolve: %q %v", got, err)
			}
		}, true},
		{"a shell's cached activation", func(p *Pipeline, home string) {
			toolchain.TouchHomes(filepath.Join(p.cfg.Home, "toolchains"), []string{home}, time.Now())
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newLimitFixture(t, 0)
			home := f.toolchainInstall("1.0.0", 1000, time.Now().Add(-61*24*time.Hour))
			// The day's use, in a daemon that then exits.
			a := f.second(t)
			c.use(a, home)
			a.Close(context.Background())
			// The next daemon's first pass.
			if _, err := f.p.Maintain(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(home); (err == nil) != c.kept {
				t.Fatalf("kept %v, want %v", err == nil, c.kept)
			}
		})
	}
}

// A toolchain one jkd holds is removed by no other jkd on the same home, by the age rule or the
// limit, however old its stamp; once the holder exits it can go. One used within the grace is
// never taken by the limit.
func TestAToolchainAnotherDaemonHoldsIsNeverRemoved(t *testing.T) {
	f := newLimitFixture(t, 1)
	old := time.Now().Add(-90 * 24 * time.Hour)
	home := f.toolchainInstall("1.0.0", 1000, old)
	fresh := f.toolchainInstall("2.0.0", 1000, time.Now().Add(-10*time.Minute))
	a := f.second(t)
	a.useToolchain(home)
	f.age(home+".used", old) // a holder that has run for months
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal("a toolchain another daemon holds was removed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("a toolchain used within the grace was taken by the limit")
	}
	a.Close(context.Background())
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal("the holder's exit did not stamp the use it made: removed at once")
	}
	f.age(home+".used", old)
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err == nil {
		t.Fatal("let go and unused, it was not removed")
	}
}

// The planning files written within the grace are never taken by the limit.
func TestThePlanningTierSparesTheGrace(t *testing.T) {
	f := newLimitFixture(t, 1)
	recent := f.planFile("recent", 4000, time.Now().Add(-10*time.Minute))
	old := f.planFile("old", 4000, time.Now().Add(-2*time.Hour))
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error("a planning file written within the grace went")
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("an older planning file stayed over the limit")
	}
}

// A blob a graph marks as its own and an action record also names survives the graph's eviction;
// one only the graph named goes with it.
func TestAGraphsEvictionSparesABlobARecordNames(t *testing.T) {
	f := newLimitFixture(t, 1)
	old := time.Now().Add(-3 * time.Hour)
	shared := f.record("lib:shared", "a fragment and an output alike", time.Now().Add(-10*time.Minute))
	only := f.blob("a fragment only the graph names", old)
	mark := func(d cas.Digest) string {
		h := d.String()
		p := filepath.Join(f.home, "graph", "owned", h[:2], h[2:])
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, nil, 0o600)
		return p
	}
	sd := shared.Outputs["out"].Blob
	f.age(f.p.store.Path(sd), old)
	marks := []string{mark(sd), mark(only)}
	g := &graphUser{graphs: []int64{4000}}
	g.write(t, f.home)
	f.p.AddCacheUser(CacheUser{Name: TierGraph, Evict: func(ctx context.Context, need int64, grace time.Duration) (int, int64) {
		n, b := g.user().Evict(ctx, need, grace)
		for _, m := range marks { // the graphs that went drop their marks (graphsvc, StoreSwept)
			os.Remove(m)
		}
		return n, b
	}})
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if g.taken != 1 {
		t.Fatal("the graph was not evicted")
	}
	if !f.hasRecord(shared) || !f.p.store.Has(sd) {
		t.Error("a blob an action record names went with the graph")
	}
	if f.p.store.Has(only) {
		t.Error("a blob only the graph named stayed")
	}
}

// A package a job of this daemon checked within the grace is not taken by the limit, though its
// mark on disk (written only every so often) is older: the removal looks again just before.
func TestAPackageInUseIsNotTaken(t *testing.T) {
	f := newLimitFixture(t, 1)
	old := time.Now().Add(-3 * time.Hour)
	_, inUse := f.pkg(strings.Repeat("u", 4000), old)
	_, unused := f.pkg(strings.Repeat("n", 4000), old)
	f.p.pkgChecked.Store(filepath.Join(inUse, "x.jar"), time.Now())
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inUse); err != nil {
		t.Error("a package a job checked just now went")
	}
	if _, err := os.Stat(unused); err == nil {
		t.Error("an unused package stayed over the limit")
	}
}

// A hold another jk's removal kept from being taken (its claim outlasted the wait) is not
// remembered as held: the next use takes it, and from then on no other jkd removes the install.
func TestAHoldNotTakenIsTakenAtTheNextUse(t *testing.T) {
	f := newLimitFixture(t, 1)
	old := time.Now().Add(-90 * 24 * time.Hour)
	home := f.toolchainInstall("1.0.0", 1000, old)
	a := f.second(t)
	inst, err := a.tools.InstallAt(home)
	if err != nil {
		t.Fatal(err)
	}
	unclaim, ok := f.p.tools.Claim(inst) // another jk's removal, deciding
	if !ok {
		t.Fatal("no claim")
	}
	if err := a.useToolchain(home); err != nil {
		t.Fatalf("an install still there: %v", err)
	}
	unclaim()
	if err := a.useToolchain(home); err != nil {
		t.Fatal(err)
	}
	f.age(home+".used", old)
	if _, err := f.p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal("the toolchain a daemon uses was removed: its first hold failed and the second was never taken")
	}
}

// A home a daemon remembers whose install another jk removed is not handed out: the memo goes,
// the resolve says what happened, and once the toolchain is installed again it resolves to it,
// held.
func TestAGoneInstallIsResolvedAnew(t *testing.T) {
	f := newLimitFixture(t, 0)
	const token = "toolchain:rt:1.0.0"
	home := f.toolchainInstall("1.0.0", 1000, time.Now())
	a := f.second(t)
	a.mu.Lock()
	a.homes[token] = home // bound by an earlier job, or read back from the bindings file
	a.mu.Unlock()
	if err := os.RemoveAll(home); err != nil { // another jk's removal
		t.Fatal(err)
	}
	if got, err := a.resolveToolchain(context.Background(), token); err == nil {
		t.Fatalf("resolved to %q, whose install is gone", got)
	}
	a.mu.Lock()
	_, kept := a.homes[token]
	a.mu.Unlock()
	if kept {
		t.Fatal("the gone home is still remembered")
	}
	home = f.toolchainInstall("1.0.0", 1000, time.Now()) // installed again
	if got, err := a.resolveToolchain(context.Background(), token); err != nil || got != home {
		t.Fatalf("resolve after the install: %q %v", got, err)
	}
	if _, ok := f.p.tools.Claim(mustInstallAt(t, f.p, home)); ok {
		t.Fatal("the install it resolved to is not held")
	}
}

func mustInstallAt(t *testing.T, p *Pipeline, home string) toolchain.Installed {
	t.Helper()
	inst, err := p.tools.InstallAt(home)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

// A home recorded under p.mu is held after p.mu is let go, and no reader hands it out before the
// hold is known good: a resolve that finds the recorded home waits for the hold the recorder is
// taking (here, kept waiting by another jk's removal), and p.mu is free all the while.
func TestAHomeIsHandedOutOnlyOnceHeld(t *testing.T) {
	f := newLimitFixture(t, 0)
	const token = "toolchain:rt:1.0.0"
	home := f.toolchainInstall("1.0.0", 1000, time.Now())
	a := f.second(t)
	unclaim, ok := f.p.tools.Claim(mustInstallAt(t, a, home))
	if !ok {
		t.Fatal("no claim")
	}
	recorded := make(chan struct{})
	var wg sync.WaitGroup
	var recErr, resErr error
	var got string
	var gotHeld bool
	wg.Add(2)
	go func() { // the binder's order: record under p.mu, hold after
		defer wg.Done()
		a.mu.Lock()
		a.homes[token] = home
		a.mu.Unlock()
		close(recorded)
		recErr = a.handOut(home)
	}()
	<-recorded
	done := make(chan struct{})
	go func() {
		defer wg.Done()
		defer close(done)
		got, resErr = a.resolveToolchain(context.Background(), token)
		a.holdMu.Lock()
		_, gotHeld = a.holds[filepath.Clean(home)]
		a.holdMu.Unlock()
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("a resolve handed the home out before its hold was taken")
	default:
	}
	if !a.mu.TryLock() {
		t.Fatal("p.mu is held while a hold waits")
	}
	a.mu.Unlock()
	unclaim()
	wg.Wait()
	if recErr != nil || resErr != nil || got != home {
		t.Fatalf("record %v, resolve %q %v", recErr, got, resErr)
	}
	if !gotHeld {
		t.Fatal("the resolve returned before the home was held")
	}
	if _, ok := f.p.tools.Claim(mustInstallAt(t, a, home)); ok {
		t.Fatal("the install handed out is not held")
	}
}

// The sweep that follows a graph's eviction keeps the grace and every other user's blobs: old
// action records, a go command entry and a laid-down package stay with their blobs; a blob only
// the evicted graph named goes; a blob nobody names but written within the grace stays. Nothing
// is counted twice.
func TestTheSweepAfterAGraphKeepsTheGrace(t *testing.T) {
	f := newLimitFixture(t, 40_000)
	old := time.Now().Add(-3 * time.Hour)
	rec := f.record("lib:old", "an old output", old)
	goBlob, goIdx := f.goEntry(1, "an old go entry", old)
	pkgBlob, pkgDir := f.pkg("an old package", old)
	only := f.blob("a fragment only the graph names", old)
	fresh := f.blob("a blob nobody names, just written", time.Now())
	h := only.String()
	mark := filepath.Join(f.home, "graph", "owned", h[:2], h[2:])
	os.MkdirAll(filepath.Dir(mark), 0o700)
	os.WriteFile(mark, nil, 0o600)
	g := &graphUser{graphs: []int64{60_000}}
	g.write(t, f.home)
	f.p.AddCacheUser(CacheUser{Name: TierGraph, Evict: func(ctx context.Context, need int64, grace time.Duration) (int, int64) {
		n, b := g.user().Evict(ctx, need, grace)
		os.Remove(mark)
		return n, b
	}})
	rep, err := f.p.Maintain(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if g.taken != 1 {
		t.Fatalf("the graph was not evicted: %+v", rep)
	}
	if !f.hasRecord(rec) || !f.p.store.Has(rec.Outputs["out"].Blob) {
		t.Error("an old action record or its blob went")
	}
	if _, err := os.Stat(goIdx); err != nil || !f.p.store.Has(goBlob) {
		t.Error("an old go entry or its blob went")
	}
	if _, err := os.Stat(pkgDir); err != nil || !f.p.store.Has(pkgBlob) {
		t.Error("an old package or its blob went")
	}
	if f.p.store.Has(only) {
		t.Error("a blob only the evicted graph named stayed")
	}
	if !f.p.store.Has(fresh) {
		t.Error("a blob written within the grace went")
	}
	if rep.GoTrimmed != 0 || rep.Packages != 0 {
		t.Errorf("windows counted %d go entries and %d packages, none past theirs", rep.GoTrimmed, rep.Packages)
	}
}

// The limit never takes a toolchain whose use stamp is within a day and the grace: the stamp is
// written at most once a day, so it may stand for a use a moment ago (a shell's activation holds
// nothing). An older one goes; what the young one keeps over the limit is said.
func TestTheLimitSparesAToolchainUsedToday(t *testing.T) {
	f := newLimitFixture(t, 1)
	today := f.toolchainInstall("1.0.0", 1000, time.Now().Add(-20*time.Hour))
	older := f.toolchainInstall("2.0.0", 1000, time.Now().Add(-26*time.Hour))
	rep, err := f.p.Maintain(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(today); err != nil {
		t.Error("a toolchain stamped within the day was taken for size")
	}
	if _, err := os.Stat(older); err == nil {
		t.Error("a toolchain stamped more than a day and the grace ago stayed over the limit")
	}
	if rep.Unmet == "" {
		t.Error("the pass did not say why it left the cache over its limit")
	}
}

// jk toolchain uninstall asked of a daemon removes an install that daemon's own jobs hold, and
// refuses, saying why, one another running jk holds.
func TestUninstallRefusesAnotherJksHold(t *testing.T) {
	f := newLimitFixture(t, 0)
	if err := f.p.tools.Register(toolchain.Descriptor{Kind: "rt"}); err != nil {
		t.Fatal(err)
	}
	mine := f.toolchainInstall("1.0.0", 100, time.Now())
	theirs := f.toolchainInstall("2.0.0", 100, time.Now())
	if err := f.p.useToolchain(mine); err != nil {
		t.Fatal(err)
	}
	other := f.second(t)
	if err := other.useToolchain(theirs); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.toolchainUninstall(context.Background(), protocol.ToolchainsParams{Kind: "rt", Request: "1.0.0"}); err != nil {
		t.Fatalf("uninstall of its own daemon's install: %v", err)
	}
	if _, err := os.Stat(mine); err == nil {
		t.Error("its own daemon's install stayed")
	}
	_, err := f.p.toolchainUninstall(context.Background(), protocol.ToolchainsParams{Kind: "rt", Request: "2.0.0"})
	if err == nil || !strings.Contains(err.Error(), "another running jk") {
		t.Errorf("uninstall of another jk's held install: %v", err)
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Error("another jk's held install was removed")
	}
}
