package pipeline

import (
	"os"
	"os/exec"
	"runtime"
	"testing"

	"jumpkick.build/jk/internal/journal"
)

// The journal must be told which daemons are alive, or a successor recovers (and corrupts) the
// runs of a predecessor still draining them (review C9).
func TestJournalOptionsTellALivePredecessor(t *testing.T) {
	o := journalOptions(t.TempDir())
	if o.OwnerAlive == nil {
		t.Fatal("no OwnerAlive: a successor would recover a live predecessor's runs")
	}
	if runtime.GOOS == "linux" && o.ProcessStart == "" {
		t.Error("no process start recorded")
	}
	self := journal.Owner{Instance: "x", PID: os.Getpid(), Start: o.ProcessStart}
	if !o.OwnerAlive(self) {
		t.Error("this process reads dead")
	}
	if o.ProcessStart != "" {
		reused := self
		reused.Start += "1" // the pid now names a later process
		if o.OwnerAlive(reused) {
			t.Error("a reused pid reads alive")
		}
	}
	exe, _ := os.Executable()
	c := exec.Command(exe, "-test.run=^$")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	if o.OwnerAlive(journal.Owner{Instance: "y", PID: c.Process.Pid}) {
		t.Error("an exited process reads alive")
	}
}
