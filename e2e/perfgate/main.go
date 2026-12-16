// Command perfgate holds the e2e suite's metrics to e2e/perf-budgets.toml: it reads the JSON
// lines the suite wrote to $JK_E2E_METRICS and prints one row per budget (the measurement, its
// limit and what set it, the other arm's figure where the run measured one, the room left, the
// load it was taken at, "unknown" where the suite could not read one), then a summary line, and exits 1 when a measurement is over its limit or
// a required one is missing.
//
//	go run ./e2e/perfgate [-budgets e2e/perf-budgets.toml] [-scale 1] [-required=false] [-measured] METRICS.jsonl...
//	go run ./e2e/perfgate -moves <base> [-budgets e2e/perf-budgets.toml]
//
// The limit. A budget with `against` and `ratio` whose other arm the run measured (the same work
// done by the Java-only jk, or by go alone, on the same machine in the same job) is judged by
// ratio × that figure: a slow runner is anchored to its own arm. Otherwise the limit is `max`,
// for a wall multiplied by JK_PERF_SCALE (or -scale), for a runner slower than the machine the
// budgets were set on. The verdict names the one it judged by. A metric measured more than once is
// judged by its smallest value (noise only ever adds), except a ratio row whose two arms were
// measured together in rounds (each record names its round): it is judged by the median of the
// rounds' ratios, each round's arm against the other arm of the same round, since the smallest of
// each arm can come from different rounds and set a lucky moment of one against an unlucky one of
// the other (JK-4NQG7: 11.35 s from round 1 against 6.18 s from round 0 on a runner whose rounds
// read 2.79, 1.33 and 1.22). A measurement at or above 90% of its limit
// is marked near (not a failure), and the summary line counts those.
//
// -measured prints only the rows of budgets the run measured, and those that fail (a required
// budget not measured), and counts the others in one line: one run measures a few of the file's
// budgets.
//
// -moves holds the file to how a limit moves: against <base> (the merge base with HEAD is taken),
// a budget whose max, ratio or against differs while its `set` reason does not fails, and so does a
// commit since the base that moves a limit (or adds or removes a budget) and changes any file but
// the budgets file and e2e/BENCH.md. Run from the repository root.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

type budget struct {
	Metric   string  `toml:"metric"`
	Max      float64 `toml:"max"`
	Unit     string  `toml:"unit"`
	Required bool    `toml:"required"`
	// Against and Ratio: when the metric Against was measured, the limit is Ratio times its value
	// (the same work done without jkd, on the same machine) instead of Max.
	Against string  `toml:"against"`
	Ratio   float64 `toml:"ratio"`
	// Set is the limit's dated reason: "YYYY-MM-DD: " and the basis (a series' worst value, or the
	// feature a raise pays for and its measured cost).
	Set string `toml:"set"`
}

// near is the share of its limit at which a measurement is marked near it.
const near = 0.9

