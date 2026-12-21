package cas

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Written counts what the store grew by: a new blob's bytes once, whichever way it came, and
// nothing for one already there.
func TestWrittenCountsNewBlobsOnce(t *testing.T) {
	s := newStore(t)
	src := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(src, []byte("from a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name string
		put  func() error
		want int64
	}{
		{"new bytes", func() error { _, err := s.PutBytes([]byte("abcd")); return err }, 4},
		{"the same bytes again", func() error { _, err := s.PutBytes([]byte("abcd")); return err }, 4},
		{"a stream", func() error { _, err := s.Put(bytes.NewReader([]byte("streamed"))); return err }, 12},
		{"the same stream again", func() error { _, err := s.Put(bytes.NewReader([]byte("streamed"))); return err }, 12},
		{"a file", func() error { _, err := s.PutFile(src); return err }, 23},
		{"the file again", func() error { _, err := s.PutFile(src); return err }, 23},
	}
	for _, st := range steps {
		if err := st.put(); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if got := s.Written(); got != st.want {
			t.Fatalf("after %s: written %d, want %d", st.name, got, st.want)
		}
	}
}

// What a blob write pays for the running estimate: one atomic add, beside the write itself.
func BenchmarkPutBytesCountsWritten(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	buf := make([]byte, 4096)
	i := 0
	for b.Loop() {
		i++
		buf[0], buf[1], buf[2] = byte(i), byte(i>>8), byte(i>>16)
		if _, err := s.PutBytes(buf); err != nil {
			b.Fatal(err)
		}
	}
}
