package cas

import "context"

// LockFileContext is LockFile for a caller that may give up: it blocks in the system's queue, so
// the holder's release is what wakes it, and returns ctx's error as soon as ctx ends. The blocking
// call cannot be interrupted, so it runs on its own goroutine, which lets go of a lock its caller
// no longer waits for as soon as it gets it.
func LockFileContext(ctx context.Context, path string) (unlock func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if unlock, ok, err := TryLockFile(path); ok || err != nil {
		return unlock, err
	}
	type locked struct {
		unlock func()
		err    error
	}
	got := make(chan locked, 1)
	go func() {
		unlock, err := LockFile(path)
		got <- locked{unlock, err}
	}()
	select {
	case l := <-got:
		return l.unlock, l.err
	case <-ctx.Done():
		go func() {
			if l := <-got; l.err == nil {
				l.unlock()
			}
		}()
		return nil, ctx.Err()
	}
}
