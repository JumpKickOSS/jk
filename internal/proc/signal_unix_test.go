//go:build !windows

package proc

import (
	"os/exec"
	"testing"
)

// A process a signal ended has the signal's one name on every Unix, the name a pack's
// outOfMemory gives (Node's heap-limit abort is "aborted": on macOS Go calls it "abort trap"); a
// process that exited has none.
func TestSignalNameIsTheSameOnEveryUnix(t *testing.T) {
	for _, tt := range []struct{ script, want string }{
		{"kill -ABRT $$", "aborted"},
		{"kill -KILL $$", "killed"},
		{"kill -TERM $$", "terminated"},
		{"kill -SEGV $$", "segmentation fault"},
		{"kill -TRAP $$", "trace/breakpoint trap"},
		{"exit 3", ""},
	} {
		t.Run(tt.script, func(t *testing.T) {
			cmd := exec.Command("/bin/sh", "-c", tt.script)
			_ = cmd.Run()
			if cmd.ProcessState == nil {
				t.Fatal("the shell did not run")
			}
			if got := signalName(cmd.ProcessState); got != tt.want {
				t.Errorf("signalName = %q, want %q", got, tt.want)
			}
		})
	}
}
