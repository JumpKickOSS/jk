package action

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Uploads behind the build: every record the cache stores that may leave the machine
// (Record.Shareable under the known namespaces), and every read set offered (ShareReadSet), is
// queued and offered to the remote tier by a few workers, never on a step's path. A store that is
// overloaded (ErrUnavailable) is retried after 0.5, 2 and 8 s; one that refuses writes stops them.
// Three uploads failing in a row leave it alone for uploadPause, which a person is told once an
// outage (UploadTrouble); then one more failure is another pause, and a success ends the outage. A
// full queue drops the record, and so does a pause: the next build that stores it offers it again.

const (
	uploadQueue   = 512
	uploadWorkers = 2
	uploadTries   = 4
	uploadStopRun = 3
	uploadPause   = time.Minute // as long as the tier's reads are off after a failure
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
	open    int // items queued or in a worker's hand, in step with wg
	failRun int
	till    time.Time // the end of the pause
	told    bool      // this outage was put in trouble
	trouble string    // what a person has not been told yet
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
	if u.paused() || len(u.q) >= uploadQueue {
		return // a later build offers it again
	}
	u.wg.Add(1)
	u.open++
	u.q = append(u.q, it)
	if u.workers < uploadWorkers {
		u.workers++
		go u.work()
	}
}

// paused reports whether the store is being left alone; u.mu is held.
func (u *uploader) paused() bool { return time.Now().Before(u.till) }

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
		u.mu.Lock()
		u.open--
		u.mu.Unlock()
		u.wg.Done()
	}
}

func (u *uploader) upload(it upItem) {
	var err error
	for try := 0; try < uploadTries; try++ {
		u.mu.Lock()
		paused := u.paused()
		u.mu.Unlock()
		if paused || !u.c.remote.Writable() {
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
		u.failRun, u.told, u.trouble = 0, false, ""
		if err == nil {
			u.done++
		}
		return
	}
	u.failed++
	u.failRun++
	if u.failRun < uploadStopRun || u.paused() {
		u.c.logf("jk: remote cache upload failed: key=%s cause=%v", it.key(), err)
		return
	}
	u.till = time.Now().Add(uploadPause)
	say := fmt.Sprintf("remote cache %s: %d uploads failed in a row, the last: %v; jk uploads nothing for a minute, then tries again",
		u.c.remote.Name(), u.failRun, err)
	u.c.logf("jk: %s", say)
	if !u.told {
		u.told, u.trouble = true, say
	}
}

// Uploading reports whether what c stores under ctx is uploaded.
func (c *Cache) Uploading(ctx context.Context) bool { return c != nil && c.up != nil && c.up.on(ctx) }

// UploadTrouble is what a person is to be told of the uploads since it was last asked: once an outage,
// that they failed and are paused; "" when there is nothing new.
func (c *Cache) UploadTrouble() string {
	if c == nil || c.up == nil {
		return ""
	}
	c.up.mu.Lock()
	defer c.up.mu.Unlock()
	say := c.up.trouble
	c.up.trouble = ""
	return say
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
	return c.up.open > 0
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
