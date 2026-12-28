package action

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Uploads behind the build: every record the cache stores that may leave the machine
// (Record.Shareable under the known namespaces), and every read set offered (ShareReadSet), is
// queued and offered to the remote tier by a few workers, never on a step's path. A store that is overloaded (ErrUnavailable) is retried
// after 0.5, 2 and 8 s; one that refuses writes stops them; three uploads failing in a row stop
// them for the cache's life, as the reference engine's tier does. A full queue drops the record:
// the next build that stores it offers it again.

const (
	uploadQueue   = 512
	uploadWorkers = 2
	uploadTries   = 4
	uploadStopRun = 3
)

var uploadBackoff = []time.Duration{500 * time.Millisecond, 2 * time.Second, 8 * time.Second}

// upItem is one upload: a record, or a read set of a stable key (ShareReadSet).
type upItem struct {
	r      *Record
	stable Key
	set    []byte
}

func (it upItem) key() Key {
	if it.r != nil {
		return it.r.Key
	}
	return it.stable
}

type uploader struct {
	c     *Cache
	known Namespaces
	wg    sync.WaitGroup // queued and in-flight uploads

	mu      sync.Mutex
	q       []upItem
	workers int // running: started by what is queued, gone when nothing is, so an unused view leaves none
	failRun int
	stopped bool
	done    int64
	failed  int64
}

// WithUploads offers every shareable record the cache stores to its remote tier (WithRemote) in
// the background. known is the step-kind namespaces whose records may leave the machine. A store
// uploads only under a context that says so (Uploading: a job's own answer); under any other,
// nothing leaves the machine.
func WithUploads(known Namespaces) Option {
	return func(c *Cache) {
		c.up = &uploader{c: c, known: known}
	}
}

type uploadingKey struct{}

// Uploading is ctx saying whether what the cache stores under it goes to the remote tier
// (WithUploads): a job's own answer. A context without one uploads nothing.
func Uploading(ctx context.Context, on bool) context.Context {
	return context.WithValue(ctx, uploadingKey{}, on)
}

// on reports whether a store under ctx uploads: ctx's answer (Uploading), else no.
func (u *uploader) on(ctx context.Context) bool {
	v, _ := ctx.Value(uploadingKey{}).(bool)
	return v
}

func (u *uploader) offer(ctx context.Context, r *Record) {
	if u == nil || u.c.remote == nil || !u.c.remote.Writable() || !r.Shareable(u.known) || !u.on(ctx) {
		return
	}
	u.enqueue(upItem{r: r})
}

func (u *uploader) offerReadSet(stable Key, set []byte) {
	u.enqueue(upItem{stable: stable, set: set})
}

func (u *uploader) enqueue(it upItem) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stopped || len(u.q) >= uploadQueue {
		return // full: a later build offers it again
	}
	u.wg.Add(1)
	u.q = append(u.q, it)
	if u.workers < uploadWorkers {
		u.workers++
		go u.work()
	}
}

func (u *uploader) work() {
	for {
		u.mu.Lock()
		if len(u.q) == 0 {
			u.workers--
			u.mu.Unlock()
			return
		}
		it := u.q[0]
		u.q = u.q[1:]
		u.mu.Unlock()
		u.upload(it)
		u.wg.Done()
	}
}

func (u *uploader) upload(it upItem) {
	var err error
	for try := 0; try < uploadTries; try++ {
		u.mu.Lock()
		stopped := u.stopped
		u.mu.Unlock()
		if stopped || !u.c.remote.Writable() {
			return
		}
		ctx := context.Background() // the backend bounds a transfer that stops moving; one that moves ends
		if it.r != nil {
			err = u.c.Upload(ctx, it.r, u.known)
		} else {
			err = u.c.putReadSet(ctx, it.stable, it.set)
		}
		var missing *BlobsMissingError
		if errors.As(err, &missing) && try+1 < uploadTries {
			continue // the store lost blobs between the check and the put: send them again
		}
		if !errors.Is(err, ErrUnavailable) || try+1 == uploadTries {
			break
		}
		time.Sleep(uploadBackoff[min(try, len(uploadBackoff)-1)])
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err == nil || errors.Is(err, ErrSkipped) {
		u.failRun = 0
		if err == nil {
			u.done++
		}
		return
	}
	u.failed++
	u.failRun++
	if u.failRun >= uploadStopRun && !u.stopped {
		u.stopped = true
		u.c.logf("jk: remote cache %s: %d uploads failed in a row, the last: %v; no more uploads", u.c.remote.Name(), u.failRun, err)
	} else {
		u.c.logf("jk: remote cache upload failed: key=%s cause=%v", it.key(), err)
	}
}

// FlushUploads waits until every queued upload has been tried, or ctx ends.
func (c *Cache) FlushUploads(ctx context.Context) error {
	if c.up == nil {
		return nil
	}
	done := make(chan struct{})
	go func() { c.up.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Uploads reports whether uploads are queued or under way.
func (c *Cache) Uploads() bool {
	if c.up == nil {
		return false
	}
	c.up.mu.Lock()
	defer c.up.mu.Unlock()
	return c.up.workers > 0
}

// UploadStats are the uploads done and failed so far.
func (c *Cache) UploadStats() (done, failed int64) {
	if c.up == nil {
		return 0, 0
	}
	c.up.mu.Lock()
	defer c.up.mu.Unlock()
	return c.up.done, c.up.failed
}
