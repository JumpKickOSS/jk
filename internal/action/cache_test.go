package action

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/fstamp"
)

var ctx = context.Background()

type fixture struct {
	t     *testing.T
	dir   string
	store *cas.Store
	cache *Cache
	logs  []string
	mu    sync.Mutex
}

func newFixture(t *testing.T, opts ...Option) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir()}
	var err error
	f.store, err = cas.Open(filepath.Join(f.dir, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	opts = append([]Option{WithLogger(f.logf)}, opts...)
	f.cache, err = New(filepath.Join(f.dir, "actions"), f.store, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) logf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
}

func (f *fixture) spec(task string, salt ...string) Spec {
	b := NewKey("java:compile").Task(task).Producer("jk/test").Toolchain(jdk25).Value("salt", strings.Join(salt, ","))
	return mustBuild(f.t, b)
}

// tree writes files (relative path to content) under dir.
func (f *fixture) tree(dir string, files map[string]string) string {
	f.t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	return dir
}

// storeTree stores every file under dir as the outputs of spec's action (StoreFiles).
func storeTree(ctx context.Context, c *Cache, spec Spec, dir string) (*Record, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err == nil && de.Type().IsRegular() {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return c.StoreFiles(ctx, spec, dir, filesAt(files...))
}

// restoreInto lays r's outputs down under dir (RestoreMapped).
func restoreInto(ctx context.Context, c *Cache, r *Record, dir string) (bool, error) {
	return c.RestoreMapped(ctx, r, placeUnder(dir))
}

// placeUnder places every output under dir by its record name.
func placeUnder(dir string) func(rel string) string {
	return func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
}

func listTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			b, _ := os.ReadFile(p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

func sameTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := listTree(t, dir)
	if len(got) != len(want) {
		t.Fatalf("tree holds %v, want %v", keysOf(got), keysOf(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func keysOf(m map[string]string) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func TestStoreThenLookupThenRestoreRoundTrip(t *testing.T) {
	f := newFixture(t)
	files := map[string]string{"com/x/A.class": "A", "com/x/B.class": "B", ".hidden": "dot files are outputs"}
	out := f.tree(filepath.Join(f.dir, "out"), files)
	spec := f.spec("compile-main@1")
	spec.Said = []string{"note: something"}
	spec.Wall = 42
	stored, err := storeTree(ctx, f.cache, spec, out)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Writes != WritesOutputs || stored.Host != HostPlatform() || stored.Kind != "java:compile" || stored.Toolchains[0] != jdk25 {
		t.Fatalf("record header %+v", stored)
	}
	if stored.Derived[RoleContent] == "" || stored.Derived[RolePayload] != "" {
		t.Fatalf("derived %v", stored.Derived)
	}
	r, err := f.cache.Lookup(ctx, spec.Key, Want{})
	if err != nil || r == nil {
		t.Fatalf("Lookup = %v, %v", r, err)
	}
	if len(r.Said) != 1 || r.Wall != 42 || r.Inputs["value:salt"] != "" && r.Inputs["value:salt"] != spec.Inputs["value:salt"] {
		t.Fatalf("record %+v", r)
	}
	last, err := f.cache.LastFor(ctx, "compile-main@1")
	if err != nil || last == nil || last.Key != spec.Key {
		t.Fatalf("LastFor = %v, %v", last, err)
	}
	dst := filepath.Join(f.dir, "restored")
	ok, err := restoreInto(ctx, f.cache, r, dst)
	if err != nil || !ok {
		t.Fatalf("restore = %v, %v", ok, err)
	}
	sameTree(t, dst, files)
}

func TestAnActionThatProducedNothingIsNotRecordedButAVerdictIs(t *testing.T) {
	f := newFixture(t)
	spec := f.spec("compile-main@1")
	if _, err := f.cache.StoreFiles(ctx, spec, f.dir, nil); !errors.Is(err, ErrNoOutputs) {
		t.Fatalf("StoreFiles of none: %v, want ErrNoOutputs", err)
	}
	if _, err := f.cache.StoreMixed(ctx, spec, nil, nil); !errors.Is(err, ErrNoOutputs) {
		t.Fatalf("StoreMixed of none: %v, want ErrNoOutputs", err)
	}
	if r, _ := f.cache.Lookup(ctx, spec.Key, Want{}); r != nil {
		t.Fatal("no outputs became a hit")
	}
	v, err := f.cache.StoreVerdict(ctx, spec)
	if err != nil || v.Writes != WritesVerdict {
		t.Fatalf("StoreVerdict = %v, %v", v, err)
	}
	r, _ := f.cache.Lookup(ctx, spec.Key, Want{})
	if r == nil || len(r.Outputs) != 0 {
		t.Fatalf("verdict lookup %v", r)
	}
	if _, ok := f.cache.Restorable(ctx, spec.Key, Want{}); !ok {
		t.Fatal("a verdict names no blob and is always restorable")
	}
}

func TestAWideTreeFansOutAndRestoresEveryOutput(t *testing.T) {
	f := newFixture(t)
	files := map[string]string{}
	for i := 0; i < 700; i++ {
		files[fmt.Sprintf("p%d/C%d.class", i%13, i)] = fmt.Sprintf("class %d", i)
	}
	out := f.tree(filepath.Join(f.dir, "out"), files)
	spec := f.spec("wide@1")
	if _, err := storeTree(ctx, f.cache, spec, out); err != nil {
		t.Fatal(err)
	}
	r, _ := f.cache.Lookup(ctx, spec.Key, Want{})
	dst := filepath.Join(f.dir, "dst")
	if ok, err := restoreInto(ctx, f.cache, r, dst); !ok || err != nil {
		t.Fatalf("restore %v %v", ok, err)
	}
	sameTree(t, dst, files)
}

func TestRestoringAnIdenticalOutputLeavesItsMtimeUntouched(t *testing.T) {
	f := newFixture(t)
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"app.jar": "jar bytes", "same-size.txt": "aaaa"})
	r, _ := storeTree(ctx, f.cache, f.spec("t@1"), out)
	dst := f.tree(filepath.Join(f.dir, "dst"), map[string]string{"app.jar": "jar bytes", "same-size.txt": "bbbb"})
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for _, n := range []string{"app.jar", "same-size.txt"} {
		os.Chtimes(filepath.Join(dst, n), old, old)
	}
	if ok, err := restoreInto(ctx, f.cache, r, dst); !ok || err != nil {
		t.Fatal(ok, err)
	}
	fi, _ := os.Stat(filepath.Join(dst, "app.jar"))
	if !fi.ModTime().Equal(old) {
		t.Fatal("a byte-identical output was rewritten")
	}
	sameTree(t, dst, map[string]string{"app.jar": "jar bytes", "same-size.txt": "aaaa"})
}

func TestTheExecutableBitRidesTheRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no POSIX execute bit")
	}
	f := newFixture(t)
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"bin/tool": "#!/bin/sh", "lib/data": "d"})
	os.Chmod(filepath.Join(out, "bin/tool"), 0o755)
	r, _ := storeTree(ctx, f.cache, f.spec("t@1"), out)
	if !r.IsExec("bin/tool") || r.IsExec("lib/data") {
		t.Fatalf("exec %v", r.Exec)
	}
	dst := filepath.Join(f.dir, "dst")
	f.tree(dst, map[string]string{"bin/tool": "#!/bin/sh", "lib/data": "d"}) // identical, the bit on the wrong one
	os.Chmod(filepath.Join(dst, "lib/data"), 0o755)
	restoreInto(ctx, f.cache, r, dst)
	fi, _ := os.Stat(filepath.Join(dst, "bin/tool"))
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatal("the bit was not restored")
	}
	fi, _ = os.Stat(filepath.Join(dst, "lib/data"))
	if fi.Mode().Perm()&0o111 != 0 {
		t.Fatal("a plain file came back executable")
	}
}

