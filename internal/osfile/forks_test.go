//go:build unix

package osfile

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// TestForksDone: a program written while other goroutines start processes runs at once.
func TestForksDone(t *testing.T) {
	src, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true")
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var others sync.WaitGroup
	defer others.Wait()
	defer close(stop)
	for range 8 {
		others.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command(src).Run()
				}
			}
		})
	}
	dir := t.TempDir()
	for i := range 300 {
		p := filepath.Join(dir, "true")
		tmp := p + ".new"
		if err := os.WriteFile(tmp, b, 0o755); err != nil {
			t.Fatal(err)
		}
		ForksDone()
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command(p).Run(); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
}
