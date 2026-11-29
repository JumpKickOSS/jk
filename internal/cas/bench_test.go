package cas

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

var benchSizes = []int{4 << 10, 1 << 20, 16 << 20}

func sizeName(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%dMiB", n>>20)
	}
	return fmt.Sprintf("%dKiB", n>>10)
}

func distinct(i, size int) []byte {
	b := bytes.Repeat([]byte{byte(i)}, size)
	copy(b, fmt.Sprintf("%016d", i))
	return b
}

// BenchmarkPutNew stores a blob the store does not hold yet.
func BenchmarkPutNew(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(sizeName(size), func(b *testing.B) {
			s, _ := Open(b.TempDir())
			b.SetBytes(int64(size))
			payload := distinct(0, size)
			for i := 0; b.Loop(); i++ {
				copy(payload, fmt.Sprintf("%016d", i))
				if _, err := s.Put(bytes.NewReader(payload)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkPutExisting stores a blob the store already holds (the warm-rebuild case).
func BenchmarkPutExisting(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(sizeName(size), func(b *testing.B) {
			s, _ := Open(b.TempDir())
			payload := distinct(1, size)
			s.PutBytes(payload)
			b.SetBytes(int64(size))
			for b.Loop() {
				if _, err := s.PutBytes(payload); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkPutFile copies a file into the store under the hash of its copy.
func BenchmarkPutFile(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(sizeName(size), func(b *testing.B) {
			dir := b.TempDir()
			s, _ := Open(filepath.Join(dir, "cas"))
			src := filepath.Join(dir, "src")
			b.SetBytes(int64(size))
			payload := distinct(0, size)
			for i := 0; b.Loop(); i++ {
				b.StopTimer()
				copy(payload, fmt.Sprintf("%016d", i))
				os.WriteFile(src, payload, 0o644)
				b.StartTimer()
				if _, err := s.PutFile(src); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkGetVerified reads a blob back through the verifying reader.
func BenchmarkGetVerified(b *testing.B) {
	for _, size := range benchSizes {
		b.Run(sizeName(size), func(b *testing.B) {
			s, _ := Open(b.TempDir())
			info, _ := s.PutBytes(distinct(2, size))
			b.SetBytes(int64(size))
			for b.Loop() {
				r, err := s.OpenVerified(info.Digest)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := io.Copy(io.Discard, r); err != nil {
					b.Fatal(err)
				}
				r.Close()
			}
		})
	}
}

func BenchmarkHas(b *testing.B) {
	s, _ := Open(b.TempDir())
	info, _ := s.PutBytes([]byte("x"))
	for b.Loop() {
		if !s.Has(info.Digest) {
			b.Fatal("missing")
		}
	}
}

// BenchmarkMaterialize lays a blob down at a destination by each mode.
func BenchmarkMaterialize(b *testing.B) {
	modes := []struct {
		name string
		opt  MaterializeOptions
	}{
		{"copy-or-clone", MaterializeOptions{}},
		{"copy-or-clone-verified", MaterializeOptions{Verify: true}},
		{"link", MaterializeOptions{Mode: CloneLinkOrCopy}},
	}
	for _, size := range benchSizes {
		for _, m := range modes {
			b.Run(sizeName(size)+"/"+m.name, func(b *testing.B) {
				dir := b.TempDir()
				s, _ := Open(filepath.Join(dir, "cas"))
				info, _ := s.PutBytes(distinct(3, size))
				dst := filepath.Join(dir, "out", "file")
				b.SetBytes(int64(size))
				var last Method
				for b.Loop() {
					var err error
					if last, err = s.Materialize(info.Digest, dst, m.opt); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(last), "method")
			})
		}
	}
}