func TestARestoredOutputRewrittenInPlaceNeverReachesTheBlob(t *testing.T) {
	f := newFixture(t)
	big := strings.Repeat("x", cas.CloneMinBytes+10)
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"small": "s", "big": big})
	r, _ := storeTree(ctx, f.cache, f.spec("t@1"), out)
	dst := filepath.Join(f.dir, "dst")
	restoreInto(ctx, f.cache, r, dst)
	for _, n := range []string{"small", "big"} {
		a, _ := os.Stat(filepath.Join(dst, n))
		b, _ := os.Stat(f.store.Path(r.Outputs[n].Blob))
		if os.SameFile(a, b) {
			t.Fatalf("%s shares the blob's inode", n)
		}
		os.WriteFile(filepath.Join(dst, n), []byte("rewritten"), 0o644)
		if err := f.store.Verify(r.Outputs[n].Blob); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
	}
}

func TestACorruptBlobFailsTheRestoreAndIsDropped(t *testing.T) {
	f := newFixture(t)
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"A": "aaaa", "B": "bbbb"})
	r, _ := storeTree(ctx, f.cache, f.spec("t@1"), out)
	p := f.store.Path(r.Outputs["B"].Blob)
	os.Chmod(p, 0o600)
	os.WriteFile(p, []byte("evil"), 0o600)
	dst := f.tree(filepath.Join(f.dir, "dst"), map[string]string{"keep.me": "k"})
	ok, err := restoreInto(ctx, f.cache, r, dst)
	if ok || err != nil {
		t.Fatalf("restore = %v, %v; want a miss", ok, err)
	}
	if f.store.Has(r.Outputs["B"].Blob) {
		t.Fatal("the corrupt blob was kept")
	}
	sameTree(t, dst, map[string]string{"keep.me": "k"})
	if _, ok := f.cache.Restorable(ctx, r.Key, Want{}); ok {
		t.Fatal("a record whose blob was dropped is restorable")
	}
}

func TestARecordWhosePayloadWasPrunedIsAMissAndAnExtraStoreServesIt(t *testing.T) {
	f := newFixture(t)
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"app.bin": "native image"})
	spec := f.spec("t@1")
	r, _ := storeTree(ctx, f.cache, spec, out)
	if _, ok := f.cache.Restorable(ctx, spec.Key, Want{}); !ok {
		t.Fatal("not restorable with its payload")
	}
	promoted, _ := cas.Open(filepath.Join(f.dir, "artifact-store"))
	promoted.PutFile(filepath.Join(out, "app.bin"))
	f.store.Delete(r.Outputs["app.bin"].Blob)
	if _, ok := f.cache.Restorable(ctx, spec.Key, Want{}); ok {
		t.Fatal("restorable with its payload pruned")
	}
	c2, _ := New(filepath.Join(f.dir, "actions"), f.store, WithExtraStores(promoted))
	got, ok := c2.Restorable(ctx, spec.Key, Want{})
	if !ok {
		t.Fatal("a payload promoted to another store is not restorable")
	}
	dst := filepath.Join(f.dir, "dst")
	if ok, err := restoreInto(ctx, c2, got, dst); !ok || err != nil {
		t.Fatal(ok, err)
	}
	sameTree(t, dst, map[string]string{"app.bin": "native image"})
}

