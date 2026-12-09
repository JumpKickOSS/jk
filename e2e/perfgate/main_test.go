package main

import (
	"os"
	"strings"
	"testing"
)

func TestJudge(t *testing.T) {
	bs, err := readBudgets(strings.NewReader(`
[[budget]]
metric = "a.wall"
max = 10.0
reference = 5.0
unit = "s"
required = true

[[budget]]
metric = "b.peak"
max = 100
unit = "MiB"

[[budget]]
metric = "c.wall"
max = 1
unit = "s"
required = true
`))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := readMetrics(strings.NewReader(`{"metric":"a.wall","value":12,"unit":"s","load":3}
{"metric":"a.wall","value":7,"unit":"s","load":1}
{"metric":"b.peak","value":150,"unit":"MiB"}
`))
	if err != nil {
		t.Fatal(err)
	}
	vs := judge(bs, ms, 1, true)
	if vs[0].fail != "" || !vs[0].loss || vs[0].m.Value != 7 {
		t.Errorf("a.wall: the smallest of two runs, under budget, over the reference: %+v", vs[0])
	}
	if !strings.Contains(vs[1].fail, "over budget by 50.0%") {
		t.Errorf("b.peak: %+v", vs[1])
	}
	if vs[2].fail != "not measured" {
		t.Errorf("c.wall: %+v", vs[2])
	}
	if vs := judge(bs, ms, 1, false); vs[2].fail != "" {
		t.Errorf("-required=false: %+v", vs[2])
	}
	// The walls scale, memory does not.
	vs = judge(bs, ms, 2, true)
	if vs[0].loss || vs[1].fail == "" {
		t.Errorf("scaled: %+v %+v", vs[0], vs[1])
	}
	var out strings.Builder
	if n := render(&out, judge(bs, ms, 1, true), false); n != 2 || !strings.Contains(out.String(), "LOSS to the Java-only jk") {
		t.Errorf("render: %d failed\n%s", n, out.String())
	}
}

// A budget with a tolerance fails above the Java-only jk's figure by more than it, and only
// reports a loss within it.
// A budget against another metric: the limit is the larger of max and ratio × that metric.
func TestJudgeAgainst(t *testing.T) {
	bs, err := readBudgets(strings.NewReader(`
[[budget]]
metric = "first.wall"
max = 30.0
unit = "s"
against = "alone.wall"
ratio = 1.5
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		metrics string
		fail    bool
		limit   float64
	}{
		{`{"metric":"first.wall","value":50,"unit":"s"}`, true, 30},
		{`{"metric":"first.wall","value":50,"unit":"s"}` + "\n" + `{"metric":"alone.wall","value":40,"unit":"s"}`, false, 60},
		{`{"metric":"first.wall","value":50,"unit":"s"}` + "\n" + `{"metric":"alone.wall","value":20,"unit":"s"}`, true, 30},
		{`{"metric":"first.wall","value":20,"unit":"s"}` + "\n" + `{"metric":"alone.wall","value":5,"unit":"s"}`, false, 30},
	} {
		ms, err := readMetrics(strings.NewReader(tt.metrics))
		if err != nil {
			t.Fatal(err)
		}
		v := judge(bs, ms, 1, true)[0]
		if (v.fail != "") != tt.fail || v.limit != tt.limit {
			t.Errorf("%s: fail %q, limit %v; want fail %v, limit %v", tt.metrics, v.fail, v.limit, tt.fail, tt.limit)
		}
	}
	if _, err := readBudgets(strings.NewReader("[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\nagainst = \"y\"\n")); err == nil {
		t.Error("against without a ratio was accepted")
	}
}

func TestJudgeTolerance(t *testing.T) {
	bs, err := readBudgets(strings.NewReader(`
[[budget]]
metric = "jvmtree.x.jvm-peak"
max = 10000
reference = 1000
tolerance = 0.05
unit = "MiB"
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		v          float64
		fail, loss bool
	}{{990, false, false}, {1040, false, true}, {1060, true, true}} {
		vs := judge(bs, []measurement{{Metric: "jvmtree.x.jvm-peak", Value: c.v, Unit: "MiB"}}, 1, true)
		if (vs[0].fail != "") != c.fail || vs[0].loss != c.loss {
			t.Errorf("%v: fail %q loss %v, want fail %v loss %v", c.v, vs[0].fail, vs[0].loss, c.fail, c.loss)
		}
	}
	if _, err := readBudgets(strings.NewReader("[[budget]]\nmetric = \"y\"\nmax = 1\nunit = \"s\"\ntolerance = 0.1\n")); err == nil {
		t.Error("a tolerance without a reference was accepted")
	}
}

func TestBudgetsFile(t *testing.T) {
	f, err := os.Open("../perf-budgets.toml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bs, err := readBudgets(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) < 5 {
		t.Errorf("%d budgets", len(bs))
	}
	if _, err := readBudgets(strings.NewReader("[[budget]]\nmetric = \"x\"\n")); err == nil {
		t.Error("a budget without max was accepted")
	}
}

// -measured: the rows of measured budgets and failing ones, the rest counted in one line.
func TestRenderMeasured(t *testing.T) {
	bs, err := readBudgets(strings.NewReader(`
[[budget]]
metric = "measured.wall"
max = 10.0
unit = "s"

[[budget]]
metric = "idle.wall"
max = 10.0
unit = "s"

[[budget]]
metric = "idle.peak"
max = 100
unit = "MiB"

[[budget]]
metric = "missing.wall"
max = 1.0
unit = "s"
required = true
`))
	if err != nil {
		t.Fatal(err)
	}
	ms, err := readMetrics(strings.NewReader(`{"metric":"measured.wall","value":3,"unit":"s","load":2}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		measured bool
		want     []string
		absent   []string
	}{
		{"every row", false, []string{"| measured.wall |", "| idle.wall |", "| idle.peak |", "| missing.wall |"}, []string{"other budgets"}},
		{"measured only", true, []string{"| measured.wall |", "| missing.wall |", "FAIL: not measured", "2 other budgets were not measured"}, []string{"| idle.wall |", "| idle.peak |"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			if n := render(&out, judge(bs, ms, 1, true), tt.measured); n != 1 {
				t.Errorf("%d failed, want 1", n)
			}
			for _, w := range tt.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("no %q in\n%s", w, out.String())
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(out.String(), a) {
					t.Errorf("%q in\n%s", a, out.String())
				}
			}
		})
	}
}
