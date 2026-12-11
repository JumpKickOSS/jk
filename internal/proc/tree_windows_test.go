package proc

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// What a daemon started, through this package or not, is gone when it stops and when it is
// killed: an orphan its child left (a go command's compile, once a cancelled listing killed the
// go command) no longer runs, nor holds its working directory, which can be removed at once.
func TestTrackedTreeEndsWithTheDaemon(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(t *testing.T, d *exec.Cmd, in io.Writer, out *bufio.Reader)
		// wait is how long the orphan may take to go once stop returns.
		wait time.Duration
	}{
		{"a clean stop", func(t *testing.T, d *exec.Cmd, in io.Writer, out *bufio.Reader) {
			fmt.Fprintln(in, "stop")
			if line, err := out.ReadString('\n'); line != "stopped\n" {
				t.Fatalf("the daemon said %q (%v)", line, err)
			}
		}, 0},
		{"a killed daemon", func(t *testing.T, d *exec.Cmd, in io.Writer, out *bufio.Reader) {
			_ = d.Process.Kill()
			_ = d.Wait()
		}, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "module")
			if err := os.Mkdir(work, 0o755); err != nil {
				t.Fatal(err)
			}
			argv, env := helper("tracker", filepath.Join(t.TempDir(), "children"), work)
			d := exec.Command(argv[0], argv[1:]...)
			d.Env = env
			in, err := d.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			pipe, err := d.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Start(); err != nil {
				t.Fatal(err)
			}
			out := bufio.NewReader(pipe)
			var orphan int
			line, err := out.ReadString('\n')
			if _, serr := fmt.Sscanf(line, "grandchild %d", &orphan); err != nil || serr != nil {
				_ = d.Process.Kill()
				t.Fatalf("the daemon said %q: %v %v", line, err, serr)
			}
			t.Cleanup(func() {
				in.Close()
				_ = d.Process.Kill()
				_ = d.Wait()
				_ = killTree(orphan)
			})
			if !ProcessAlive(orphan) {
				t.Fatal("the orphan is not running: nothing to end")
			}
			if err := os.Remove(work); err == nil {
				t.Fatal("removed the orphan's working directory while it runs: the test proves nothing here")
			}

			tc.stop(t, d, in, out)
			if !gone(orphan, tc.wait) {
				t.Fatalf("the orphan (pid %d) outlived its daemon's stop", orphan)
			}
			var rmErr error
			for deadline := time.Now().Add(tc.wait); ; time.Sleep(20 * time.Millisecond) {
				if rmErr = os.Remove(work); rmErr == nil || time.Now().After(deadline) {
					break
				}
			}
			if rmErr != nil {
				t.Errorf("the orphan's working directory is still held: %v", rmErr)
			}
		})
	}
}

func gone(pid int, within time.Duration) bool {
	for deadline := time.Now().Add(within); ; time.Sleep(10 * time.Millisecond) {
		if !ProcessAlive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}
