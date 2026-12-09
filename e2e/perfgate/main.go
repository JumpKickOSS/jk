// Command perfgate holds the e2e suite's metrics to e2e/perf-budgets.toml: it reads the JSON
// lines the suite wrote to $JK_E2E_METRICS and prints one row per budget (the measurement, the
// budget, the Java-only jk's reference, the load it was taken at), and exits 1 when a measurement
// is over its budget or a required one is missing.
//
//	go run ./e2e/perfgate [-budgets e2e/perf-budgets.toml] [-scale 1] [-required=false] [-measured] METRICS.jsonl...
//
// -measured prints only the rows of budgets the run measured, and those that fail (a required
// budget not measured), and counts the others in one line: one run measures a few of the file's
// budgets.
//
// JK_PERF_SCALE (or -scale) multiplies the walls' budgets and references, for a runner slower
// than the machine the budgets were set on. A metric measured more than once is judged by its
// smallest value (noise only ever adds).
//
// A budget with a tolerance holds the measurement to the Java-only jk's figure as well: above
// reference × (1 + tolerance) the gate fails ("over the Java-only jk"), not only reports a LOSS.
// The jvmtree.* budgets (TestJVMTree) are so: jkd's JVM tree may not use more memory than the
// Java-only jk's did for the same work.
//
// A budget with `against` and `ratio` is judged by the slower machine's own figures as well: the
// limit is the larger of max and ratio × the `against` metric when that was measured (a first Go
// build against go's own compile from the same cold cache, on the same runner).
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

type budget struct {
	Metric    string  `toml:"metric"`
	Max       float64 `toml:"max"`
	Reference float64 `toml:"reference"`
	Unit      string  `toml:"unit"`
	Required  bool    `toml:"required"`
	// Tolerance: the share over Reference that fails the gate (0: a measurement over Reference is
	// only reported as a loss).
	Tolerance float64 `toml:"tolerance"`
	// Against and Ratio: when the metric Against was measured, the limit is at least Ratio times
	// its value (the same work done without jk, on the same machine).
	Against string  `toml:"against"`
	Ratio   float64 `toml:"ratio"`
}

type measurement struct {
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
	Unit   string  `json:"unit"`
	Test   string  `json:"test"`
	Load   float64 `json:"load"`
}

// verdict is one budget's row.
type verdict struct {
	b     budget
	m     *measurement
	fail  string // why the gate fails on this row ("" when it does not)
	loss  bool   // above the Java-only jk's reference
	limit float64
	ref   float64
}

func readBudgets(r io.Reader) ([]budget, error) {
	var f struct {
		Budget []budget `toml:"budget"`
	}
	if err := toml.NewDecoder(r).Decode(&f); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, b := range f.Budget {
		if b.Metric == "" || b.Max <= 0 || b.Unit == "" {
			return nil, fmt.Errorf("budget %q: metric, max and unit are required", b.Metric)
		}
		if b.Tolerance < 0 || (b.Tolerance > 0 && b.Reference <= 0) {
			return nil, fmt.Errorf("budget %q: a tolerance needs a reference and must not be negative", b.Metric)
		}
		if (b.Against == "") != (b.Ratio == 0) || b.Ratio < 0 {
			return nil, fmt.Errorf("budget %q: against and a positive ratio go together", b.Metric)
		}
		if seen[b.Metric] {
			return nil, fmt.Errorf("budget %q twice", b.Metric)
		}
		seen[b.Metric] = true
	}
	return f.Budget, nil
}

func readMetrics(r io.Reader) ([]measurement, error) {
	var out []measurement
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		l := strings.TrimSpace(sc.Text())
		if l == "" {
			continue
		}
		var m measurement
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			return nil, fmt.Errorf("line %d: %v", n, err)
		}
		out = append(out, m)
	}
	return out, sc.Err()
}

