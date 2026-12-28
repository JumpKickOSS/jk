package nodepack

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// Another TypeScript installed in the same place while the host runs is the one its next pass reads
// with, whatever times the package manager gives the files: from one JavaScript API to another in
// the same process, and for the native compiler, whose modules Node keeps for the life of the
// process, by asking for a fresh host.
func TestTSHostTakesAnotherTypeScript(t *testing.T) {
	t.Parallel()
	dir := seededProject(t, "ts59", 1, false)
	write(t, dir, factsFixture)
	then := time.Date(1985, 10, 26, 8, 15, 0, 0, time.UTC) // npm's, for every file of every package
	install := func(fixture string) {
		t.Helper()
		// On Windows a program that runs cannot be deleted: the idle host lets the compiler go.
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			err := os.RemoveAll(filepath.Join(dir, "node_modules"))
			if err == nil {
				break
			}
			if runtime.GOOS != "windows" || time.Now().After(end) {
				t.Fatal(err)
			}
		}
		if err := mirror(filepath.Join(seededProject(t, fixture, 1, false), "node_modules"), filepath.Join(dir, "node_modules"), false); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, "node_modules", "typescript", "package.json"), then, then); err != nil {
			t.Fatal(err)
		}
	}
	h := startTSHost(t, 512)
	pass := func() (string, protocol.ExtractResult) {
		t.Helper()
		// Each pass has its own limit: copying the installs between them takes a slow disk minutes.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "src/shapes.ts")
		if err != nil {
			t.Fatal(err)
		}
		if f := decodeFacts(t, res)["src/shapes.ts"]; f != nil {
			return f.Version, res
		}
		return "", res
	}
	for _, c := range []struct {
		fixture, version string
		retires          bool
	}{
		{"ts59", "typescript 5.9.3", false},
		{"ts6", "typescript 6.0.3", false},
		{"ts70", "typescript 7.0.2", true},
		{"ts", "typescript 7.1.2", true},
	} {
		install(c.fixture)
		got, res := pass()
		if res.Retire != c.retires {
			t.Fatalf("%s: retire %v, want %v", c.fixture, res.Retire, c.retires)
		}
		if res.Retire {
			h = startTSHost(t, 512)
			got, _ = pass()
		}
		if got != c.version {
			t.Errorf("%s: read with %q, want %q", c.fixture, got, c.version)
		}
	}
}
