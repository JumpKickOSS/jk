package action

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// A remote miss is believed for missKept, so a daemon asks a key once in that time and finds, after
// it, the result another machine stored since; what is no longer believed is dropped.
func TestARemoteMissIsNotForever(t *testing.T) {
	remote := newMemRemote()
	now := time.Now()
	reader := newFixture(t, WithRemote(remote), WithClock(func() time.Time { return now }))
	writer := newFixture(t, WithRemote(remote), WithUploads(Namespaces{"java": true}))
	sp := reader.spec("t@1")
	asks := func() bool {
		_, ok := reader.cache.Restorable(context.Background(), sp.Key, Want{})
		return ok
	}
	if asks() {
		t.Fatal("a hit in an empty store")
	}
	dir := writer.tree(filepath.Join(writer.dir, "out"), map[string]string{"a.txt": "made elsewhere"})
	if _, err := writer.cache.StoreFiles(Uploading(context.Background(), true), sp, dir, filesAt(filepath.Join(dir, "a.txt"))); err != nil {
		t.Fatal(err)
	}
	flush(t, writer.cache)
	now = now.Add(missKept - time.Second)
	if asks() {
		t.Error("the miss was not believed for its time")
	}
	now = now.Add(2 * time.Second)
	if !asks() {
		t.Error("the result stored since is still a miss")
	}

	var m misses
	for i := range 100 {
		m.add(Key(cas.Sum([]byte{byte(i)})), now)
	}
	m.add(Key(cas.Sum([]byte{200})), now.Add(missKept))
	if len(m.at) != 1 {
		t.Errorf("%d misses held, want the one still believed", len(m.at))
	}
}
