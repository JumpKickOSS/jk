package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

const testBudgets = `
[[budget]]
metric = "a.wall"
max = 10.0
unit = "s"
required = true
set = "2026-12-10: a series' worst 8 s × 1.25"

[[budget]]
metric = "b.peak"
max = 100
unit = "MiB"
set = "2026-12-10: a series' worst 80 MiB × 1.25"

[[budget]]
metric = "c.wall"
max = 1
unit = "s"
required = true
set = "2026-12-10: a series' worst 0.8 s × 1.25"

[[budget]]
metric = "d.wall"
max = 30.0
unit = "s"
against = "d.other.wall"
ratio = 1.0
set = "2026-12-10: a series' worst 24 s × 1.25; on a runner the other arm"
`

func mustBudgets(t *testing.T, s string) []budget {
	t.Helper()
	bs, err := readBudgets(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return bs
}

// Every verdict: ok, near, over, judged by max, by max × scale and by the ratio over the other arm,
// required and missing.
func TestJudge(t *testing.T) {
	bs := mustBudgets(t, testBudgets)
	for _, tt := range []struct {
		name     string
		metrics  string
		scale    float64
		required bool
		metric   string
		fail     string // a substring of the failure, "" for none
		near     bool
		limit    float64
		by       string
	}{
		{"ok", `{"metric":"a.wall","value":7,"unit":"s"}`, 1, true, "a.wall", "", false, 10, "max"},
		{"the smallest of two runs", `{"metric":"a.wall","value":12,"unit":"s"}` + "\n" + `{"metric":"a.wall","value":7,"unit":"s"}`, 1, true, "a.wall", "", false, 10, "max"},
		{"near at 90%", `{"metric":"a.wall","value":9,"unit":"s"}`, 1, true, "a.wall", "", true, 10, "max"},
		{"near just under the limit", `{"metric":"a.wall","value":10,"unit":"s"}`, 1, true, "a.wall", "", true, 10, "max"},
		{"just under near", `{"metric":"a.wall","value":8.99,"unit":"s"}`, 1, true, "a.wall", "", false, 10, "max"},
		{"over", `{"metric":"b.peak","value":150,"unit":"MiB"}`, 1, true, "b.peak", "over the limit by 50.0%", false, 100, "max"},
		{"wrong unit", `{"metric":"b.peak","value":1,"unit":"s"}`, 1, true, "b.peak", "measured in s", false, 100, "max"},
		{"required and missing", ``, 1, true, "c.wall", "not measured", false, 1, "max"},
		{"missing, -required=false", ``, 1, false, "c.wall", "", false, 1, "max"},
		{"not required, missing", ``, 1, true, "b.peak", "", false, 100, "max"},
		{"walls scale", `{"metric":"a.wall","value":12,"unit":"s"}`, 2, true, "a.wall", "", false, 20, "max × scale 2"},
		{"memory does not scale", `{"metric":"b.peak","value":150,"unit":"MiB"}`, 2, true, "b.peak", "over the limit", false, 100, "max"},
		{"judged by ratio, ok above max", `{"metric":"d.wall","value":50,"unit":"s"}` + "\n" + `{"metric":"d.other.wall","value":60,"unit":"s"}`, 1, true, "d.wall", "", false, 60, "ratio 1 × d.other.wall"},
		{"judged by ratio, over it under max", `{"metric":"d.wall","value":20,"unit":"s"}` + "\n" + `{"metric":"d.other.wall","value":16,"unit":"s"}`, 1, true, "d.wall", "over the limit by 25.0%", false, 16, "ratio 1 × d.other.wall"},
		{"judged by ratio, not scaled", `{"metric":"d.wall","value":20,"unit":"s"}` + "\n" + `{"metric":"d.other.wall","value":16,"unit":"s"}`, 3, true, "d.wall", "over the limit", false, 16, "ratio 1 × d.other.wall"},
		{"other arm not measured: max", `{"metric":"d.wall","value":20,"unit":"s"}`, 1, true, "d.wall", "", false, 30, "max"},
		{"other arm in another unit: max", `{"metric":"d.wall","value":20,"unit":"s"}` + "\n" + `{"metric":"d.other.wall","value":16,"unit":"ms"}`, 1, true, "d.wall", "", false, 30, "max"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ms, err := readMetrics(strings.NewReader(tt.metrics))
			if err != nil {
				t.Fatal(err)
			}
			var v *verdict
			for _, x := range judge(bs, ms, tt.scale, tt.required) {
				if x.b.Metric == tt.metric {
					v = &x
				}
			}
			if v == nil {
				t.Fatalf("no verdict for %s", tt.metric)
			}
			if (tt.fail == "") != (v.fail == "") || !strings.Contains(v.fail, tt.fail) {
				t.Errorf("fail %q, want %q", v.fail, tt.fail)
			}
			if v.near != tt.near || v.limit != tt.limit || v.by != tt.by {
				t.Errorf("near %v limit %v by %q; want near %v limit %v by %q", v.near, v.limit, v.by, tt.near, tt.limit, tt.by)
			}
		})
	}
}

