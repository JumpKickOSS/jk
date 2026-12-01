package main

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

type countingWriter struct {
	mu     sync.Mutex
	b      bytes.Buffer
	writes int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes++
	return c.b.Write(p)
}

func (c *countingWriter) state() (string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b.String(), c.writes
}

// TestLagWriterBatchesLines: a burst of lines goes out in few writes, each line within lagAfter,
// and Drain writes out what is held.
func TestLagWriterBatchesLines(t *testing.T) {
	w := &countingWriter{}
	l := newLagWriter(w)
	for i := 0; i < 1000; i++ {
		_, _ = l.Write([]byte("line\n"))
	}
	if got, n := w.state(); n != 0 || got != "" {
		t.Fatalf("a burst under lagBytes was written at once: %d writes", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, n := w.state()
		if strings.Count(got, "\n") == 1000 {
			if n != 1 {
				t.Errorf("1000 lines in %d writes", n)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("held lines were not written after %v", lagAfter)
		}
		time.Sleep(time.Millisecond)
	}
	big := bytes.Repeat([]byte("x"), lagBytes)
	_, _ = l.Write(big)
	if got, _ := w.state(); len(got) < lagBytes {
		t.Error("a write past lagBytes was held")
	}
	_, _ = l.Write([]byte("last\n"))
	l.Drain()
	if got, _ := w.state(); !strings.HasSuffix(got, "last\n") {
		t.Error("Drain left a line held")
	}
}
