package graph

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/cas"
)

// The package's tests write thousands of snapshot, delta and union files to t.TempDir and never
// read them after a crash: their syncs are a no-op. TestFilesAreSyncedBeforeTheirName proves the
// real writes sync.
func TestMain(m *testing.M) {
	noSync := func(*os.File) error { return nil }
	fileSync.Store(&noSync)
	os.Exit(m.Run())
}

// A snapshot and a delta are synced while still under their temporary names, and take the final
// name only after: a crash leaves the old file or the whole new one. A sync that fails leaves no
// file under the name.
func TestFilesAreSyncedBeforeTheirName(t *testing.T) {
	noSync := fileSync.Load()
	t.Cleanup(func() { fileSync.Store(noSync) })
	type syncCall struct {
		name       string
		finalThere bool
	}
	var (
		mu     sync.Mutex
		calls  []syncCall
		final  string
		failIt error
	)
	rec := func(f *os.File) error {
		_, err := os.Stat(final)
		mu.Lock()
		calls = append(calls, syncCall{f.Name(), !errors.Is(err, fs.ErrNotExist)})
		mu.Unlock()
		return failIt
	}
	fileSync.Store(&rec)
	taken := func() []syncCall {
		mu.Lock()
		defer mu.Unlock()
		c := calls
		calls = nil
		return c
	}
	check := func(what string) {
		t.Helper()
		c := taken()
		if len(c) != 1 {
			t.Fatalf("%s: %d syncs, want 1", what, len(c))
		}
		if c[0].name == final || c[0].finalThere {
			t.Fatalf("%s: synced %s with %s there %v: not before it took its name", what, c[0].name, final, c[0].finalThere)
		}
		if filepath.Dir(c[0].name) != filepath.Dir(final) {
			t.Fatalf("%s: synced %s, not beside %s", what, c[0].name, final)
		}
		if _, err := os.Stat(final); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	r := rand.New(rand.NewPCG(5, 9))
	l := NewLinker("k")
	l.tune.minOverlay = 1
	for i := range 6 {
		u := fmt.Sprintf("src/f%d.x", i)
		if err := l.Put(pkgFragment(r, u, i)); err != nil {
			t.Fatal(err)
		}
	}
	built := l.Graph()
	dir := t.TempDir()
	final = filepath.Join(dir, "snap.bin")
	if err := WriteSnapshotFile(final, built); err != nil {
		t.Fatal(err)
	}
	check("snapshot")
	snap, err := MapSnapshotFile(final)
	if err != nil {
		t.Fatal(err)
	}
	if !l.AdoptBase(snap, built) {
		t.Fatal("the linker did not adopt its own graph")
	}
	if err := l.Put(pkgFragment(r, "src/f0.x", 100)); err != nil {
		t.Fatal(err)
	}
	over := l.Graph()
	if over.ov == nil {
		t.Fatal("no overlay over the mapped base")
	}
	final = filepath.Join(dir, "delta.bin")
	if err := WriteDeltaFile(final, over); err != nil {
		t.Fatal(err)
	}
	check("delta")

	failIt = errors.New("disk full")
	for _, c := range []struct {
		what  string
		write func(string) error
	}{
		{"snapshot", func(p string) error { return WriteSnapshotFile(p, built) }},
		{"delta", func(p string) error { return WriteDeltaFile(p, over) }},
	} {
		final = filepath.Join(dir, "failed-"+c.what)
		if err := c.write(final); !errors.Is(err, failIt) {
			t.Fatalf("%s whose sync failed: %v", c.what, err)
		}
		taken()
		if _, err := os.Stat(final); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s whose sync failed is under its name: %v", c.what, err)
		}
	}
}

// A base built on disk syncs the base once, before it takes its name, and none of its segments:
// they are scratch, removed once merged, and their syncs sat on a first answer's path.
func TestDiskBuildSyncsTheBaseOnly(t *testing.T) {
	noSync := fileSync.Load()
	t.Cleanup(func() { fileSync.Store(noSync) })
	var (
		mu    sync.Mutex
		names []string
	)
	rec := func(f *os.File) error {
		mu.Lock()
		names = append(names, filepath.Base(f.Name()))
		mu.Unlock()
		return nil
	}
	fileSync.Store(&rec)
	r := rand.New(rand.NewPCG(7, 2))
	dir := t.TempDir()
	l := NewLinker("k")
	l.BuildOnDisk(dir)
	l.tune.diskBatch, l.tune.diskWorkers = 1, 2
	for i := range 8 {
		if err := l.Put(richFragment(r, fmt.Sprintf("f%d.x", i), Syntactic, i)); err != nil {
			t.Fatal(err)
		}
	}
	segments := 0
	diskSegmentHook = func(int) {
		mu.Lock()
		segments++
		mu.Unlock()
	}
	t.Cleanup(func() { diskSegmentHook = nil })
	g := l.Graph()
	if err := l.DiskErr(); err != nil || g.SnapshotFile() == "" {
		t.Fatalf("not built on disk: %v", err)
	}
	if segments < 2 {
		t.Fatalf("%d segments: the test needs several", segments)
	}
	if len(names) != 1 || !cas.IsStagingName(names[0]) {
		t.Fatalf("synced %v over %d segments, want the base alone", names, segments)
	}
}