// judge holds every measurement to its budget.
func judge(bs []budget, ms []measurement, scale float64, required bool) []verdict {
	best := map[string]*measurement{}
	for i := range ms {
		m := &ms[i]
		if b, ok := best[m.Metric]; !ok || m.Value < b.Value {
			best[m.Metric] = m
		}
	}
	var out []verdict
	for _, b := range bs {
		v := verdict{b: b, m: best[b.Metric], limit: b.Max, ref: b.Reference}
		if b.Unit == "s" {
			v.limit *= scale
			v.ref *= scale
		}
		if a := best[b.Against]; b.Against != "" && a != nil && a.Unit == b.Unit {
			v.limit = max(v.limit, b.Ratio*a.Value)
		}
		switch {
		case v.m == nil && b.Required && required:
			v.fail = "not measured"
		case v.m == nil:
		case v.m.Unit != b.Unit:
			v.fail = fmt.Sprintf("measured in %s, budgeted in %s", v.m.Unit, b.Unit)
		case v.m.Value > v.limit:
			v.fail = fmt.Sprintf("over budget by %.1f%%", 100*(v.m.Value-v.limit)/v.limit)
		case b.Tolerance > 0 && v.m.Value > v.ref*(1+b.Tolerance):
			v.fail = fmt.Sprintf("over the Java-only jk's figure by %.1f%% (tolerance %.0f%%)", 100*(v.m.Value-v.ref)/v.ref, 100*b.Tolerance)
		}
		v.loss = v.m != nil && v.ref > 0 && v.m.Value > v.ref
		out = append(out, v)
	}
	return out
}

// render prints one row per verdict and answers how many failed. measured leaves out the rows of
// budgets nothing measured that do not fail (a run measures a few of the file's budgets), counted
// in one line under the table.
func render(w io.Writer, vs []verdict, measured bool) (failed int) {
	fmt.Fprintln(w, "| metric | measured | budget | Java-only jk | load | verdict |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|")
	num := func(x float64, unit string) string {
		if x == 0 {
			return "—"
		}
		return strconv.FormatFloat(x, 'f', -1, 64) + " " + unit
	}
	unmeasured := 0
	for _, v := range vs {
		if measured && v.m == nil && v.fail == "" {
			unmeasured++
			continue
		}
		value, load, what := "—", "—", "ok"
		if v.m != nil {
			value = num(round(v.m.Value), v.b.Unit)
			load = strconv.FormatFloat(round(v.m.Load), 'f', 1, 64)
		} else {
			what = "not measured"
		}
		if v.loss {
			what = "LOSS to the Java-only jk"
		}
		if v.fail != "" {
			what = "FAIL: " + v.fail
			failed++
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s |\n", v.b.Metric, value, num(round(v.limit), v.b.Unit), num(round(v.ref), v.b.Unit), load, what)
	}
	if unmeasured > 0 {
		fmt.Fprintf(w, "\n%d other budgets were not measured by this run (perfgate without -measured lists them).\n", unmeasured)
	}
	return failed
}

func round(x float64) float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return f
}

func main() {
	budgets := flag.String("budgets", "e2e/perf-budgets.toml", "the budgets file")
	scale := flag.Float64("scale", 0, "multiply the walls' budgets (default $JK_PERF_SCALE, else 1)")
	required := flag.Bool("required", true, "fail on a required metric that was not measured (false: judge what was measured)")
	measured := flag.Bool("measured", false, "print only the measured rows and the failing ones, and count the rest")
	flag.Parse()
	if *scale == 0 {
		*scale = 1
		if s, err := strconv.ParseFloat(os.Getenv("JK_PERF_SCALE"), 64); err == nil && s > 0 {
			*scale = s
		}
	}
	f, err := os.Open(*budgets)
	if err != nil {
		fmt.Fprintln(os.Stderr, "perfgate:", err)
		os.Exit(2)
	}
	bs, err := readBudgets(f)
	f.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, "perfgate:", *budgets+":", err)
		os.Exit(2)
	}
	var ms []measurement
	for _, p := range flag.Args() {
		f, err := os.Open(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "perfgate:", err)
			os.Exit(2)
		}
		m, err := readMetrics(f)
		f.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, "perfgate:", p+":", err)
			os.Exit(2)
		}
		ms = append(ms, m...)
	}
	if n := render(os.Stdout, judge(bs, ms, *scale, *required), *measured); n > 0 {
		fmt.Fprintf(os.Stderr, "perfgate: %d budget(s) failed\n", n)
		os.Exit(1)
	}
}
