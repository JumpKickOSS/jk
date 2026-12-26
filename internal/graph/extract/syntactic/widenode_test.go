package syntactic

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// A file broken from end to end parses to a node of 100,000 children. The walk over it takes time by
// their number, not by its square: that was 160 s for these 200 KB, which no parse limit counts.
func TestWalkOfAWideNodeIsLinear(t *testing.T) {
	const most = 20 * time.Second // a few tenths of a second; ten times that under -race
	src := []byte(strings.Repeat("({[(\n", 200<<10/5))
	for _, tc := range []struct {
		file string
		x    graph.Extractor
	}{
		{"g.js", NewJavaScript(Options{Deadline: time.Minute})},
		{"G.java", NewJava(Options{Deadline: time.Minute})},
	} {
		t.Run(tc.file, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			c0, ok := threadCPU()
			if !ok {
				t.Skip("this platform does not say a thread's CPU time")
			}
			f, err := tc.x.Extract(tc.file, src)
			c1, _ := threadCPU()
			if err != nil || !f.Files[0].Partial || f.Files[0].Stopped {
				t.Fatalf("err %v, partial %v, stopped %v: want a whole parse with errors", err, f.Files[0].Partial, f.Files[0].Stopped)
			}
			if c1-c0 > most {
				t.Errorf("%v of CPU, over %v", c1-c0, most)
			}
		})
	}
}