func TestTornAndRefusedRecordsAreMissesAndAreRemoved(t *testing.T) {
	f := newFixture(t)
	spec := f.spec("t@1")
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"A": "A", "B": "B"})
	storeTree(ctx, f.cache, spec, out)
	path := f.cache.Local().RecordPath(spec.Key)
	text, _ := os.ReadFile(path)
	cases := []struct {
		name    string
		content []byte
	}{
		{"cut between output lines", text[:bytes.Index(text, []byte("OUTPUT"))+90]},
		{"no END", bytes.Replace(text, []byte("END 2\n"), nil, 1)},
		{"names another key", bytes.Replace(text, []byte(spec.Key.String()), []byte(keyB.String()), 1)},
		{"a path climbing out", bytes.Replace(text, []byte(" A\n"), []byte(" ../A\n"), 1)},
	}
	for _, tt := range cases {
		os.WriteFile(path, tt.content, 0o600)
		r, err := f.cache.Lookup(ctx, spec.Key, Want{})
		if r != nil || err != nil {
			t.Fatalf("%s: Lookup = %v, %v", tt.name, r, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: the record was kept", tt.name)
		}
	}
	st := f.cache.Stats()
	if st.Torn != 2 || st.Refused != 2 {
		t.Fatalf("stats %+v", st)
	}
}

func TestABlankOrTornPointerIsAMiss(t *testing.T) {
	f := newFixture(t)
	for _, content := range []string{"", "\n", "not a key"} {
		os.WriteFile(f.cache.Local().TaskPath("t@1"), []byte(content), 0o600)
		r, err := f.cache.LastFor(ctx, "t@1")
		if r != nil || err != nil {
			t.Fatalf("%q: %v %v", content, r, err)
		}
	}
	if r, err := f.cache.LastFor(ctx, "never"); r != nil || err != nil {
		t.Fatal(r, err)
	}
}

func TestLastForReturnsTheMostRecentStore(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 3; i++ {
		out := f.tree(filepath.Join(f.dir, fmt.Sprint("out", i)), map[string]string{"A": fmt.Sprint(i)})
		storeTree(ctx, f.cache, f.spec("t@1", fmt.Sprint(i)), out)
	}
	r, _ := f.cache.LastFor(ctx, "t@1")
	if r == nil || r.Key != f.spec("t@1", "2").Key {
		t.Fatalf("LastFor = %v", r)
	}
}

// PointAt replaces a pointer only when it names another record (or none, or a torn one): every
// hit of a no-op build points its task again, and a replace costs a staged write and a rename
// where a read costs one open.
func TestPointAtRewritesOnlyAPointerThatNamesAnotherRecord(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pointer func(f *fixture, a, b *Record) // what the pointer file holds before PointAt(a)
		rewrite bool
	}{
		{"names the record already", func(f *fixture, a, b *Record) { f.cache.PointAt(a) }, false},
		{"names another record", func(f *fixture, a, b *Record) {}, true},
		{"is torn", func(f *fixture, a, b *Record) {
			os.WriteFile(f.cache.Local().TaskPath("t@1"), []byte("not a key"), 0o600)
		}, true},
		{"is missing", func(f *fixture, a, b *Record) { os.Remove(f.cache.Local().TaskPath("t@1")) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			a, err := f.cache.StoreVerdict(ctx, f.spec("t@1", "a"))
			if err != nil {
				t.Fatal(err)
			}
			b, err := f.cache.StoreVerdict(ctx, f.spec("t@1", "b")) // the pointer now names b
			if err != nil {
				t.Fatal(err)
			}
			tc.pointer(f, a, b)
			path := f.cache.Local().TaskPath("t@1")
			before, _, berr := fstamp.Stat(path)
			if err := f.cache.PointAt(a); err != nil {
				t.Fatal(err)
			}
			after, _, err := fstamp.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if rewritten := berr != nil || after != before; rewritten != tc.rewrite {
				t.Fatalf("rewritten = %v, want %v (stamp %+v, then %+v)", rewritten, tc.rewrite, before, after)
			}
			if k, ok, _ := f.cache.PointerOf("t@1"); !ok || k != a.Key {
				t.Fatalf("the pointer names %v (%v), want %v", k, ok, a.Key)
			}
		})
	}
}

