package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/transport"
)

// The log rolls while the daemon runs, not only at start (review C15).
func TestLogRollsWhileRunning(t *testing.T) {
	old := logRollBytes
	logRollBytes = 1 << 10
	t.Cleanup(func() { logRollBytes = old })
	path := filepath.Join(t.TempDir(), "jkd.log")
	l, err := newRollingLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 50; i++ { // 5 KB: several rolls
		if _, err := l.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := os.Stat(path)
	if err != nil || cur.Size() > logRollBytes {
		t.Fatalf("current log: %v, %v", cur.Size(), err)
	}
	prev, err := os.Stat(path + ".1")
	if err != nil || prev.Size() == 0 || prev.Size() > logRollBytes {
		t.Fatalf("rolled log: %v", err)
	}
	if b, _ := os.ReadFile(path); !strings.HasSuffix(string(b), line) {
		t.Error("the current log does not end with the last line")
	}
}

// jkd's log holds no value a job or a question declared secret, from the moment it did.
func TestLogIsMasked(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	held := secrets.New()
	_ = Main(ctx, Options{Home: home, Version: testVersion, Held: held, Front: func(_ *Daemon, log *slog.Logger) (Front, error) {
		held.Part().Add([]string{`hunter"22&3`}, nil)
		log.Warn("a pack host said", "line", `login hunter"22&3 refused`)
		cancel()
		return nil, nil
	}})
	b, err := os.ReadFile(transport.Paths(home).Log)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(b); strings.Contains(text, "hunter") || !strings.Contains(text, "login *** refused") {
		t.Errorf("the log:\n%s", text)
	}
}