// The table: the limit, what set it, the other arm beside ours, the room, the load (unknown where
// the suite read none, as on Windows, never 0.0), the verdict, and the summary line counting the near rows and the failures.
func TestRender(t *testing.T) {
	bs := mustBudgets(t, testBudgets)
	ms, err := readMetrics(strings.NewReader(`{"metric":"a.wall","value":9.5,"unit":"s","load":1.5}
{"metric":"b.peak","value":150,"unit":"MiB"}
{"metric":"d.wall","value":20,"unit":"s","load":0}
{"metric":"d.other.wall","value":40,"unit":"s"}
`))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	n := render(&out, judge(bs, ms, 1, true), false)
	if n != 2 {
		t.Errorf("%d failed, want 2 (b.peak over, c.wall missing)", n)
	}
	for _, w := range []string{
		"| a.wall | 9.5 s | 10 s | max | — | 5% | 1.5 | NEAR: 95% of the limit |",
		"| b.peak | 150 MiB | 100 MiB | max | — | -50% | unknown | FAIL: over the limit by 50.0% |",
		"| c.wall | — | 1 s | max | — | — | — | FAIL: not measured |",
		"| d.wall | 20 s | 40 s | ratio 1 × d.other.wall | 40 s | 50% | 0.0 | ok |",
		"perfgate: 3 measured, 1 near the limit (90% or more), 2 failed",
	} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("no %q in\n%s", w, out.String())
		}
	}
}

