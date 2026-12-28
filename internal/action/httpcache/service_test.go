package httpcache_test

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
)

// The service docs/user/remote-cache.md offers holds what a writer uploads for a reader, takes
// nothing from the reader, and answers no one without a token.
func TestDocumentedService(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 on PATH")
	}
	if err := exec.Command(python, "-c", "").Run(); err != nil {
		t.Skipf("%s runs nothing (Windows' stand-in for the store's): %v", python, err)
	}
	cmd := exec.Command(python, filepath.FromSlash("../../../docs/user/remote-cache-server.py"), "--dir", t.TempDir(), "--listen", "127.0.0.1:0")
	cmd.Env = append(os.Environ(), "CACHE_WRITE_TOKEN=writer", "CACHE_READ_TOKEN=reader")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	_, url, ok := strings.Cut(strings.TrimSpace(line), " at ")
	if err != nil || !ok {
		t.Fatalf("it said %q: %v", line, err)
	}
	backend := func(token string, write bool) *httpcache.Backend {
		b, err := httpcache.New(httpcache.Config{URL: url, Write: write, Authorization: "Bearer " + token, Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out := t.TempDir()
	small, large := filepath.Join(out, "a.txt"), filepath.Join(out, "big.bin")
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<17) // past the size that goes inline
	if err := os.WriteFile(small, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(large, big, 0o644); err != nil {
		t.Fatal(err)
	}
	upload := func(token, name string) (done, failed int64) {
		a := newCache(t, backend(token, true), action.WithUploads(action.Namespaces{"test": true}))
		if _, err := a.StoreFiles(action.Uploading(ctx, true), spec(t, name), out, filesAt(small, large)); err != nil {
			t.Fatal(err)
		}
		_ = a.FlushUploads(ctx)
		return a.UploadStats()
	}
	if done, failed := upload("writer", "one"); done != 1 || failed != 0 {
		t.Fatalf("the writer: %d uploaded, %d failed", done, failed)
	}
	if done, _ := upload("reader", "two"); done != 0 {
		t.Error("the reader uploaded")
	}
	for _, tt := range []struct {
		token, name string
		hit         bool
	}{
		{"reader", "one", true},
		{"reader", "two", false},
		{"nobody", "one", false},
	} {
		c := newCache(t, backend(tt.token, false))
		rec, hit := c.Restorable(ctx, spec(t, tt.name).Key, action.Want{})
		if hit != tt.hit {
			t.Errorf("%s asks for %s: a hit %v, want %v", tt.token, tt.name, hit, tt.hit)
		}
		if !hit {
			continue
		}
		dst := t.TempDir()
		if _, err := c.RestoreMapped(ctx, rec, func(rel string) string { return filepath.Join(dst, rel) }); err != nil {
			t.Error(err)
		}
		if got, err := os.ReadFile(filepath.Join(dst, "big.bin")); !bytes.Equal(got, big) {
			t.Errorf("big.bin restored as %d bytes: %v", len(got), err)
		}
	}
}