var setDate = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}): \S`)

type measurement struct {
	Metric string   `json:"metric"`
	Value  float64  `json:"value"`
	Unit   string   `json:"unit"`
	Test   string   `json:"test"`
	Load   *float64 `json:"load"` // nil where the OS gives no load average (Windows): unknown, not 0
	// Round and Order: the measured round, and the arm's place in it (0 first), for the two arms of
	// a ratio measured together; nil for a measurement taken alone.
	Round *int `json:"round"`
	Order *int `json:"order"`
}

// pair is one round of a ratio row: its metric's measurement and the other arm's, taken together.
type pair struct {
	round  int
	m, arm *measurement
	ratio  float64
	order  string // "this arm first", "other arm first", "" when the records say no order
}

// verdict is one budget's row.
type verdict struct {
	b     budget
	m     *measurement
	arm   *measurement // the against metric, when the run measured it
	limit float64
	by    string // what set the limit: "max", "max × scale 2", "ratio 1 × <metric>"
	fail  string // why the gate fails on this row ("" when it does not)
	near  bool   // at or above near × limit, not over it
	// pairs and median: a ratio row judged by its paired rounds (limit is then the ratio itself).
	pairs  []pair
	median float64
}

// readBudgets reads the budgets file as it stands: every field known, every budget whole.
func readBudgets(r io.Reader) ([]budget, error) {
	var f struct {
		Budget []budget `toml:"budget"`
	}
	d := toml.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		var sm *toml.StrictMissingError
		if errors.As(err, &sm) {
			return nil, fmt.Errorf("a field perfgate does not know: %s", sm.String())
		}
		return nil, err
	}
	seen := map[string]bool{}
	for _, b := range f.Budget {
		if b.Metric == "" || b.Max <= 0 || b.Unit == "" {
			return nil, fmt.Errorf("budget %q: metric, max and unit are required", b.Metric)
		}
		if (b.Against == "") != (b.Ratio == 0) || b.Ratio < 0 {
			return nil, fmt.Errorf("budget %q: against and a positive ratio go together", b.Metric)
		}
		m := setDate.FindStringSubmatch(b.Set)
		if m == nil {
			return nil, fmt.Errorf("budget %q: set must read \"YYYY-MM-DD: \" and the limit's basis, not %q", b.Metric, b.Set)
		}
		if _, err := time.Parse("2006-01-02", m[1]); err != nil {
			return nil, fmt.Errorf("budget %q: set's date %s: %v", b.Metric, m[1], err)
		}
		if seen[b.Metric] {
			return nil, fmt.Errorf("budget %q twice", b.Metric)
		}
		seen[b.Metric] = true
	}
	return f.Budget, nil
}

// readLimits reads a budgets file from history for its limits only: an earlier file may hold
// fields this one does not, and lack the reasons.
func readLimits(b []byte) (map[string]budget, error) {
	var f struct {
		Budget []budget `toml:"budget"`
	}
	if err := toml.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	out := map[string]budget{}
	for _, b := range f.Budget {
		out[b.Metric] = b
	}
	return out, nil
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
		v := verdict{b: b, m: best[b.Metric], limit: b.Max, by: "max"}
		if ps := pairs(ms, b); len(ps) > 0 {
			v.pairs, v.median = ps, medianRatio(ps)
			v.limit = b.Ratio
			v.by = fmt.Sprintf("ratio %s × %s, median of %d paired rounds", strconv.FormatFloat(b.Ratio, 'f', -1, 64), b.Against, len(ps))
			switch {
			case v.median > b.Ratio:
				v.fail = fmt.Sprintf("paired ratio %.2f over %s by %.1f%%", v.median, strconv.FormatFloat(b.Ratio, 'f', -1, 64), 100*(v.median-b.Ratio)/b.Ratio)
			case v.median >= near*b.Ratio:
				v.near = true
			}
			out = append(out, v)
			continue
		}
		if a := best[b.Against]; b.Against != "" && a != nil && a.Unit == b.Unit {
			v.arm = a
			v.limit = b.Ratio * a.Value
			v.by = "ratio " + strconv.FormatFloat(b.Ratio, 'f', -1, 64) + " × " + b.Against
		} else if b.Unit == "s" && scale != 1 {
			v.limit *= scale
			v.by = "max × scale " + strconv.FormatFloat(scale, 'f', -1, 64)
		}
		switch {
		case v.m == nil && b.Required && required:
			v.fail = "not measured"
		case v.m == nil:
		case v.m.Unit != b.Unit:
			v.fail = fmt.Sprintf("measured in %s, budgeted in %s", v.m.Unit, b.Unit)
		case v.m.Value > v.limit:
			v.fail = fmt.Sprintf("over the limit by %.1f%%", 100*(v.m.Value-v.limit)/v.limit)
		case v.m.Value >= near*v.limit:
			v.near = true
		}
		out = append(out, v)
	}
	return out
}

// pairs is the rounds of ratio budget b in which both its metric and the other arm were measured,
// by test and round, in round order; nil when b has no ratio, when either arm was measured outside
// rounds, in another unit, or twice in one round (two runs' records given together): then the
// smallest of each arm is judged, as for a single measurement.
func pairs(ms []measurement, b budget) []pair {
	if b.Against == "" {
		return nil
	}
	type key struct {
		test  string
		round int
	}
	mine, other := map[key]*measurement{}, map[key]*measurement{}
	for i := range ms {
		m := &ms[i]
		var into map[key]*measurement
		switch m.Metric {
		case b.Metric:
			into = mine
		case b.Against:
			into = other
		default:
			continue
		}
		if m.Round == nil || m.Unit != b.Unit {
			return nil
		}
		k := key{m.Test, *m.Round}
		if into[k] != nil {
			return nil
		}
		into[k] = m
	}
	var out []pair
	for k, m := range mine {
		a := other[k]
		if a == nil || a.Value <= 0 {
			continue
		}
		p := pair{round: k.round, m: m, arm: a, ratio: m.Value / a.Value}
		if m.Order != nil && a.Order != nil {
			p.order = "this arm first"
			if *a.Order < *m.Order {
				p.order = "other arm first"
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].round < out[j].round })
	return out
}

// medianRatio is the median of the pairs' ratios (the mean of the middle two of an even count).
func medianRatio(ps []pair) float64 {
	rs := make([]float64, len(ps))
	for i, p := range ps {
		rs[i] = p.ratio
	}
	sort.Float64s(rs)
	n := len(rs)
	if n%2 == 1 {
		return rs[n/2]
	}
	return (rs[n/2-1] + rs[n/2]) / 2
}

// medianPair is the pair at the median of an odd count, nil for an even one (the median is then no
// single round's).
func (v verdict) medianPair() *pair {
	if len(v.pairs)%2 == 0 {
		return nil
	}
	ps := slices.Clone(v.pairs)
	sort.Slice(ps, func(i, j int) bool { return ps[i].ratio < ps[j].ratio })
	return &ps[len(ps)/2]
}

// render prints one row per verdict and a summary line, and answers how many failed. measured
// leaves out the rows of budgets nothing measured that do not fail (a run measures a few of the
// file's budgets), counted in one line under the table.
func render(w io.Writer, vs []verdict, measured bool) (failed int) {
	fmt.Fprintln(w, "| metric | measured | limit | judged by | other arm | room | load | verdict |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|")
	num := func(x float64, unit string) string {
		return strconv.FormatFloat(round(x), 'f', -1, 64) + " " + unit
	}
	unmeasured, nmeasured, nnear := 0, 0, 0
	for _, v := range vs {
		if measured && v.m == nil && v.fail == "" {
			unmeasured++
			continue
		}
		value, load, room, what := "—", "—", "—", "ok"
		arm := "—"
		limit := num(v.limit, v.b.Unit)
		by := v.by
		if len(v.pairs) > 0 {
			nmeasured++
			value = ratioText(v.median)
			limit = ratioText(v.limit)
			room = strconv.FormatFloat(100*(v.limit-v.median)/v.limit, 'f', 0, 64) + "%"
			var rounds []string
			for _, p := range v.pairs {
				r := fmt.Sprintf("round %d %s / %s = %s", p.round, num(p.m.Value, p.m.Unit), num(p.arm.Value, p.arm.Unit), strconv.FormatFloat(round(p.ratio), 'f', 2, 64))
				if p.order != "" {
					r += ", " + p.order
				}
				rounds = append(rounds, r)
			}
			by += fmt.Sprintf(": %s (%s)", strconv.FormatFloat(round(v.median), 'f', 2, 64), strings.Join(rounds, "; "))
			if p := v.medianPair(); p != nil {
				value += " (" + num(p.m.Value, p.m.Unit) + ")"
				arm = num(p.arm.Value, p.arm.Unit)
				load = loadText(p.m.Load)
			}
		} else if v.m != nil {
			nmeasured++
			value = num(v.m.Value, v.m.Unit)
			load = loadText(v.m.Load)
			room = strconv.FormatFloat(100*(v.limit-v.m.Value)/v.limit, 'f', 0, 64) + "%"
		} else {
			what = "not measured"
		}
		if v.arm != nil {
			arm = num(v.arm.Value, v.arm.Unit)
		}
		if v.near {
			nnear++
			share := 100 * v.median / v.limit
			if len(v.pairs) == 0 {
				share = 100 * v.m.Value / v.limit
			}
			what = fmt.Sprintf("NEAR: %.0f%% of the limit", share)
		}
		if v.fail != "" {
			what = "FAIL: " + v.fail
			failed++
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", v.b.Metric, value, limit, by, arm, room, load, what)
	}
	if unmeasured > 0 {
		fmt.Fprintf(w, "\n%d other budgets were not measured by this run (perfgate without -measured lists them).\n", unmeasured)
	}
	fmt.Fprintf(w, "\nperfgate: %d measured, %d near the limit (%.0f%% or more), %d failed\n", nmeasured, nnear, 100*near, failed)
	return failed
}

// ratioText is a ratio as the table shows it: "1.33×".
func ratioText(x float64) string {
	return strconv.FormatFloat(round(x), 'f', -1, 64) + "×"
}

// loadText is a measurement's load as the table shows it: "unknown" where the suite read none.
func loadText(l *float64) string {
	if l == nil {
		return "unknown"
	}
	return strconv.FormatFloat(round(*l), 'f', 1, 64)
}

func round(x float64) float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return f
}

// limitMoves compares two budgets files' limits: moved names every budget whose max, ratio or
// against differs, and every budget added or removed; quiet names those of moved present in both
// whose set reason is the same.
func limitMoves(old, cur map[string]budget) (moved, quiet []string) {
	for m, o := range old {
		c, ok := cur[m]
		switch {
		case !ok:
			moved = append(moved, m+" (removed)")
		case o.Max != c.Max || o.Ratio != c.Ratio || o.Against != c.Against:
			moved = append(moved, m)
			if o.Set == c.Set {
				quiet = append(quiet, m)
			}
		}
	}
	for m := range cur {
		if _, ok := old[m]; !ok {
			moved = append(moved, m+" (added)")
		}
	}
	sort.Strings(moved)
	sort.Strings(quiet)
	return moved, quiet
}

// commitRule answers what is wrong with one commit that moved limits: it may change only the
// budgets file and e2e/BENCH.md.
func commitRule(budgetsPath string, moved, files []string) string {
	if len(moved) == 0 {
		return ""
	}
	var other []string
	for _, f := range files {
		if f != budgetsPath && f != "e2e/BENCH.md" {
			other = append(other, f)
		}
	}
	if len(other) == 0 {
		return ""
	}
	return fmt.Sprintf("moves the limits of %s and also changes %s: a raise or a tightening is its own commit, touching only %s and e2e/BENCH.md",
		strings.Join(moved, ", "), strings.Join(other, ", "), budgetsPath)
}

// quietRule answers what is wrong with limits that moved under an unchanged reason.
func quietRule(quiet []string) string {
	if len(quiet) == 0 {
		return ""
	}
	return fmt.Sprintf("the limits of %s moved and their set reason did not: a moved limit says when, on what series or for what feature and cost", strings.Join(quiet, ", "))
}

// history is what -moves reads from git.
type history interface {
	show(rev, path string) ([]byte, bool, error) // the file at rev (false: not there)
	commits(base string) ([]string, error)       // base..HEAD, oldest first
	files(commit string) ([]string, error)       // the files a commit changes
}

// checkMoves holds the budgets file, as it stands (cur), to its history since base.
func checkMoves(h history, base, path string, cur []byte) []string {
	var problems []string
	oldb, ok, err := h.show(base, path)
	if err != nil {
		return []string{err.Error()}
	}
	if !ok {
		oldb = nil
	}
	old, err := readLimits(oldb)
	if err != nil {
		return []string{fmt.Sprintf("%s at %s: %v", path, base, err)}
	}
	now, err := readLimits(cur)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", path, err)}
	}
	_, quiet := limitMoves(old, now)
	if p := quietRule(quiet); p != "" {
		problems = append(problems, "since "+short(base)+": "+p)
	}
	cs, err := h.commits(base)
	if err != nil {
		return append(problems, err.Error())
	}
	for _, c := range cs {
		fs, err := h.files(c)
		if err != nil {
			return append(problems, err.Error())
		}
		touched := false
		for _, f := range fs {
			touched = touched || f == path
		}
		if !touched {
			continue
		}
		before, ok, err := h.show(c+"^", path)
		if err != nil {
			return append(problems, err.Error())
		}
		if !ok {
			before = nil
		}
		after, _, err := h.show(c, path)
		if err != nil {
			return append(problems, err.Error())
		}
		bl, err1 := readLimits(before)
		al, err2 := readLimits(after)
		if err := errors.Join(err1, err2); err != nil {
			return append(problems, fmt.Sprintf("commit %s: %v", short(c), err))
		}
		moved, quiet := limitMoves(bl, al)
		if p := commitRule(path, moved, fs); p != "" {
			problems = append(problems, "commit "+short(c)+" "+p)
		}
		if p := quietRule(quiet); p != "" {
			problems = append(problems, "commit "+short(c)+": "+p)
		}
	}
	return problems
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

type gitHistory struct{}

func git(args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("git", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (gitHistory) show(rev, path string) ([]byte, bool, error) {
	if _, err := git("cat-file", "-e", rev+":"+path); err != nil {
		return nil, false, nil // not in that commit, or a root commit's parent
	}
	b, err := git("show", rev+":"+path)
	return b, err == nil, err
}

func (gitHistory) commits(base string) ([]string, error) {
	out, err := git("rev-list", "--reverse", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (gitHistory) files(commit string) ([]string, error) {
	out, err := git("diff-tree", "--no-commit-id", "--name-only", "-r", "--no-renames", "--root", commit)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func main() {
	budgets := flag.String("budgets", "e2e/perf-budgets.toml", "the budgets file")
	scale := flag.Float64("scale", 0, "multiply the walls' max (default $JK_PERF_SCALE, else 1)")
	required := flag.Bool("required", true, "fail on a required metric that was not measured (false: judge what was measured)")
	measured := flag.Bool("measured", false, "print only the measured rows and the failing ones, and count the rest")
	moves := flag.String("moves", "", "check the budgets file's limit moves since the merge base of this revision and HEAD")
	flag.Parse()
	if *scale == 0 {
		*scale = 1
		if s, err := strconv.ParseFloat(os.Getenv("JK_PERF_SCALE"), 64); err == nil && s > 0 {
			*scale = s
		}
	}
	cur, err := os.ReadFile(*budgets)
	if err != nil {
		fmt.Fprintln(os.Stderr, "perfgate:", err)
		os.Exit(2)
	}
	bs, err := readBudgets(bytes.NewReader(cur))
	if err != nil {
		fmt.Fprintln(os.Stderr, "perfgate:", *budgets+":", err)
		os.Exit(2)
	}
	if *moves != "" {
		mb, err := git("merge-base", *moves, "HEAD")
		if err != nil {
			fmt.Fprintln(os.Stderr, "perfgate:", err)
			os.Exit(2)
		}
		base := strings.TrimSpace(string(mb))
		if ps := checkMoves(gitHistory{}, base, *budgets, cur); len(ps) > 0 {
			for _, p := range ps {
				fmt.Fprintln(os.Stderr, "perfgate:", p)
			}
			os.Exit(1)
		}
		fmt.Printf("perfgate: %s's limits since %s moved only in commits of their own, each with its reason\n", *budgets, short(base))
		return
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
