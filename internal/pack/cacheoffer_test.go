package pack

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/protocol"
)

// Every pack, on disk or hosted in jkd, is offered the same caches in pack/describe: a directory
// of its own (created) and the CAS root (review N1).
func TestDescribeOffersEveryPackTheCache(t *testing.T) {
	var mu sync.Mutex
	offers := map[string]*protocol.PackCache{}
	caches := filepath.Join(t.TempDir(), "packs")
	w := newWS(t, nil, func(_ *ws, cfg *Config) {
		cfg.PackCaches, cfg.CAS = caches, "/the/cas"
		cfg.Tap = func(peer string, fromJkd bool, line []byte) {
			if !fromJkd || !bytes.Contains(line, []byte(`"pack/describe"`)) {
				return
			}
			var msg struct {
				Params protocol.DescribeParams `json:"params"`
			}
			if json.Unmarshal(line, &msg) == nil {
				mu.Lock()
				offers[peer] = msg.Params.Cache
				mu.Unlock()
			}
		}
	})
	w.register("toy", 0)
	opt := toypack.Options{Pack: "inproc", Log: w.log, InProcess: true}
	if err := w.m.RegisterInProcess(InProcess{Pack: "inproc", Host: func(ctx context.Context, rwc ioRWC) error {
		return toypack.ServeHost(ctx, rwc, opt)
	}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"toy", "inproc"} {
		h, err := w.m.Host(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.Describe(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(offers) != 2 {
		t.Fatalf("describe offers seen: %v", offers)
	}
	for peer, c := range offers {
		if c == nil || c.CAS != "/the/cas" || filepath.Dir(c.Dir) != caches {
			t.Errorf("%s was offered %+v", peer, c)
			continue
		}
		if fi, err := os.Stat(c.Dir); err != nil || !fi.IsDir() {
			t.Errorf("%s: its cache directory %s was not created: %v", peer, c.Dir, err)
		}
	}
}
