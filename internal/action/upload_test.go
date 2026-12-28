package action

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// failingRemote is a service that answers nothing while out is set, and counts what it is asked.
type failingRemote struct {
	*memRemote
	out   atomic.Bool
	tried atomic.Int64
}

func (r *failingRemote) Missing(ctx context.Context, blobs map[cas.Digest]int64) ([]cas.Digest, error) {
	r.tried.Add(1)
	if r.out.Load() {
		return nil, fmt.Errorf("%w: connection refused", ErrUnavailable)
	}
	return r.memRemote.Missing(ctx, blobs)
}

// Three failed uploads in a row leave the service alone for a minute, not for the daemon's life; one
// more failure after it pauses them again, and a success ends it. A person is told once.
func TestUploadsGoOnAfterAPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		remote := &failingRemote{memRemote: newMemRemote()}
		f := newFixture(t, WithRemote(remote), WithUploads(Namespaces{"java": true}))
		n := 0
		store := func() (tried int64) {
			t.Helper()
			n++
			name := fmt.Sprint("t", n)
			was := remote.tried.Load()
			if _, err := storeTree(Uploading(ctx, true), f.cache, f.spec("m:"+name, name), f.tree(t.TempDir(), map[string]string{"a": name})); err != nil {
				t.Fatal(err)
			}
			if err := f.cache.FlushUploads(ctx); err != nil {
				t.Fatal(err)
			}
			return remote.tried.Load() - was
		}
		remote.out.Store(true)
		for range uploadStopRun {
			if got := f.cache.UploadTrouble(); got != "" {
				t.Fatalf("said before %d failures: %q", uploadStopRun, got)
			}
			if store() == 0 {
				t.Fatal("not tried")
			}
		}
		said := f.cache.UploadTrouble()
		if !strings.Contains(said, "3 uploads failed in a row") || !strings.Contains(said, "connection refused") || !strings.Contains(said, "for a minute") {
			t.Errorf("a person is told %q", said)
		}
		if again := f.cache.UploadTrouble(); again != "" {
			t.Errorf("told twice: %q", again)
		}
		if store() != 0 {
			t.Error("the service was asked during the pause")
		}
		time.Sleep(uploadPause)
		if store() == 0 {
			t.Fatal("no upload was tried after the pause")
		}
		if store() != 0 {
			t.Error("one more failure did not pause them again")
		}
		if again := f.cache.UploadTrouble(); again != "" {
			t.Errorf("the same outage told twice: %q", again)
		}
		remote.out.Store(false)
		time.Sleep(uploadPause)
		if store(); len(remote.records) != 1 {
			t.Fatalf("%d records uploaded once the service was back, want 1", len(remote.records))
		}
		// Another outage is news again.
		remote.out.Store(true)
		for range uploadStopRun {
			store()
		}
		if f.cache.UploadTrouble() == "" {
			t.Error("a second outage is not told")
		}
	})
}
