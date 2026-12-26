package gitsrc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// silentServer accepts connections and never answers; asked is closed at the first.
func silentServer(t *testing.T) (url string, asked <-chan struct{}) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	first := make(chan struct{})
	go func() {
		var once sync.Once
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			once.Do(func() { close(first) })
		}
	}()
	return "http://" + l.Addr().String() + "/lib.git", first
}

// before runs f, failing the test when it has not returned within a minute: a liveness bound, far
// over what a cancel takes on any machine and under what the server's silence would.
func before(t *testing.T, what string, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Minute):
		t.Fatalf("%s did not return", what)
		return nil
	}
}

// A cancel ends a fetch from a server that never answers, and a job that waits for the same
// repository, each at once and by itself; the repository is free again after.
func TestCancelEndsAFetchAndAWaiter(t *testing.T) {
	repo(t) // skips without git
	url, asked := silentServer(t)
	s := &Store{Dir: t.TempDir()}
	ref := Ref{Kind: "tag", Name: "v1"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fetch := make(chan error, 1)
	go func() {
		_, err := s.Resolve(ctx, nil, url, ref)
		fetch <- err
	}()
	select {
	case <-asked:
	case err := <-fetch:
		t.Fatalf("the fetch did not reach the server: %v", err)
	}

	waiter, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	if err := before(t, "the waiter", func() error {
		_, err := s.Resolve(waiter, nil, url, ref)
		return err
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the waiter: %v", err)
	}
	select {
	case err := <-fetch:
		t.Fatalf("the waiter's cancel ended the fetch: %v", err)
	default:
	}

	cancel()
	if err := before(t, "the fetch", func() error { return <-fetch }); !errors.Is(err, context.Canceled) {
		t.Errorf("the fetch: %v", err)
	}
	if err := before(t, "the next lock", func() error {
		unlock, err := s.lock(context.Background(), urlKey(url))
		if err == nil {
			unlock()
		}
		return err
	}); err != nil {
		t.Error(err)
	}
}

// Two processes' stores on one directory (each has its own memory) lay a commit down together:
// both get the whole tree, and neither takes the other's half-made one for its own.
func TestTwoStoresCheckOutTogether(t *testing.T) {
	dir, url, git := repo(t)
	for _, n := range []string{"a", "b", "c/d", "c/e"} {
		write(t, filepath.Join(dir, n), n)
	}
	git("add", ".")
	git("commit", "-q", "-m", "one")
	commit := git("rev-parse", "HEAD")
	shared := t.TempDir()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			got, err := (&Store{Dir: shared}).Checkout(context.Background(), nil, url, commit, false)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := os.Stat(filepath.Join(got.Dir, "c", "e")); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
