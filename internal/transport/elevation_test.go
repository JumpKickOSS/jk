package transport

import (
	"path/filepath"
	"runtime"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// A home has a daemon per elevation on Windows: each its own endpoint, token, lock, pid, log,
// HTTP token and port, child registry and supervisor log, side by side in the daemon directory.
// This process uses its own elevation's (Paths), and OtherPaths names the other's; outside
// Windows there is one daemon, jkd.*, and no other.
func TestPathsByElevation(t *testing.T) {
	home := osfile.RealPath(t.TempDir()) // Paths names a home by its real path
	plain, elevated := pathsFor(home, false), pathsFor(home, true)
	if plain.Dir != elevated.Dir || plain.Dir != filepath.Join(home, "daemon") {
		t.Fatalf("daemon directories %s and %s", plain.Dir, elevated.Dir)
	}
	// The unix socket is not among them: elevation exists only on Windows, whose daemons listen on
	// loopback TCP, and a home too long for its socket path names the socket by the directory alone.
	pick := func(p DaemonPaths) []string {
		return []string{p.Endpoint, p.Token, p.Lock, p.PID, p.Log, p.Children, p.SuperviseLog, p.HTTPToken, p.HTTPPort}
	}
	a, b := pick(plain), pick(elevated)
	seen := map[string]bool{}
	for i := range a {
		if a[i] == "" || b[i] == "" || a[i] == b[i] || seen[a[i]] || seen[b[i]] {
			t.Errorf("file %d: %q and %q", i, a[i], b[i])
		}
		seen[a[i]], seen[b[i]] = true, true
	}
	if filepath.Base(plain.Token) != "jkd.token" || filepath.Base(elevated.Token) != "jkd-elevated.token" || plain.Elevated || !elevated.Elevated {
		t.Errorf("names: %s %s", plain.Token, elevated.Token)
	}

	mine := Paths(home)
	if mine != pathsFor(home, osfile.IsElevated()) {
		t.Errorf("Paths is not this process's elevation's: %+v", mine)
	}
	other, ok := OtherPaths(home)
	if runtime.GOOS != "windows" {
		if ok || mine.Elevated || mine != plain {
			t.Errorf("outside Windows: Paths %+v, OtherPaths %v", mine, ok)
		}
		return
	}
	if !ok || other.Elevated == mine.Elevated || other != pathsFor(home, !mine.Elevated) {
		t.Errorf("OtherPaths %+v %v beside %+v", other, ok, mine)
	}
}

// OtherDaemons finds nothing where no daemon of the other elevation runs, or none can (outside
// Windows).
func TestOtherDaemonNone(t *testing.T) {
	if o := OtherDaemons(t.TempDir()); len(o) > 0 {
		t.Errorf("OtherDaemons of an empty home: %+v", o)
	}
}