// -measured: the rows of measured budgets and failing ones, the rest counted in one line.
func TestRenderMeasured(t *testing.T) {
	bs := mustBudgets(t, testBudgets)
	ms, err := readMetrics(strings.NewReader(`{"metric":"a.wall","value":3,"unit":"s","load":2}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		measured bool
		want     []string
		absent   []string
	}{
		{"every row", false, []string{"| a.wall |", "| b.peak |", "| c.wall |", "| d.wall |"}, []string{"other budgets"}},
		{"measured only", true, []string{"| a.wall |", "| c.wall |", "FAIL: not measured", "2 other budgets were not measured", "perfgate: 1 measured, 0 near"}, []string{"| b.peak |", "| d.wall |"}},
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

// rounds writes a ratio's two arms measured together in rounds: each round's (this arm, other arm)
// values in seconds, this arm first in the even rounds and the other arm first in the odd ones
// (TestWallGoTiny's order).
func rounds(metric, against string, values ...[2]float64) string {
	var b strings.Builder
	for r, v := range values {
		mine, other := 0, 1
		if r%2 == 1 {
			mine, other = 1, 0
		}
		fmt.Fprintf(&b, `{"metric":%q,"value":%v,"unit":"s","test":"TestWall","round":%d,"order":%d,"load":30}`+"\n", metric, v[0], r, mine)
		fmt.Fprintf(&b, `{"metric":%q,"value":%v,"unit":"s","test":"TestWall","round":%d,"order":%d,"load":30}`+"\n", against, v[1], r, other)
	}
	return b.String()
}

// A ratio row measured in rounds is judged by the median of each round's ratio, never by the
// smallest of each arm taken from different rounds; without rounds (the self-host rows, measured
// once each), or when the rounds cannot be paired, by the smallest of each as before.
func TestJudgePairedRounds(t *testing.T) {
	const ratio = `
[[budget]]
metric = "go.wall"
max = 30.0
unit = "s"
against = "go.alone.wall"
ratio = 1.5
set = "2026-12-10: jk 1.0-1.4 times go alone"
`
	bs := mustBudgets(t, ratio)
	// CI's macOS runner (JK-4NQG7): the smallest of each arm, 11.35 from round 1 against 6.18
	// from round 0, read 1.84; the rounds read 2.79, 1.33 and 1.22.
	macos := rounds("go.wall", "go.alone.wall", [2]float64{17.249, 6.178}, [2]float64{11.346, 8.552}, [2]float64{13.380, 11.01})
	for _, tt := range []struct {
		name    string
		metrics string
		median  float64 // 0: not judged by rounds
		pairs   int
		fail    string
		near    bool
	}{
		{"the macOS runner's rounds: median 1.33", macos, 1.327, 3, "", false},
		{"a regression in every round fails", rounds("go.wall", "go.alone.wall", [2]float64{18, 10}, [2]float64{9, 5}, [2]float64{14.4, 8}), 1.8, 3, "paired ratio 1.80 over 1.5 by 20.0%", false},
		{"near", rounds("go.wall", "go.alone.wall", [2]float64{14, 10}, [2]float64{14.2, 10}, [2]float64{13, 10}), 1.4, 3, "", true},
		{"two rounds: the mean of both", rounds("go.wall", "go.alone.wall", [2]float64{12, 10}, [2]float64{14, 10}), 1.3, 2, "", false},
		{"a round with one arm only is left out", rounds("go.wall", "go.alone.wall", [2]float64{12, 10}, [2]float64{13, 10}) +
			`{"metric":"go.wall","value":40,"unit":"s","test":"TestWall","round":2,"order":0}`, 1.25, 2, "", false},
		{"no rounds: the smallest of each", `{"metric":"go.wall","value":11.346,"unit":"s"}
{"metric":"go.alone.wall","value":6.178,"unit":"s"}`, 0, 0, "over the limit by 22.4%", false},
		{"one arm outside rounds: the smallest of each", macos + `{"metric":"go.alone.wall","value":20,"unit":"s"}`, 0, 0, "over the limit", false},
		{"a round measured twice (two runs given together): the smallest of each", macos + macos, 0, 0, "over the limit", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ms, err := readMetrics(strings.NewReader(tt.metrics))
			if err != nil {
				t.Fatal(err)
			}
			v := judge(bs, ms, 1, true)[0]
			if len(v.pairs) != tt.pairs {
				t.Fatalf("%d pairs, want %d", len(v.pairs), tt.pairs)
			}
			if tt.pairs > 0 && (v.median < tt.median-0.005 || v.median > tt.median+0.005) {
				t.Errorf("median %.3f, want %.3f", v.median, tt.median)
			}
			if (tt.fail == "") != (v.fail == "") || !strings.Contains(v.fail, tt.fail) {
				t.Errorf("fail %q, want %q", v.fail, tt.fail)
			}
			if v.near != tt.near {
				t.Errorf("near %v, want %v", v.near, tt.near)
			}
		})
	}

	// The row says the paired figure, how many rounds, each round's ratio and order, and the
	// median round's arms and load.
	ms, err := readMetrics(strings.NewReader(macos))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if n := render(&out, judge(bs, ms, 1, true), false); n != 0 {
		t.Errorf("%d failed, want 0:\n%s", n, out.String())
	}
	want := "| go.wall | 1.33× (11.35 s) | 1.5× | ratio 1.5 × go.alone.wall, median of 3 paired rounds: 1.33 " +
		"(round 0 17.25 s / 6.18 s = 2.79, this arm first; round 1 11.35 s / 8.55 s = 1.33, other arm first; round 2 13.38 s / 11.01 s = 1.22, this arm first) " +
		"| 8.55 s | 12% | 30.0 | ok |"
	if !strings.Contains(out.String(), want) {
		t.Errorf("no\n%s\nin\n%s", want, out.String())
	}
}

func TestReadBudgets(t *testing.T) {
	const set = "set = \"2026-12-10: why\"\n"
	for _, tt := range []struct {
		name, file, err string
	}{
		{"whole", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\n" + set, ""},
		{"no max", "[[budget]]\nmetric = \"x\"\nunit = \"s\"\n" + set, "metric, max and unit"},
		{"against without a ratio", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\nagainst = \"y\"\n" + set, "against and a positive ratio"},
		{"no reason", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\n", "set must read"},
		{"a reason without a date", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\nset = \"tightened\"\n", "set must read"},
		{"a date without a basis", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\nset = \"2026-12-10: \"\n", "set must read"},
		{"no such date", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\nset = \"2026-13-10: why\"\n", "set's date"},
		{"the static reference is gone", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\nreference = 0.5\n" + set, "does not know"},
		{"twice", "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\n" + set + "[[budget]]\nmetric = \"x\"\nmax = 1.0\nunit = \"s\"\n" + set, "twice"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := readBudgets(strings.NewReader(tt.file))
			if (err == nil) != (tt.err == "") || (err != nil && !strings.Contains(err.Error(), tt.err)) {
				t.Errorf("err %v, want %q", err, tt.err)
			}
		})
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
}

// fakeHistory is a repository's history of the budgets file: per commit, its files and the
// budgets file's content after it (absent: unchanged from the parent).
type fakeHistory struct {
	order   []string
	changed map[string][]string
	body    map[string]string
}

func (h fakeHistory) at(rev string) (string, bool) {
	if strings.HasSuffix(rev, "^") {
		c := strings.TrimSuffix(rev, "^")
		for i, o := range h.order {
			if o == c {
				if i == 0 {
					return "", false
				}
				return h.at(h.order[i-1])
			}
		}
		return "", false
	}
	for i := len(h.order) - 1; i >= 0; i-- {
		if h.order[i] != rev {
			continue
		}
		for j := i; j >= 0; j-- {
			if b, ok := h.body[h.order[j]]; ok {
				return b, true
			}
		}
	}
	return "", false
}

func (h fakeHistory) show(rev, _ string) ([]byte, bool, error) {
	b, ok := h.at(rev)
	return []byte(b), ok, nil
}

func (h fakeHistory) commits(base string) ([]string, error) {
	for i, o := range h.order {
		if o == base {
			return h.order[i+1:], nil
		}
	}
	return nil, fmt.Errorf("no %s", base)
}

func (h fakeHistory) files(c string) ([]string, error) { return h.changed[c], nil }

func file(max, ratio float64, set string) string {
	return fmt.Sprintf("[[budget]]\nmetric = \"x.wall\"\nmax = %v\nunit = \"s\"\nagainst = \"y.wall\"\nratio = %v\nset = %q\n", max, ratio, set)
}

// A limit moves only in a commit of its own (the budgets file and e2e/BENCH.md) and with a new
// reason; a tightening is held the same way as a raise.
func TestCheckMoves(t *testing.T) {
	const p = "e2e/perf-budgets.toml"
	base := file(10, 1, "2026-12-10: series worst 8 s")
	for _, tt := range []struct {
		name  string
		h     fakeHistory
		cur   string // the working file; "" for the tip's
		wants []string
	}{
		{"no change", fakeHistory{order: []string{"b", "c1"}, changed: map[string][]string{"c1": {"internal/pack/x.go"}}, body: map[string]string{"b": base}}, "", nil},
		{"a raise alone, with its reason", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p, "e2e/BENCH.md"}},
			body:    map[string]string{"b": base, "c1": file(12, 1, "2026-12-11: raise for X, +1.5 s measured")}}, "", nil},
		{"a tightening alone, with its reason", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p}},
			body:    map[string]string{"b": base, "c1": file(9, 1, "2026-12-20: series of 2026-12-20, worst 7 s")}}, "", nil},
		{"a raise with the feature's code", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p, "internal/pack/x.go"}},
			body:    map[string]string{"b": base, "c1": file(12, 1, "2026-12-11: raise for X")}}, "", []string{"commit c1 moves the limits of x.wall and also changes internal/pack/x.go"}},
		{"a raise with the old reason", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p}},
			body:    map[string]string{"b": base, "c1": file(12, 1, "2026-12-10: series worst 8 s")}}, "", []string{"since b: the limits of x.wall moved", "commit c1: the limits of x.wall moved"}},
		{"a ratio moved quietly", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p}},
			body:    map[string]string{"b": base, "c1": file(10, 1.5, "2026-12-10: series worst 8 s")}}, "", []string{"since b: the limits of x.wall moved", "commit c1: the limits of x.wall moved"}},
		{"reason only, with code", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p, "internal/pack/x.go"}},
			body:    map[string]string{"b": base, "c1": file(10, 1, "2026-12-10: series worst 8.0 s")}}, "", nil},
		{"uncommitted quiet move", fakeHistory{order: []string{"b"}, body: map[string]string{"b": base}}, file(20, 1, "2026-12-10: series worst 8 s"), []string{"since b: the limits of x.wall moved"}},
		{"a budget added with code", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p, "e2e/x_test.go"}},
			body:    map[string]string{"b": base, "c1": base + "[[budget]]\nmetric = \"z.wall\"\nmax = 1.0\nunit = \"s\"\nset = \"2026-12-11: new\"\n"}}, "", []string{"z.wall (added) and also changes e2e/x_test.go"}},
		{"a budget removed with code", fakeHistory{order: []string{"b", "c1"},
			changed: map[string][]string{"c1": {p, "e2e/x_test.go"}},
			body:    map[string]string{"b": base, "c1": "# none\n"}}, "", []string{"x.wall (removed) and also changes e2e/x_test.go"}},
		{"the move is in an earlier commit than the code", fakeHistory{order: []string{"b", "c1", "c2"},
			changed: map[string][]string{"c1": {p}, "c2": {"internal/pack/x.go"}},
			body:    map[string]string{"b": base, "c1": file(12, 1, "2026-12-11: raise for X")}}, "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cur := tt.cur
			if cur == "" {
				cur, _ = tt.h.at(tt.h.order[len(tt.h.order)-1])
			}
			got := checkMoves(tt.h, "b", p, []byte(cur))
			if len(got) != len(tt.wants) {
				t.Fatalf("got %q, want %d problems like %q", got, len(tt.wants), tt.wants)
			}
			for i, w := range tt.wants {
				if !strings.Contains(got[i], w) {
					t.Errorf("problem %d: %q, want %q", i, got[i], w)
				}
			}
		})
	}
}
