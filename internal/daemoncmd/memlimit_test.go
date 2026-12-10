package daemoncmd

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"testing"
	"time"
)

func TestMemoryLimit(t *testing.T) {
	const gib = int64(1) << 30
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	for _, tc := range []struct {
		name    string
		env     map[string]string
		flag    string
		host    int64
		want    int64
		wantErr bool
	}{
		{"GOMEMLIMIT wins", map[string]string{"GOMEMLIMIT": "3GiB"}, "1GiB", 32 * gib, -1, false},
		{"auto on 32 GiB", nil, "auto", 32 * gib, 2 * gib, false},
		{"auto on 16 GiB", nil, "", 16 * gib, 1 * gib, false},
		{"auto on 8 GiB floors", nil, "auto", 8 * gib, 768 << 20, false},
		{"auto on 256 GiB caps", nil, "auto", 256 * gib, 2 * gib, false},
		{"host unknown", nil, "auto", -1, 1 * gib, false},
		{"off", nil, "off", 32 * gib, -1, false},
		{"size GiB", nil, "1.5GiB", 32 * gib, 3 * gib / 2, false},
		{"size MiB", nil, "800MiB", 32 * gib, 800 << 20, false},
		{"size MB", nil, "800MB", 32 * gib, 800e6, false},
		{"size bytes", nil, "1073741824", 32 * gib, gib, false},
		{"too small", nil, "10MiB", 32 * gib, 0, true},
		{"not a size", nil, "lots", 32 * gib, 0, true},
		{"negative", nil, "-1GiB", 32 * gib, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, why, err := memoryLimit(env(tc.env), tc.flag, tc.host)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err %v", err)
			}
			if err == nil && (got != tc.want || why == "") {
				t.Errorf("limit %d (%s), want %d", got, why, tc.want)
			}
		})
	}
}

// An idle daemon gives the pages a job's garbage left mapped back to the system; one a job
// interrupted (its context ended) leaves them.
func TestReturnFreed(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	garbage := func() {
		bufs := make([][]byte, 64)
		for i := range bufs {
			bufs[i] = make([]byte, 1<<20)
		}
		runtime.KeepAlive(bufs)
		runtime.GC()
	}
	garbage()
	before := mappedHeap()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	returnFreed(cancelled, log)
	if now := mappedHeap(); now < before-32<<20 {
		t.Fatalf("a cancelled pass returned memory: %d -> %d MiB", before>>20, now>>20)
	}
	returnFreed(context.Background(), log)
	if now := mappedHeap(); now > before-32<<20 {
		t.Fatalf("mapped heap %d -> %d MiB, want 32 MiB or more returned", before>>20, now>>20)
	}
}

func TestMaintainAfter(t *testing.T) {
	for _, tc := range []struct {
		value   string
		want    time.Duration
		wantErr bool
	}{
		{"", 0, false},
		{"500ms", 500 * time.Millisecond, false},
		{" 2s ", 2 * time.Second, false},
		{"0", 0, true},
		{"-1s", 0, true},
		{"soon", 0, true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			got, err := maintainAfter(func(k string) string {
				if k == maintainAfterEnv {
					return tc.value
				}
				return ""
			})
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("maintainAfter(%q) = %v, %v; want %v, error %v", tc.value, got, err, tc.want, tc.wantErr)
			}
		})
	}
}
