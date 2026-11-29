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
	if n := render(&out, judge(bs, ms, 1, true)); n != 2 || !strings.Contains(out.String(), "LOSS to the Java-only jk") {
		t.Errorf("render: %d failed\n%s", n, out.String())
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
