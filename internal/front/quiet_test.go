package front

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// TestRefreshAfterABuildWaitsForTheNextJob: the refresh after a build (its graph's fact reports)
// does not start while a build-shaped job runs under the workspace, nor until quietFor after the
// last one ended, so the jk test right after a jk build runs alone.
func TestRefreshAfterABuildWaitsForTheNextJob(t *testing.T) {
	a := &anchorPush{}
	root := t.TempDir()
	a.jobStarted(root)
	a.jobEnded(root)                            // the build
	a.jobStarted(filepath.Join(root, "member")) // the test right after it, in a member
	done := make(chan time.Time)
	go func() {
		a.quietBefore(context.Background(), root)
		done <- time.Now()
	}()
	select {
	case <-done:
		t.Fatal("the refresh started while a job ran in the workspace")
	case <-time.After(3 * quietFor):
	}
	ended := time.Now()
	a.jobEnded(filepath.Join(root, "member"))
	select {
	case at := <-done:
		if at.Sub(ended) < quietFor-10*time.Millisecond {
			t.Errorf("the refresh started %v after the job ended, before %v of quiet", at.Sub(ended), quietFor)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh never started after the job ended")
	}
	// Another workspace's jobs do not hold it.
	other := t.TempDir()
	a.jobStarted(other)
	start := time.Now()
	a.quietBefore(context.Background(), root)
	if time.Since(start) > time.Second {
		t.Error("a job in another workspace held the refresh")
	}
}
