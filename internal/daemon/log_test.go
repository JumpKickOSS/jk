package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
