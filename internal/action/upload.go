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
	def   bool // whether a store under a context that does not say (Uploading) uploads
	q     chan upItem
	wg    sync.WaitGroup // queued and in-flight uploads

	mu      sync.Mutex
	failRun int
	stopped bool
	done    int64
	failed  int64
}

// WithUploads offers every shareable record the cache stores to its remote tier (WithRemote) in
// the background. known is the step-kind namespaces whose records may leave the machine. Whether a
// store uploads is its context's (Uploading: a job's own answer), else byDefault.
func WithUploads(known Namespaces, byDefault bool) Option {
	return func(c *Cache) {
		u := &uploader{c: c, known: known, def: byDefault, q: make(chan upItem, uploadQueue)}
		for range uploadWorkers {
			go u.work()
		}
		c.up = u
	}
}

type uploadingKey struct{}

// Uploading is ctx saying whether what the cache stores under it goes to the remote tier
// (WithUploads): a job's own answer, which outranks the cache's default.
func Uploading(ctx context.Context, on bool) context.Context {
	return context.WithValue(ctx, uploadingKey{}, on)
}

// on reports whether a store under ctx uploads: ctx's answer (Uploading), else the default.
func (u *uploader) on(ctx context.Context) bool {
	if v, ok := ctx.Value(uploadingKey{}).(bool); ok {
		return v
	}
	return u.def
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
	stopped := u.stopped
	u.mu.Unlock()
	if stopped {
		return
	}
	u.wg.Add(1)
	select {
	case u.q <- it:
	default:
		u.wg.Done() // full: a later build offers it again
	}
}

func (u *uploader) work() {
	for it := range u.q {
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
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		if it.r != nil {
			err = u.c.Upload(ctx, it.r, u.known)
		} else {
			err = u.c.putReadSet(ctx, it.stable, it.set)
		}
		cancel()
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

// UploadStats are the uploads done and failed so far.
func (c *Cache) UploadStats() (done, failed int64) {
	if c.up == nil {
		return 0, 0
	}
	c.up.mu.Lock()
	defer c.up.mu.Unlock()
	return c.up.done, c.up.failed
}
