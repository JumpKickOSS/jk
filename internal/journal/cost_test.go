package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// writeTranscript writes a details file of n diagnostics, numbered from 0.
func writeTranscript(t testing.TB, n int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), DetailsFile)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriter(f)
	for i := range n {
		fmt.Fprintf(w, `{"type":"diagnostic","job":1,"seq":%d,"diagnostic":{"severity":"warning","message":"line %d"}}`+"\n", i, i)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// The cost of one page is the transcript's length, whatever the cursor.
func BenchmarkDetailsPage(b *testing.B) {
	path := writeTranscript(b, 300_000)
	for _, next := range []int{0, 20_000, 60_000} {
		b.Run(fmt.Sprint("next=", next), func(b *testing.B) {
			for b.Loop() {
				if p, err := ReadDetails(path, DetailsQuery{Next: next}); err != nil || p.Count != 300_000 {
					b.Fatal(p, err)
				}
			}
		})
	}
}

// stepHistory writes a workspace's step history of runs runs of steps steps each.
func stepHistory(t testing.TB, j *Journal, dir string, runs, steps int) *wsState {
	t.Helper()
	ws, err := j.workspace(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for b := range runs {
		run := StepRun{Build: int64(b + 1), At: int64(b), Shape: "default"}
		for s := range steps {
			run.Steps = append(run.Steps, StepSample{Member: fmt.Sprint("libs/m", s), Step: "compile", Kind: "toy:compile", Status: "succeeded", DurationMs: 12})
		}
		l, err := json.Marshal(&run)
		if err != nil {
			t.Fatal(err)
		}
		out = append(append(out, l...), '\n')
	}
	if err := os.WriteFile(filepath.Join(j.wsDir(ws.key), stepHistoryFile), out, 0o600); err != nil {
		t.Fatal(err)
	}
	return ws
}

func BenchmarkStepHistory(b *testing.B) {
	for _, steps := range []int{200, 1000} {
		j, err := Open(b.TempDir(), Options{})
		if err != nil {
			b.Fatal(err)
		}
		dir := "/bench/ws"
		stepHistory(b, j, dir, 120, steps)
		b.Run(fmt.Sprint("newest20/steps=", steps), func(b *testing.B) {
			for b.Loop() {
				if r := j.StepRuns(dir, 20); len(r) != 20 || r[0].Build != 120 {
					b.Fatal(len(r))
				}
			}
		})
		b.Run(fmt.Sprint("append/steps=", steps), func(b *testing.B) {
			for b.Loop() {
				b.StopTimer()
				ws := stepHistory(b, j, dir, 119, steps)
				b.StartTimer()
				if err := j.appendStepHistory(ws, oneStep(121)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// oneStep is a finished run's record of one step.
func oneStep(build int64) *Record {
	return &Record{BuildNumber: build, FinishedAt: build, Status: protocol.JobSucceeded,
		Members: []MemberRecord{{Member: ".", Steps: []StepRecord{{Step: "compile", Status: "succeeded", DurationMs: 5}}}}}
}
