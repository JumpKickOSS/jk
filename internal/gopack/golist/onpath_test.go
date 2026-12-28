package golist

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestBinDir(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"go", ""},
		{filepath.FromSlash("/opt/go/bin/go"), filepath.FromSlash("/opt/go/bin")},
	}
	for _, tt := range tests {
		if got := binDir(tt.in); got != tt.want {
			t.Errorf("binDir(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// Loads of two installs at once each start their own go, and PATH is as it was after them.
func TestOnPathKeepsInstallsApart(t *testing.T) {
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	install := func() string {
		bin := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(bin, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	onPath, other := install(), install()
	path := filepath.Dir(onPath)
	t.Setenv("PATH", path)
	var wg sync.WaitGroup
	for i := range 200 {
		goBin := onPath
		if i%2 == 1 {
			goBin = other
		}
		wg.Go(func() {
			_ = OnPath(goBin, func() error {
				for range 20 {
					if got, err := exec.LookPath("go"); err != nil || got != goBin {
						t.Errorf("a load of %s starts %s (%v)", goBin, got, err)
						return nil
					}
				}
				return nil
			})
		})
	}
	wg.Wait()
	if got := os.Getenv("PATH"); got != path {
		t.Errorf("PATH is %q after the loads, was %q", got, path)
	}
}