func TestTaskIdsWithAnyCharacterNameOnePointerFile(t *testing.T) {
	f := newFixture(t)
	task := "compile:main@a/b\\c"
	spec := mustBuild(t, NewKey("java:compile").Task(task).Producer("p"))
	f.cache.StoreVerdict(ctx, spec)
	entries, _ := os.ReadDir(filepath.Join(f.cache.Local().Root(), "tasks"))
	if len(entries) != 1 || strings.ContainsAny(entries[0].Name(), `:/\`) {
		t.Fatalf("pointer files %v", entries)
	}
	if r, _ := f.cache.LastFor(ctx, task); r == nil {
		t.Fatal("LastFor missed")
	}
}

func TestAHitRefreshesTheRecordsAgeAtMostOncePerWindow(t *testing.T) {
	now := time.Now()
	f := newFixture(t, WithClock(func() time.Time { return now }))
	spec := f.spec("t@1")
	f.cache.StoreVerdict(ctx, spec)
	path := f.cache.Local().RecordPath(spec.Key)
	recent := now.Add(-ReadRefresh / 2).Truncate(time.Second)
	os.Chtimes(path, recent, recent)
	f.cache.Lookup(ctx, spec.Key, Want{})
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(recent) {
		t.Fatal("a hit inside the window wrote the mtime")
	}
	old := now.Add(-2 * ReadRefresh).Truncate(time.Second)
	os.Chtimes(path, old, old)
	f.cache.Lookup(ctx, spec.Key, Want{})
	if fi, _ := os.Stat(path); fi.ModTime().Equal(old) {
		t.Fatal("a hit past the window did not refresh the mtime")
	}
}

func TestStoreFiles(t *testing.T) {
	f := newFixture(t)
	base := f.tree(filepath.Join(f.dir, "target"), map[string]string{"app.jar": "jar", "lib/a.jar": "a", "unrelated.log": "log"})
	spec := mustBuild(t, NewKey("package:jar").Task("package-jar@1").Producer("p"))
	if _, err := f.cache.StoreFiles(ctx, spec, base, filesAt(filepath.Join(base, "app.jar"), filepath.Join(base, "missing.jar"))); err == nil {
		t.Fatal("an artifact the step did not write was recorded")
	}
	if r, _ := f.cache.Lookup(ctx, spec.Key, Want{}); r != nil {
		t.Fatal("a partial store left a record")
	}
	if _, err := f.cache.StoreFiles(ctx, spec, base, filesAt(filepath.Join(f.dir, "elsewhere"))); err == nil {
		t.Fatal("a file outside the base was recorded")
	}
	r, err := f.cache.StoreFiles(ctx, spec, base, filesAt(filepath.Join(base, "app.jar"), filepath.Join(base, "lib/a.jar")))
	if err != nil {
		t.Fatal(err)
	}
	// A restore over a dirty target keeps the files the record does not name and overwrites a stale
	// artifact; clearing an output before its restore is the caller's (internal/pack).
	dst := f.tree(filepath.Join(f.dir, "dst"), map[string]string{"app.jar": "stale", "lib/old.jar": "old", "unrelated.log": "mine"})
	if ok, err := restoreInto(ctx, f.cache, r, dst); !ok || err != nil {
		t.Fatal(ok, err)
	}
	sameTree(t, dst, map[string]string{"app.jar": "jar", "lib/a.jar": "a", "lib/old.jar": "old", "unrelated.log": "mine"})
}

func TestAnArtifactRestoreCutShortRemovesOnlyItsOwnOutputs(t *testing.T) {
	f := newFixture(t)
	base := f.tree(filepath.Join(f.dir, "target"), map[string]string{"a.jar": "a", "b.jar": "b"})
	spec := mustBuild(t, NewKey("package:jar").Task("p@1").Producer("p"))
	r, _ := f.cache.StoreFiles(ctx, spec, base, filesAt(filepath.Join(base, "a.jar"), filepath.Join(base, "b.jar")))
	f.store.Delete(r.Outputs["b.jar"].Blob)
	dst := f.tree(filepath.Join(f.dir, "dst"), map[string]string{"other.txt": "o"})
	if ok, _ := restoreInto(ctx, f.cache, r, dst); ok {
		t.Fatal("restored with a blob missing")
	}
	sameTree(t, dst, map[string]string{"other.txt": "o"})
}

func TestEveryRestoreRefusesAPathOutsideItsDirectoryForARecordBuiltInMemory(t *testing.T) {
	f := newFixture(t)
	info, _ := f.store.PutBytes([]byte("payload"))
	r := &Record{Task: "t", Key: keyA, Outputs: map[string]Output{"../escape": BlobOutput(info.Digest, 7)}}
	parent := filepath.Join(f.dir, "p")
	dst := f.tree(filepath.Join(parent, "dst"), map[string]string{"x": "x"})
	f.tree(parent, map[string]string{"sibling": "s"})
	if ok, _ := restoreInto(ctx, f.cache, r, dst); ok {
		t.Fatal("RestoreMapped wrote outside")
	}
	sameTree(t, parent, map[string]string{"dst/x": "x", "sibling": "s"})
}

func TestMarkersAliasesAndPrewrittenOutputs(t *testing.T) {
	f := newFixture(t)
	spec := mustBuild(t, NewKey("java:run-tests").Task("run-tests@1").Producer("p"))
	if _, err := f.cache.StoreMarkers(ctx, WritesOutputs, spec, nil); err == nil {
		t.Fatal("outputs is not a marker kind")
	}
	m, err := f.cache.StoreMarkers(ctx, WritesTestMarker, spec, map[string]string{"tests.run": "3", "tests.failed": "0"})
	if err != nil || m.Writes != WritesTestMarker {
		t.Fatal(m, err)
	}
	if ok, _ := restoreInto(ctx, f.cache, m, filepath.Join(f.dir, "x")); ok {
		t.Fatal("a marker record restored files")
	}

	info, _ := f.store.PutBytes([]byte("prewritten"))
	pre := f.spec("pre@1")
	if _, err := f.cache.StoreOutputs(ctx, pre, map[string]cas.Digest{"A": cas.Sum([]byte("absent"))}, nil); !errors.Is(err, cas.ErrNotFound) {
		t.Fatalf("a record naming an absent blob: %v", err)
	}
	if _, err := f.cache.StoreOutputs(ctx, pre, map[string]cas.Digest{"A": info.Digest}, nil); err != nil {
		t.Fatal(err)
	}
	alias := f.spec("pre@1", "alias")
	a, err := f.cache.StoreAlias(ctx, pre.Key, alias)
	if err != nil || a.Writes != WritesAlias || a.Outputs["A"].Blob != info.Digest {
		t.Fatal(a, err)
	}
	if a, err := f.cache.StoreAlias(ctx, keyB, alias); a != nil || err != nil {
		t.Fatal("an alias of nothing was stored")
	}
}

func TestAdmission(t *testing.T) {
	var asked int64
	f := newFixture(t, WithAdmit(func(n int64) bool { asked = n; return false }))
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"A": "12345"})
	if _, err := storeTree(ctx, f.cache, f.spec("t@1"), out); !errors.Is(err, ErrNotAdmitted) {
		t.Fatalf("err = %v", err)
	}
	if asked != 5 {
		t.Fatalf("asked for %d bytes", asked)
	}
	if u, _ := f.store.Usage(); u.Blobs != 0 {
		t.Fatal("blobs were stored for a refused store")
	}
}

func TestToolchainVariants(t *testing.T) {
	f := newFixture(t)
	jdk26 := Toolchain{"jdk", "eclipse-adoptium/26.0.1+3/fedcba9876543210"}
	// One key (it names the language level, not the JDK) stored by two JDKs.
	spec := mustBuild(t, NewKey("java:compile").Task("t@1").Producer("p").Value("level", "25"))
	byJdk := func(tc Toolchain, content string) {
		s := spec
		s.Toolchains = []Toolchain{tc}
		out := f.tree(filepath.Join(f.dir, tc.Identity[:20]), map[string]string{"A.class": content})
		if _, err := storeTree(ctx, f.cache, s, out); err != nil {
			t.Fatal(err)
		}
	}
	byJdk(jdk25, "from 25")
	byJdk(jdk26, "from 26")
	madeBy := func(tc Toolchain) func(*Record) bool {
		return func(r *Record) bool { return len(r.Toolchains) == 1 && r.Toolchains[0] == tc }
	}
	latest, _ := f.cache.Lookup(ctx, spec.Key, Want{})
	if latest.Toolchains[0] != jdk26 {
		t.Fatal("the latest record is not the last store")
	}
	r, _ := f.cache.Lookup(ctx, spec.Key, Want{Accept: madeBy(jdk25), Toolchains: []Toolchain{jdk25}})
	if r == nil || r.Toolchains[0] != jdk25 {
		t.Fatalf("the reader's own variant was not found: %v", r)
	}
	r, _ = f.cache.Lookup(ctx, spec.Key, Want{Accept: madeBy(jdk25)})
	if r == nil || r.Toolchains[0] != jdk25 {
		t.Fatal("a variant was not found by scanning")
	}
	// The latest record gone (a prune takes each by its own age) or torn: the variants still answer.
	at := f.cache.Local().RecordPath(spec.Key)
	for _, lose := range []func() error{func() error { return os.WriteFile(at, []byte("torn"), 0o600) }, func() error { return os.Remove(at) }} {
		if err := lose(); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if r, _ := f.cache.Lookup(ctx, spec.Key, Want{Accept: madeBy(jdk25), Toolchains: []Toolchain{jdk25}}); r == nil {
			t.Fatal("a variant was not found without the latest record")
		}
	}
	other := Toolchain{"jdk", "other/1"}
	if r, _ := f.cache.Lookup(ctx, spec.Key, Want{Accept: madeBy(other), Toolchains: []Toolchain{other}}); r != nil {
		t.Fatal("a record no toolchain policy accepts was served")
	}
}

func TestConcurrentStoreAndLookupNeverReadATornRecord(t *testing.T) {
	f := newFixture(t)
	spec := f.spec("t@1")
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"A": "A"})
	if _, err := storeTree(ctx, f.cache, spec, out); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				s := spec
				s.Said = []string{strings.Repeat("x", i%500)}
				if _, err := storeTree(ctx, f.cache, s, out); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for i := 0; i < 300; i++ {
		r, err := f.cache.Lookup(ctx, spec.Key, Want{})
		if err != nil || r == nil {
			if runtime.GOOS == "windows" && r == nil {
				continue
			}
			t.Fatalf("lookup %d: %v %v", i, r, err)
		}
	}
	close(stop)
	wg.Wait()
	if st := f.cache.Stats(); st.Torn != 0 || st.Refused != 0 {
		t.Fatalf("a reader saw a torn record: %+v", st)
	}
}

func TestRecordsAndPointersAreOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	f := newFixture(t)
	spec := f.spec("t@1")
	f.cache.StoreVerdict(ctx, spec)
	for _, p := range []string{f.cache.Local().RecordPath(spec.Key), f.cache.Local().TaskPath("t@1")} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", p, fi.Mode(), err)
		}
	}
}

// --- remote tier -----------------------------------------------------------------------------

// memRemote is an in-memory Backend standing in for a shared store.
type memRemote struct {
	mu      sync.Mutex
	records map[Key][]byte
	blobs   map[cas.Digest][]byte
	down    bool
	asked   int
	once    bool // keeps the first record under a key, as a shared store does
}

func newMemRemote() *memRemote {
	return &memRemote{records: map[Key][]byte{}, blobs: map[cas.Digest][]byte{}}
}

func (m *memRemote) Name() string { return "mem" }

func (m *memRemote) Records(_ context.Context, l Lookup) (map[Key][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked++
	if m.down {
		return nil, ErrUnavailable
	}
	out := map[Key][]byte{}
	for _, k := range l.Keys {
		if t, ok := m.records[k]; ok {
			out[k] = t
		}
	}
	return out, nil
}

func (m *memRemote) Missing(_ context.Context, blobs map[cas.Digest]int64) ([]cas.Digest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []cas.Digest
	for d := range blobs {
		if _, ok := m.blobs[d]; !ok {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memRemote) Fetch(_ context.Context, blobs map[cas.Digest]int64, sink BlobSink) error {
	for d := range blobs {
		m.mu.Lock()
		b, ok := m.blobs[d]
		m.mu.Unlock()
		if !ok {
			return cas.ErrNotFound
		}
		if err := sink(d, bytes.NewReader(b)); err != nil {
			return err
		}
	}
	return nil
}

func (m *memRemote) PutBlobs(_ context.Context, blobs map[cas.Digest]string) error {
	for d, p := range blobs {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.blobs[d] = b
		m.mu.Unlock()
	}
	return nil
}

func (m *memRemote) PutRecord(_ context.Context, k Key, text []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[k]; ok && m.once {
		return nil // conflict: the first record stays, which a client takes as success
	}
	m.records[k] = bytes.Clone(text)
	return nil
}

func (m *memRemote) Writable() bool { return true }

var _ Backend = (*memRemote)(nil)
var _ Backend = (*LocalBackend)(nil)

func TestUploadThenAnotherMachineRestoresFromTheRemote(t *testing.T) {
	remote := newMemRemote()
	known := Namespaces{"java": true}
	a := newFixture(t, WithRemote(remote))
	spec := a.spec("t@1")
	spec.Said = []string{"/home/someone/src/A.java:3: warning"}
	out := a.tree(filepath.Join(a.dir, "out"), map[string]string{"A.class": "A", "B.class": "B"})
	r, _ := storeTree(ctx, a.cache, spec, out)
	if err := a.cache.Upload(ctx, r, known); err != nil {
		t.Fatal(err)
	}
	if len(remote.blobs) != 2 || bytes.Contains(remote.records[spec.Key], []byte("SAID")) {
		t.Fatalf("remote holds %d blobs; record:\n%s", len(remote.blobs), remote.records[spec.Key])
	}

	b := newFixture(t, WithRemote(remote))
	got, ok := b.cache.Restorable(ctx, spec.Key, Want{})
	if !ok {
		t.Fatal("not restorable from the remote")
	}
	dst := filepath.Join(b.dir, "dst")
	if ok, err := restoreInto(ctx, b.cache, got, dst); !ok || err != nil {
		t.Fatal(ok, err)
	}
	sameTree(t, dst, map[string]string{"A.class": "A", "B.class": "B"})
	// The record and its blobs are now local: the next lookup does not ask the remote.
	remote.down = true
	if r, _ := b.cache.Lookup(ctx, spec.Key, Want{}); r == nil {
		t.Fatal("the fetched record was not kept locally")
	}
	if last, _ := b.cache.LastFor(ctx, "t@1"); last == nil {
		t.Fatal("the adopted record's task was not pointed at it")
	}
}

func TestARemoteVerdictIsKeptLocallyAtOnce(t *testing.T) {
	remote := newMemRemote()
	a := newFixture(t, WithRemote(remote))
	spec := a.spec("check@1")
	v, _ := a.cache.StoreVerdict(ctx, spec)
	a.cache.Upload(ctx, v, Namespaces{"java": true})
	b := newFixture(t, WithRemote(remote))
	if r, _ := b.cache.Lookup(ctx, spec.Key, Want{}); r == nil {
		t.Fatal("miss")
	}
	if _, err := os.Stat(b.cache.Local().RecordPath(spec.Key)); err != nil {
		t.Fatal("a verdict needing no blob was not adopted")
	}
}

func TestRemoteRecordsAreUntrusted(t *testing.T) {
	remote := newMemRemote()
	b := newFixture(t, WithRemote(remote))
	spec := b.spec("t@1")
	good := &Record{Task: "t@1", Key: spec.Key, Writes: WritesVerdict, Outputs: map[string]Output{}}
	text, _ := good.MarshalText()

	remote.records[spec.Key] = bytes.Replace(text, []byte(spec.Key.String()), []byte(keyB.String()), 1)
	if r, _ := b.cache.Lookup(ctx, spec.Key, Want{}); r != nil {
		t.Fatal("a remote record naming another key was served")
	}
	if _, kept := remote.records[spec.Key]; !kept {
		t.Fatal("a reader deleted from a shared store")
	}
	asked := remote.asked
	b.cache.Lookup(ctx, spec.Key, Want{})
	if remote.asked != asked {
		t.Fatal("a refused remote record was asked for again in the same cache's lifetime")
	}

	// Outputs for another platform are a miss here.
	c := newFixture(t, WithRemote(remote))
	other := c.spec("t@2")
	forArm := &Record{Task: "t@2", Key: other.Key, Target: "plan9-mips", Writes: WritesVerdict, Outputs: map[string]Output{}}
	tx, _ := forArm.MarshalText()
	remote.records[other.Key] = tx
	if r, _ := c.cache.Lookup(ctx, other.Key, Want{}); r != nil {
		t.Fatal("a record for another target was served")
	}
	if r, _ := c.cache.Lookup(ctx, other.Key, Want{Platform: "plan9-mips"}); r == nil {
		t.Fatal("a record for the asked platform was refused")
	}
}

func TestRemoteBlobsThatDoNotMatchTheirDigestAreRefused(t *testing.T) {
	remote := newMemRemote()
	a := newFixture(t, WithRemote(remote))
	spec := a.spec("t@1")
	out := a.tree(filepath.Join(a.dir, "out"), map[string]string{"A": "A"})
	r, _ := storeTree(ctx, a.cache, spec, out)
	a.cache.Upload(ctx, r, Namespaces{"java": true})
	remote.blobs[r.Outputs["A"].Blob] = []byte("forged")
	b := newFixture(t, WithRemote(remote))
	got, _ := b.cache.Restorable(ctx, spec.Key, Want{})
	if ok, _ := restoreInto(ctx, b.cache, got, filepath.Join(b.dir, "dst")); ok {
		t.Fatal("restored forged bytes")
	}
	if u, _ := b.store.Usage(); u.Blobs != 0 {
		t.Fatal("a forged blob was stored")
	}
}

func TestAnUnreachableRemoteIsAMissNotAFailure(t *testing.T) {
	remote := newMemRemote()
	remote.down = true
	f := newFixture(t, WithRemote(remote))
	r, err := f.cache.Lookup(ctx, keyA, Want{})
	if r != nil || err != nil {
		t.Fatal(r, err)
	}
	if f.cache.Stats().RemoteErrors != 1 || len(f.logs) == 0 {
		t.Fatalf("stats %+v logs %v", f.cache.Stats(), f.logs)
	}
}

func TestUploadKeepsHostOnlyAndUnknownKindsHome(t *testing.T) {
	remote := newMemRemote()
	f := newFixture(t, WithRemote(remote))
	s := f.spec("t@1")
	s.HostOnly = true
	v, _ := f.cache.StoreVerdict(ctx, s)
	if err := f.cache.Upload(ctx, v, Namespaces{"java": true}); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
	s2 := f.spec("t@2")
	v2, _ := f.cache.StoreVerdict(ctx, s2)
	if err := f.cache.Upload(ctx, v2, Namespaces{"go": true}); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
	if len(remote.records) != 0 {
		t.Fatal("a record left the machine")
	}
}

func TestLocalBackendAnswersAsAStore(t *testing.T) {
	f := newFixture(t)
	spec := f.spec("t@1")
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"A": "A"})
	r, _ := storeTree(ctx, f.cache, spec, out)
	l := f.cache.Local()
	got, err := l.Records(ctx, Lookup{Keys: []Key{spec.Key, keyB}})
	if err != nil || len(got) != 1 {
		t.Fatalf("Records = %v, %v", got, err)
	}
	d := r.Outputs["A"].Blob
	miss, _ := l.Missing(ctx, map[cas.Digest]int64{d: 1, d: 1, cas.Sum([]byte("x")): 1})
	if len(miss) != 1 {
		t.Fatalf("Missing = %v", miss)
	}
	if miss, _ := l.Missing(ctx, map[cas.Digest]int64{d: 99}); len(miss) != 1 {
		t.Fatal("a blob held at another size reads as held")
	}
	var fetched []byte
	l.Fetch(ctx, map[cas.Digest]int64{d: 1}, func(_ cas.Digest, rd io.Reader) error {
		fetched, _ = io.ReadAll(rd)
		return nil
	})
	if string(fetched) != "A" {
		t.Fatalf("Fetch %q", fetched)
	}
	f.store.Delete(d)
	if got, _ := l.Records(ctx, Lookup{Keys: []Key{spec.Key}}); len(got) != 0 {
		t.Fatal("a record whose blobs are gone is served whole")
	}
}

// The record a task's pointer names is looked for on this machine alone: its key may be one that
// never leaves it.
func TestLastForAsksNoRemote(t *testing.T) {
	remote := newMemRemote()
	f := newFixture(t, WithRemote(remote))
	r, err := f.cache.StoreVerdict(ctx, f.spec("t@1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.cache.PointAt(r); err != nil {
		t.Fatal(err)
	}
	if got, err := f.cache.LastFor(ctx, r.Task); err != nil || got == nil {
		t.Fatalf("LastFor = %v, %v", got, err)
	}
	if err := os.Remove(f.cache.Local().RecordPath(r.Key)); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.cache.LastFor(ctx, r.Task); got != nil || remote.asked != 0 {
		t.Errorf("LastFor = %v, the remote asked %d times", got, remote.asked)
	}
}

// An output whose digest its collection found is stored under that digest and not hashed again; one
// that no longer holds those bytes when the store takes them fails, so no record names bytes that
// were never there.
func TestStoreFilesTakesTheDigestFound(t *testing.T) {
	f := newFixture(t)
	dir := f.tree(filepath.Join(f.dir, "out"), map[string]string{"a.txt": "one"})
	p := filepath.Join(dir, "a.txt")
	known := File{Path: p, Sum: cas.Sum([]byte("one")), Size: 3}
	r, err := f.cache.StoreFiles(ctx, f.spec("a"), dir, []File{known})
	if err != nil || r.Outputs["a.txt"].Blob != known.Sum {
		t.Fatalf("stored %+v: %v", r, err)
	}
	// The store holds the bytes: nothing of the file is read (it has other ones of that size now).
	f.tree(dir, map[string]string{"a.txt": "two"})
	if r, err = f.cache.StoreFiles(ctx, f.spec("b"), dir, []File{known}); err != nil || r.Outputs["a.txt"].Blob != known.Sum {
		t.Errorf("a file whose digest is stored was read again: %+v %v", r, err)
	}
	known.Sum = cas.Sum([]byte("six"))
	if _, err := f.cache.StoreFiles(ctx, f.spec("c"), dir, []File{known}); !errors.Is(err, ErrOutputChanged) {
		t.Errorf("a file that changed since its digest was found: %v, want ErrOutputChanged", err)
	}
	if _, hit := f.cache.Lookup(ctx, f.spec("c").Key, Want{}); hit != nil {
		t.Error("the changed output was recorded")
	}
}

func filesAt(paths ...string) []File {
	var out []File
	for _, p := range paths {
		out = append(out, File{Path: p})
	}
	return out
}

// Two views of one cache (Sharing) share the disk and nothing of their remote tiers: each asks and
// fills its own, and the cache they are made of asks none.
func TestSharingKeepsRemoteTiersApart(t *testing.T) {
	one, two := newMemRemote(), newMemRemote()
	f := newFixture(t)
	a := f.cache.Sharing(WithRemote(one), WithUploads(Namespaces{"java": true}))
	b := f.cache.Sharing(WithRemote(two), WithUploads(Namespaces{"java": true}))
	if f.cache.HasRemote() || !a.HasRemote() || f.cache.EnvSeal(t.Context()) != nil {
		t.Fatal("the cache took a view's remote tier")
	}
	store := func(c *Cache, name string) Key {
		t.Helper()
		sp := f.spec("m:"+name, name)
		if _, err := storeTree(Uploading(t.Context(), true), c, sp, f.tree(t.TempDir(), map[string]string{"a.txt": name})); err != nil {
			t.Fatal(err)
		}
		if err := c.FlushUploads(t.Context()); err != nil {
			t.Fatal(err)
		}
		return sp.Key
	}
	k := store(a, "one")
	if len(one.records) != 1 || len(two.records) != 0 {
		t.Fatalf("the first view's upload: %d records in its tier, %d in the other's", len(one.records), len(two.records))
	}
	if r, err := b.Lookup(t.Context(), k, Want{}); err != nil || r == nil {
		t.Errorf("the other view does not find what is on this disk: %v, %v", r, err)
	}
	store(b, "two")
	if len(one.records) != 1 || len(two.records) != 1 {
		t.Errorf("the second view's upload: %d and %d records", len(one.records), len(two.records))
	}
	if a.Uploads() || b.Uploads() {
		t.Error("uploads under way once flushed")
	}
}

// TestAFailedRunStandsForWhatTheKeyHeld: a key whose action failed when it was run again answers
// with nothing older, of this disk, of another toolchain or of the remote tier, until a run is kept.
func TestAFailedRunStandsForWhatTheKeyHeld(t *testing.T) {
	remote := newMemRemote()
	f := newFixture(t, WithRemote(remote))
	spec := f.spec("t@1")
	out := f.tree(filepath.Join(f.dir, "out"), map[string]string{"A.class": "stale"})
	r, err := storeTree(ctx, f.cache, spec, out)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.cache.Upload(ctx, r, Namespaces{"java": true}); err != nil {
		t.Fatal(err)
	}
	if err := f.cache.Fail(spec.Key); err != nil {
		t.Fatal(err)
	}
	answers := func(when string, want bool) {
		t.Helper()
		_, restorable := f.cache.Restorable(ctx, spec.Key, Want{})
		r, err := f.cache.Lookup(ctx, spec.Key, Want{})
		_, i := f.cache.RestorableAmong(ctx, []Key{spec.Key}, Want{})
		if err != nil || restorable != want || (r != nil) != want || (i == 0) != want || f.cache.Failed(spec.Key) == want {
			t.Fatalf("%s: restorable %v, lookup %v %v, among %d, failed %v; want an answer: %v", when, restorable, r != nil, err, i, f.cache.Failed(spec.Key), want)
		}
	}
	answers("after the failure", false)
	if _, err := f.cache.Prune(ctx, DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	answers("after a prune", false)
	if _, err := storeTree(ctx, f.cache, spec, out); err != nil {
		t.Fatal(err)
	}
	answers("after a run that was kept", true)
	if err := f.cache.Fail(spec.Key); err != nil {
		t.Fatal(err)
	}
	f.cache.Mend(spec.Key)
	if f.cache.Failed(spec.Key) {
		t.Fatal("mended, and still failed")
	}
}
