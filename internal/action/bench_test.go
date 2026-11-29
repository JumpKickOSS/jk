package action

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/cas"
)

func benchCache(b *testing.B) (*Cache, *cas.Store, string) {
	b.Helper()
	dir := b.TempDir()
	store, err := cas.Open(filepath.Join(dir, "cas"))
	if err != nil {
		b.Fatal(err)
	}
	c, err := New(filepath.Join(dir, "actions"), store)
	if err != nil {
		b.Fatal(err)
	}
	return c, store, dir
}

func benchTree(b *testing.B, dir string, n, size int) string {
	b.Helper()
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, fmt.Sprintf("p%d", i%16), fmt.Sprintf("C%d.class", i))
		os.MkdirAll(filepath.Dir(p), 0o755)
		data := make([]byte, size)
		copy(data, fmt.Sprintf("class %d", i))
		os.WriteFile(p, data, 0o644)
	}
	return dir
}

func benchSpec(b *testing.B, task string, files int) Spec {
	kb := NewKey("java:compile").Task(task).Producer("jk/bench").Toolchain(jdk25)
	for i := 0; i < files; i++ {
		kb.Input("source", fmt.Sprintf("src/p/C%d.java", i), cas.Sum([]byte(fmt.Sprint(i))))
	}
	return mustBuild(b, kb)
}

// BenchmarkKeyBuild keys an action with 100 source inputs.
func BenchmarkKeyBuild(b *testing.B) {
	for b.Loop() {
		benchSpec(b, "compile-main@1", 100)
	}
}

// BenchmarkLookupHit is a local hit: read, parse and accept a 100-output record.
func BenchmarkLookupHit(b *testing.B) {
	c, _, dir := benchCache(b)
	spec := benchSpec(b, "t@1", 1)
	out := benchTree(b, filepath.Join(dir, "out"), 100, 64)
	if _, err := c.StoreTree(context.Background(), spec, out, StoreOptions{}); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if r, err := c.Lookup(context.Background(), spec.Key, Want{}); r == nil || err != nil {
			b.Fatal(r, err)
		}
	}
}

// BenchmarkRestorableHit adds the blob presence check to a hit.
func BenchmarkRestorableHit(b *testing.B) {
	c, _, dir := benchCache(b)
	spec := benchSpec(b, "t@1", 1)
	out := benchTree(b, filepath.Join(dir, "out"), 100, 64)
	c.StoreTree(context.Background(), spec, out, StoreOptions{})
	for b.Loop() {
		if _, ok := c.Restorable(context.Background(), spec.Key, Want{}); !ok {
			b.Fatal("miss")
		}
	}
}

func BenchmarkLookupMiss(b *testing.B) {
	c, _, _ := benchCache(b)
	for b.Loop() {
		c.Lookup(context.Background(), keyA, Want{})
	}
}

// BenchmarkStoreTreeWarm stores a 500-file tree whose blobs are all already stored.
func BenchmarkStoreTreeWarm(b *testing.B) {
	c, _, dir := benchCache(b)
	out := benchTree(b, filepath.Join(dir, "out"), 500, 2048)
	spec := benchSpec(b, "t@1", 1)
	c.StoreTree(context.Background(), spec, out, StoreOptions{})
	for b.Loop() {
		if _, err := c.StoreTree(context.Background(), spec, out, StoreOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRestoreTree restores a 500-file tree into an empty directory, then over an identical
// one (the warm case: every output is hashed and left alone).
func BenchmarkRestoreTree(b *testing.B) {
	c, _, dir := benchCache(b)
	out := benchTree(b, filepath.Join(dir, "out"), 500, 2048)
	spec := benchSpec(b, "t@1", 1)
	r, err := c.StoreTree(context.Background(), spec, out, StoreOptions{})
	if err != nil {
		b.Fatal(err)
	}
	b.Run("cold", func(b *testing.B) {
		for i := 0; b.Loop(); i++ {
			dst := filepath.Join(dir, fmt.Sprint("cold", i))
			if ok, err := c.RestoreTree(context.Background(), r, dst, RestoreOptions{}); !ok || err != nil {
				b.Fatal(ok, err)
			}
		}
	})
	b.Run("identical", func(b *testing.B) {
		dst := filepath.Join(dir, "warm")
		c.RestoreTree(context.Background(), r, dst, RestoreOptions{})
		for b.Loop() {
			if ok, err := c.RestoreTree(context.Background(), r, dst, RestoreOptions{}); !ok || err != nil {
				b.Fatal(ok, err)
			}
		}
	})
}

// BenchmarkParse parses a 100-output record.
func BenchmarkParse(b *testing.B) {
	r := sampleRecord()
	for i := 0; i < 100; i++ {
		r.Outputs[fmt.Sprintf("p/C%d.class", i)] = BlobOutput(cas.Sum([]byte(fmt.Sprint(i))), 2048)
	}
	text, _ := r.MarshalText()
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		if _, err := Parse(text, keyA); err != nil {
			b.Fatal(err)
		}
	}
}
