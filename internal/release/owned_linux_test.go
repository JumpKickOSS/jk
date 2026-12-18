package release

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A directory swapped for a link out of the home while activations run never receives a write:
// every write goes through the root opened at the home's real path. 500 activations race a swapper
// of bin, versions and packs (Linux: the exchange is renameat2).
func TestActivationRaceSwapper(t *testing.T) {
	home := twoVersions(t)
	o := own(t, home)
	outside := t.TempDir()
	for _, d := range []string{"bin", "versions", "packs"} {
		if err := os.MkdirAll(filepath.Join(outside, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	// Each directory and a link to its namesake outside, exchanged in one step (renameat2), back and
	// forth: whatever an activation checked may be the link when it writes.
	for _, d := range []string{"bin", "versions", "packs"} {
		if err := os.Symlink(filepath.Join(outside, d), filepath.Join(home, d+".link")); err != nil {
			t.Fatal(err)
		}
	}
	exchange := func(d string) error {
		return unix.Renameat2(unix.AT_FDCWD, filepath.Join(home, d), unix.AT_FDCWD, filepath.Join(home, d+".link"), unix.RENAME_EXCHANGE)
	}
	if err := exchange("bin"); err != nil {
		t.Skipf("no RENAME_EXCHANGE here: %v", err)
	}
	_ = exchange("bin")
	go func() {
		defer wg.Done()
		for i := 0; !stop.Load(); i++ {
			d := []string{"bin", "versions", "packs"}[i%3]
			if exchange(d) != nil {
				continue
			}
			time.Sleep(time.Duration(i%7) * 40 * time.Microsecond)
			for exchange(d) != nil { // back, once the name is there again (packs is renamed in)
				time.Sleep(10 * time.Microsecond)
			}
			time.Sleep(time.Duration(5+i%4*10) * time.Millisecond)
		}
	}()
	ok, failed := 0, 0
	for i := range 500 {
		v := []string{"1.0.0", "1.0.1"}[i%2]
		_, _ = Recover(o) // what a kill or a refused write left
		if err := Activate(o, v, nil, nil); err == nil {
			ok++
		} else {
			if failed == 0 {
				t.Logf("refused, for one: %v", err)
			}
			failed++
		}
	}
	stop.Store(true)
	wg.Wait()
	var written []string
	_ = filepath.Walk(outside, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			written = append(written, p)
		}
		return nil
	})
	if len(written) > 0 {
		t.Fatalf("written outside the home through a swapped directory: %v", written)
	}
	if _, err := Recover(o); err != nil {
		t.Fatal(err)
	}
	if err := Activate(o, "1.0.1", nil, nil); err != nil {
		t.Fatalf("after the race: %v", err)
	}
	t.Logf("%d of 500 activations went through while the swapper ran, %d were refused", ok, failed)
	if ok == 0 || failed == 0 {
		t.Errorf("no race: %d through, %d refused", ok, failed)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk"))); string(b) != "jk 1.0.1" {
		t.Errorf("bin/jk %q", b)
	}
}
