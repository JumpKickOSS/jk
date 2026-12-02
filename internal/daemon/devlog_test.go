package daemon

import (
	"context"
	"fmt"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A dev session's job lets its builds' events and its processes' lines go past the cap, as any
// job lets output go, and keeps the session's own lifecycle: a late attacher (an IDE joining a
// session that has rebuilt for hours) still sees which processes run and that the session was
// ready. Another verb's structural events all stay.
func TestDevJobLetsItsBuildsGo(t *testing.T) {
	old := maxJobOutputBytes
	maxJobOutputBytes = 16 << 10
	t.Cleanup(func() { maxJobOutputBytes = old })
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			emit(&protocol.SidecarStarted{Name: "db", Pid: 7})
			for i := 0; i < 2000; i++ {
				emit(&protocol.Note{Text: fmt.Sprint("build ", i, " done")})
				emit(&protocol.AppOutput{Stream: "stdout", Line: "a line of the app"})
			}
			emit(&protocol.AppStarted{Pid: 8})
			emit(&protocol.DevReady{URL: "http://localhost:8080"})
			return protocol.JobOutcome{}, nil
		})
	})
	c := h.dial()
	held := func(verb string) (notes int, kept map[string]bool) {
		out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "o", Verb: verb, Dir: "/w", Detach: true})
		<-h.d.Job(out.Job).Done()
		raws, _ := h.d.Job(out.Job).Events(0, 0)
		kept = map[string]bool{}
		for _, raw := range raws {
			e, err := protocol.DecodeJobEvent(raw)
			if err != nil {
				t.Fatal(err)
			}
			kept[e.EventType()] = true
			if _, ok := e.(*protocol.Note); ok {
				notes++
			}
		}
		return notes, kept
	}
	notes, kept := held(protocol.VerbDev)
	if notes >= 2000 || !kept[protocol.EvSidecarStarted] || !kept[protocol.EvAppStarted] || !kept[protocol.EvDevReady] || !kept[protocol.EvJobFinished] {
		t.Fatalf("dev job kept %d notes and %v", notes, kept)
	}
	if notes, _ := held("build"); notes != 2000 {
		t.Fatalf("a build job kept %d of its 2000 notes", notes)
	}
}
