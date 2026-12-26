package front

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/protocol"
)

// A verdict whose anchor check outlasts its wait says so and names the file its result will be in;
// one whose check was given up says that; neither reads as "nothing is stale".
func TestVerdictSaysTheAnchorCheckIsNotDone(t *testing.T) {
	root := t.TempDir()
	svc := graphsvc.New(graphsvc.Config{StateDir: t.TempDir()}, &countingSource{root: root})
	t.Cleanup(func() { svc.Close() })
	a := newAnchorPush(anchors.NewService(t.TempDir()), svc)
	a.wait = time.Millisecond
	rec := &journal.Record{Workspace: root, BuildNumber: 7, Job: 9, Verb: "build", Status: protocol.JobSucceeded}
	latest := filepath.Join(root, "target", journal.ResultsFile)
	r := &pushRun{done: make(chan struct{}), started: true, active: true, own: filepath.Join(t.TempDir(), journal.ResultsFile), latest: latest}
	a.runs[runKey(rec)] = r
	want := "Stale anchors are still being checked: read " + filepath.Join(root, "target", anchorsFile) + " for build #7's result\n"
	for _, form := range []callform.Form{callform.MCP, callform.CLI} {
		if got := a.forRun(rec, nil, form); got != want {
			t.Errorf("still running: %q, want %q", got, want)
		}
	}

	// The check itself ends by its own bound, and says it did not finish.
	a.limit = time.Nanosecond
	gone := &pushRun{active: true}
	a.compute(&journal.Record{Workspace: filepath.Join(root, "gone")}, gone, nil)
	if gone.checked || gone.text != notFinished || gone.cli != notFinished {
		t.Errorf("given up: checked %v, %q", gone.checked, gone.text)
	}
	if anchorLimit <= anchorWait {
		t.Error("the check ends with the verdict's wait: the file it names never gets its result")
	}
}

// What is kept beside a workspace's graph goes when the graph is deleted.
func TestForgetGraph(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	as := anchors.NewService(state)
	f := &Front{anchors: as, push: newAnchorPush(as, nil), graphs: &graphs{tests: newTestCompiles(nil, nil, nil, nil), fresh: newFreshener(nil, nil, nil, nil)}}
	for _, r := range []string{root, root + "-other"} {
		as.OnRefresh(r, linkFiles(t, map[string]string{".env": "APP_PORT=1\n", "Dockerfile": "FROM a\nCMD serve $APP_PORT\n"}),
			linkFiles(t, map[string]string{".env": "SERVER_PORT=1\n", "Dockerfile": "FROM a\nCMD serve $APP_PORT\n"}), []string{".env"})
		if len(as.Places(r)) == 0 {
			t.Fatal("no stale place to forget")
		}
		f.push.written = map[string]writtenRun{r: {}}
		f.graphs.tests.runs[r] = &testRun{ended: time.Now()}
		f.graphs.fresh.runs[r] = &freshRun{}
		f.graphs.fresh.walls[wallKey(r, []string{"a"})] = time.Second
	}
	f.push.written[root] = writtenRun{}
	f.forgetGraph(root)
	left, err := os.ReadDir(filepath.Join(state, "anchors"))
	if err != nil || len(left) != 1 {
		t.Errorf("%d record files left (%v), want the other workspace's", len(left), err)
	}
	if n := len(as.Places(root)); n != 0 {
		t.Errorf("%d places still known", n)
	}
	if len(f.push.written) != 1 || len(f.graphs.tests.runs) != 1 || len(f.graphs.fresh.runs) != 1 || len(f.graphs.fresh.walls) != 1 {
		t.Errorf("left: %d written, %d test compiles, %d compiles, %d walls; want the other workspace's one each",
			len(f.push.written), len(f.graphs.tests.runs), len(f.graphs.fresh.runs), len(f.graphs.fresh.walls))
	}
	for k := range f.graphs.fresh.walls {
		if !strings.HasPrefix(k, root+"-other") {
			t.Errorf("the wrong workspace was forgotten: %q", k)
		}
	}
}
