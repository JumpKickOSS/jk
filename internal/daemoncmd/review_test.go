package daemoncmd

// Reproductions from the independent review of the background update.

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// R5: a last-check written while the clock was ahead (a VM resumed, a clock set by hand, a bad RTC
// at boot) makes every later daemon wait until that time plus the interval: no check for as long as
// the clock was wrong, and nothing rewrites the record.
func TestLastCheckFromTheFuture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record string
	}{
		{"no record", ""},
		{"a check recorded a year ahead", strconv.FormatInt(time.Now().Add(365*24*time.Hour).Unix(), 10) + " ok\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.NotFound(w, r)
			}))
			defer srv.Close()
			home := t.TempDir()
			if tc.record != "" {
				_ = os.MkdirAll(filepath.Join(home, "versions"), 0o755)
				if err := os.WriteFile(filepath.Join(home, "versions", "last-check"), []byte(tc.record), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			defer func(f func() time.Duration) { updateEveryFixed = f }(updateEveryFixed)
			updateEveryFixed = func() time.Duration { return 100 * time.Millisecond }
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[release]\nsite = \""+srv.URL+"\"\ntrusted-keys = [\"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\"]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			u := &updates{home: home, version: "1.0.0", log: slog.New(slog.NewTextHandler(io.Discard, nil)), lookup: func(string) (string, bool) { return "", false }} // no CI, no switch: the machine running the test decides nothing
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			u.loop(ctx)
			t.Logf("%s: %d requests to the site in 2 s", tc.name, hits.Load())
			if hits.Load() == 0 {
				t.Errorf("%s: no check in 2 s at an interval of 100 ms", tc.name)
			}
		})
	}
}
