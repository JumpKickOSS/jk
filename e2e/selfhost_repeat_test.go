package e2e

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// The body edit after an idle-out is judged by the median of its runs: one run in another's burst
// of work passes the limit, a slowdown of the code fails it, and a memory peak in any run counts.
func TestRepeatedStepIsJudgedByItsMedian(t *testing.T) {
	b, err := os.ReadFile("perf-budgets.toml")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Budget []struct {
			Metric string
			Max    float64
		}
	}
	if err := toml.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	limit := 0.0
	for _, bd := range file.Budget {
		if bd.Metric == "selfhost.body-edit-after-idle.wall" {
			limit = bd.Max
		}
	}
	if limit <= 0 {
		t.Fatal("no budget for selfhost.body-edit-after-idle.wall")
	}
	good, slow := time.Duration(limit*0.7*float64(time.Second)), time.Duration(limit*1.1*float64(time.Second))
	for _, tc := range []struct {
		name  string
		walls []time.Duration
		over  bool
	}{
		{"quiet", []time.Duration{good, good + 1, good - 1}, false},
		{"a burst during the first", []time.Duration{3 * slow, good, good}, false},
		{"a burst during the last", []time.Duration{good, good, 3 * slow}, false},
		{"slower code", []time.Duration{slow, slow + 1, slow - 1}, true},
		{"slower code, one lucky run", []time.Duration{slow, good, slow}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			given := slices.Clone(tc.walls)
			wall, _ := repeated(tc.walls, nil)
			if over := wall.Seconds() > limit; over != tc.over {
				t.Errorf("median %v of %v: over the %v s limit %v, want %v", wall, tc.walls, limit, over, tc.over)
			}
			if !slices.Equal(given, tc.walls) {
				t.Errorf("the runs' order was lost: %v, was %v", tc.walls, given)
			}
		})
	}
	_, peak := repeated([]time.Duration{good, good, good}, []*treeSampler{
		{tree: 900, sum: map[string]int64{"jkd": 80}},
		{tree: 1000, sum: map[string]int64{"jkd": 70, "host": 500}},
		{tree: 800, sum: map[string]int64{"jkd": 90}},
	})
	if peak.tree != 1000 || peak.sum["jkd"] != 90 || peak.sum["host"] != 500 {
		t.Errorf("peaks %d %v, want the largest of the three", peak.tree, peak.sum)
	}
}
