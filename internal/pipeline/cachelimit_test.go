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
	"jumpkick.build/jk/protocol"
)

const (
	gb  = int64(1_000_000_000) // a disk's gigabyte, as it is sold
	gib = int64(1 << 30)
)

// The default limit is 2% of the volume within 4 and 16 GiB; JK_MAX_CACHE_SIZE_GB over [cache]
// max-size-gb over the default; a value that is not a positive number is ignored and said.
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
		{"an hour since, under the limit", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 7 * gib, Space: ok}, "", limit},
		{"over the limit, not by a quarter", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 10 * gib, Space: ok}, "", limit},
		{"over the limit by a quarter", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 10*gib + 1, Space: ok}, passSize, limit},
		{"an unreadable volume is not low", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 7 * gib, SpaceErr: errors.New("x")}, "", limit},
		{"low: half the limit", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 5 * gib, Space: low}, passLow, limit / 2},
		{"low, but the cache is already under half", passInputs{Now: now, Last: recent, Limit: limit, Estimate: 3 * gib, Space: low}, "", limit / 2},
		{"low, a low pass ran 20 minutes ago", passInputs{Now: now, Last: lastPass{At: now.Add(-20 * time.Minute), LowAt: now.Add(-20 * time.Minute), LowFree: 5 * gib},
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
// planning files, graphs, toolchains), least recently used first in each, one victim at a time as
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
	g := &graphUser{graphs: []int64{40 * kib}}
	g.write(t, f.home)
	f.p.AddCacheUser(g.user())
	tcOld := f.toolchainInstall("1.0.0", 40*kib, now.Add(-40*day))
	tcNew := f.toolchainInstall("2.0.0", 40*kib, now.Add(-2*day))
	tcHeld := f.toolchainInstall("3.0.0", 40*kib, now.Add(-50*day))
	f.p.holdToolchain(tcHeld)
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
		{"the graph", func() bool { return g.taken == 1 }},
		{"the older toolchain", func() bool { return gone(tcOld) }},
		{"the newer toolchain", func() bool { return gone(tcNew) }},
	}
	never := []struct {
		name string
		gone func() bool
	}{
		{"a toolchain this daemon holds", func() bool { return gone(tcHeld) }},
		{"a record within the grace", func() bool { return !f.hasRecord(fresh) }},
	}
	pol := cachePolicy()
	pol.Heavy.Bytes = 44 * kib // the 32 MiB rule, scaled down
	for k := range len(victims) + 1 {
		usage, err := f.p.StorageUsage(context.Background(), protocol.StorageParams{})
		if err != nil {
			t.Fatal(err)
		}
		// Just under what the cache holds: one more victim must go (each is 40 KiB or more).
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
// quiet unless free space fell further. The job warning is given once per episode.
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
	if d := f.p.spaceCheck(); d != nil {
		t.Fatalf("a warning with room on the disk: %+v", d)
	}
	f.vol.set(5 * gib) // under 10 GiB on a 500 GB disk
	if d := f.p.spaceCheck(); d == nil || d.Severity != protocol.SeverityWarning || d.Code != CodeDiskLow {
		t.Fatalf("no warning on a low disk: %+v", d)
	}
	if d := f.p.spaceCheck(); d != nil {
		t.Fatal("the warning was given twice in one episode")
	}
	rep, err := f.p.Maintain(context.Background(), false)
	if err != nil || rep.Why != passLow || rep.Target != 200*kib || rep.CacheBytes > 200*kib {
		t.Fatalf("low pass: why %q, target %d, cache %d, %v", rep.Why, rep.Target, rep.CacheBytes, err)
	}
	// More written, still low: within the quiet, no pass.
	for i := range 4 {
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
	// Room again: the episode ends, and the next low one warns again.
	f.vol.set(100 * gb)
	if d := f.p.spaceCheck(); d != nil {
		t.Fatal("a warning with room")
	}
	f.vol.set(gib)
	if d := f.p.spaceCheck(); d == nil {
		t.Fatal("no warning in a new episode")
	}
}

// The running estimate (the last pass's figure and what was stored since) makes a pass due once
// it passes the limit by a quarter, not only once a day.
func TestTheEstimateTriggersAPass(t *testing.T) {
	const kib = 1024
	now := time.Now()
	f := newLimitFixture(t, 200*kib)
	if rep, err := f.p.Maintain(context.Background(), false); err != nil || !rep.Ran {
		t.Fatalf("first pass: %+v %v", rep, err)
	}
	f.record("lib:a", strings.Repeat("a", 200*kib), now.Add(-2*time.Hour))
	if rep, _ := f.p.Maintain(context.Background(), false); rep.Ran {
		t.Fatalf("a pass with the estimate at the limit: %s", rep.Why)
	}
	// The go command's helper stores another 60 KiB in a process of its own.
	cacheprog.RecordWritten(filepath.Join(f.home, "cache", "go"), 60*kib)
	rep, err := f.p.Maintain(context.Background(), false)
	if err != nil || rep.Why != passSize {
		t.Fatalf("over by a quarter: %+v %v", rep, err)
	}
	if n, _ := cacheprog.Written(filepath.Join(f.home, "cache", "go")); n != 0 {
		t.Errorf("the helper's record outlived the pass that counted it: %d", n)
	}
	if rep, _ := f.p.Maintain(context.Background(), false); rep.Ran {
		t.Fatalf("a pass again right after: %s", rep.Why)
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

// A toolchain download that would leave the disk low is refused, saying why; one of unknown
// size is not.
func TestRoomForADownload(t *testing.T) {
	f := newLimitFixture(t, 0)
	for _, c := range []struct {
		name string
		free int64
		size int64
		ok   bool
	}{
		{"plenty of room", 200 * gb, 200 << 20, true},
		{"unknown size", 10*gib + 1, 0, true},
		{"it would cross the low line", 10*gib + 400<<20, 200 << 20, false},
		{"already low", 5 * gib, 1 << 20, false},
	} {
		f.vol.set(c.free)
		err := f.p.roomFor(c.size, "rt 1.0.0")
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "free") {
			t.Errorf("%s: the refusal does not say why: %v", c.name, err)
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
