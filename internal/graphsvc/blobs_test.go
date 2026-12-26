package graphsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// countingBlobs is a blobStore that records how many puts run at once.
type countingBlobs struct {
	in, most atomic.Int32
	dirBlobs
}

func (c *countingBlobs) put(b []byte) (string, error) {
	n := c.in.Add(1)
	defer c.in.Add(-1)
	for {
		m := c.most.Load()
		if n <= m || c.most.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(time.Millisecond) // long enough for the other writers to pile up behind it
	return c.dirBlobs.put(b)
}

// Fragment writes, a blob and a key, never run more than writeSlots at once however many
// goroutines make them (JK-7Q17C), and every one of them lands.
func TestFragmentWritesAreBounded(t *testing.T) {
	frag := &graph.Fragment{Unit: "a.go", Tier: graph.Syntactic, Extractor: "fake", Version: "1",
		Files: []graph.File{{Path: "a.go", Digest: graph.Digest([]byte("package a\n")), Kind: "code"}}}
	for _, tc := range []struct {
		name    string
		writers int
	}{
		{"one writer", 1},
		{"as many as the slots", cap(writeSlots)},
		{"many more than the slots", 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blobs := &countingBlobs{dirBlobs: dirBlobs{dir: t.TempDir()}}
			keys, svc := keyIndex{dir: t.TempDir()}, &Service{blobs: blobs}
			var wg sync.WaitGroup
			errs := make([]error, tc.writers)
			for i := range tc.writers {
				wg.Go(func() {
					blob, err := svc.store(frag)
					if err == nil {
						err = keys.put(testKey(i), blob)
					}
					errs[i] = err
				})
			}
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Fatalf("writer %d: %v", i, err)
				}
			}
			if most := blobs.most.Load(); most > int32(cap(writeSlots)) || most < 1 {
				t.Errorf("%d blob writes at once, want 1..%d", most, cap(writeSlots))
			}
		})
	}
}

// A key write waits for a slot like a blob's: with every slot taken it has not written.
func TestKeyWriteWaitsForASlot(t *testing.T) {
	keys := keyIndex{dir: t.TempDir()}
	key := testKey(0)
	var releases []func()
	for range cap(writeSlots) {
		releases = append(releases, writeSlot())
	}
	done := make(chan error, 1)
	go func() { done <- keys.put(key, testKey(1)) }()
	select {
	case err := <-done:
		t.Fatalf("the key was written with every slot taken (err %v)", err)
	case <-time.After(50 * time.Millisecond): // only a false pass can come of a slow machine
	}
	if _, err := os.Stat(keys.path(key)); err == nil {
		t.Fatal("the key file exists with every slot taken")
	}
	for _, release := range releases {
		release()
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keys.path(key)); err != nil {
		t.Fatalf("the key was not written once a slot was free: %v", err)
	}
}

// testKey is a cache key's shape for n.
func testKey(n int) string {
	h := sha256.Sum256([]byte(fmt.Sprint(n)))
	return "sha256:" + hex.EncodeToString(h[:])
}
