package action

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Uploads behind the build: every record the cache stores that may leave the machine
// (Record.Shareable under the known namespaces) is queued and offered to the remote tier by a
// few workers, never on a step's path. A store that is overloaded (ErrUnavailable) is retried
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

type uploader struct {
	c     *Cache
	known Namespaces
	q     chan *Record
	wg    sync.WaitGroup // queued and in-flight uploads

	mu      sync.Mutex
	failRun int
	stopped bool
	done    int64
	failed  int64
}

// WithUploads offers every shareable record the cache stores to its remote tier (WithRemote) in
// the background. known is the step-kind namespaces whose records may leave the machine.
func WithUploads(known Namespaces) Option {
	return func(c *Cache) {
		u := &uploader{c: c, known: known, q: make(chan *Record, uploadQueue)}
		for range uploadWorkers {
			go u.work()
		}
		c.up = u
	}
}

func (u *uploader) offer(r *Record) {
	if u == nil || u.c.remote == nil || !u.c.remote.Writable() || !r.Shareable(u.known) {
		return
	}
	u.mu.Lock()
	stopped := u.stopped
	u.mu.Unlock()
	if stopped {
		return
	}
	u.wg.Add(1)
	select {
	case u.q <- r:
	default:
		u.wg.Done() // full: a later build offers it again
	}
}

func (u *uploader) work() {
	for r := range u.q {
		u.upload(r)
		u.wg.Done()
	}
}

func (u *uploader) upload(r *Record) {
	var err error
	for try := 0; try < uploadTries; try++ {
		u.mu.Lock()
		stopped := u.stopped
		u.mu.Unlock()
		if stopped || !u.c.remote.Writable() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err = u.c.Upload(ctx, r, u.known)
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
		u.c.logf("jk: remote cache upload failed: key=%s cause=%v", r.Key, err)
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
