package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/protocol"
)

// The agent report: what an agent reads after a build (the MCP build tool's verdict, `jk results
// -A`, the diagnostics tool). Same inputs as the results file — the settled Record and its
// TestReport — never parsed back out of the markdown. One headline, then one problem per line,
// capped, with the continuation past the cap. Ported from the Java engine's JkResultsAgent, keeping
// its wording where it named no language (agents and the agent bench are tuned to it):
//
//	OK build tiny · go:build ran now · 1.2s
//	OK test shop · type-check, vet and 15 tests pass · 3 ran now; 12 passed before on identical inputs · 2.1s
//	OK test shop · type-check, vet and 15 tests pass · all passed before on identical inputs · 0.4s
//	FAIL build tiny · 1 error · 0.8s
//	E calc/calc.go:3:33 undefined: undefinedThing
//	  3|	func Add(a, b int) int { return a + undefinedThing }
//	FAIL test tiny · 1 of 5 failed, 1 skipped · 0.4s
//	T example.com/tiny/calc.TestBroken
//	  broken on purpose
//	  at calc/fail_test.go:5
//	+3 more: jk results -A | skill(tool="diagnostics", args={"file":"calc/x.go"})
//
// Lines: E an error at a source line or of a step, T a failed test, W a notice the run went
// without something, "note:" what the run did that needs nothing (why a test step ran again), FIX an action the diagnostic itself names, N steps a failure kept from
// running and why ("N not run: web node:test — dependency web:node:check failed"), NEXT what to
// run next (Rerun: members passed of the total, the failed ones, the build tool's call that runs
// only the failed tests, then the same call again); every failure that does not depend on another is in the
// same report. A quoted source row is two
// spaces, the line number, "|", a tab, then the line verbatim: an agent drops everything through
// the first tab and has an Edit old_string, indentation included.

// Caps of the agent report, as the Java engine had them.
const (
	AgentMaxProblems = 5   // problems on the headline report
	AgentMaxAll      = 200 // problems on the all-problems report
	agentMaxFrames   = 3   // stack frames under one test failure
	agentMaxSnippet  = 3   // source rows in a window: the line and one on each side
	agentMaxQuote    = 400 // a source line longer than this is not quoted
	agentMaxSource   = 2 << 20
	agentMaxOne      = 240 // one problem line's message, in characters
	// agentProven says a result holds for the tree as it is because it passed on exactly these
	// inputs: never "up to date", "cached" or "not re-run", which an agent reads as not checked
	// and runs again (bench series t6).
	agentProven    = "passed before on identical inputs"
	agentAllProven = "all " + agentProven
	// agentNoneAgain says that of a run whose tests did not run then either.
	agentNoneAgain = "as before on identical inputs"
)

// agentNext is what the line past the cap points at.
type agentNext int

const (
	nextAll      agentNext = iota // the headline report: the all-problems report
	nextMarkdown                  // the all-problems report: the results file
	nextFile                      // one file's problems: the same call with a higher limit
)

type agentOptions struct {
	next  agentNext
	full  bool   // always quote the window, not just the line
	file  string // only problems in files containing this
	limit int
	form  callform.Form // how the calls named are said: the reader's channel
}

// AgentVerdict is the headline report of a settled run: "OK …" or "FAIL …" (or "CANCELLED …"),
// and on a run that did not pass one block per problem, at most AgentMaxProblems, with
// "+N more: jk results -A | skill(tool=\"diagnostics\", args={})" past the cap (in the command
// line's form, "+N more: jk results -A"). tr may be nil. The facts are the same in either form;
// only the calls it names differ (callform).
func AgentVerdict(rec *Record, tr *TestReport, form callform.Form) string {
	if rec == nil {
		return ""
	}
	v := newAgentView(rec, tr)
	var sb strings.Builder
	reason, decided := v.reason()
	if reason == "" && v.ok() {
		reason = v.quarantinedReason()
	}
	if v.cancelled && v.r.Error != nil && v.r.Error.Message != "" {
		reason = firstRealLine(v.r.Error.Message) // who cancelled it
	}
	if decided >= 0 {
		// The error the headline names is not repeated as a problem line.
		v.loci = append(v.loci[:decided:decided], v.loci[decided+1:]...)
	}
	sb.WriteString(v.headline())
	if reason != "" {
		// Whole: a run-level error ends with its remedy, and a cut would take that.
		sb.WriteString(" — " + v.flat(reason))
	}
	sb.WriteByte('\n')
	for _, w := range v.notices(reason) {
		sb.WriteString(w + "\n")
	}
	if l := callform.SuitesLeft(v.r.SuitesLeft, form, false); l != "" {
		sb.WriteString("note: " + l + "\n")
	}
	if l := v.slowLine(); l != "" {
		sb.WriteString(l + "\n")
	}
	if !v.ok() {
		sb.WriteString(v.body(agentOptions{next: nextAll, limit: AgentMaxProblems, form: form}))
		sb.WriteString(v.notRunLines())
		if r := Rerun(rec, tr); r != nil {
			sb.WriteString("NEXT " + rerunSentence(r, rerunCall(rec, r, form), func(s string) string { return s }) + "\n")
		}
	}
	return sb.String()
}

// formCode is a form move's diagnostics' code (release.FormCode): its notice names the files the
// agent commits, so the verdict carries it.
const formCode = "core:form"

// snapshotCode is the warning of a run at a release tag that built a snapshot all the same
// (pipeline.SnapshotCode): a test that asserts the version fails for it, so the verdict carries it.
const snapshotCode = "core:snapshot"

// inputChangedCode is the warning of a step whose input was edited while it ran (pack.
// CodeInputChanged): the result may be of either content, so the verdict tells the agent to run
// again.
const inputChangedCode = "core:input-changed"

// agentSlowTop caps each half of the verdict's slowest-tests line, and its lines on kept trees;
// jk-results.md has more.
const agentSlowTop = 3

// slowLine ranks the tests this run timed at slowMs or more, in one line: the containers, then the
// cases. "" when none took so long.
func (v *agentView) slowLine() string {
	conts, cases := v.ranking()
	var halves []string
	for _, rs := range [][]slowRow{conts, cases} {
		var items []string
		for _, r := range rs[:min(agentSlowTop, len(rs))] {
			items = append(items, fmtDuration(r.ms)+" "+r.name)
		}
		if len(rs) > agentSlowTop {
			items = append(items, fmt.Sprintf("+%d more", len(rs)-agentSlowTop))
		}
		if len(items) > 0 {
			halves = append(halves, strings.Join(items, ", "))
		}
	}
	if len(halves) == 0 {
		return ""
	}
	return "note: slowest tests: " + v.one(strings.Join(halves, "; "))
}

// imageCode is what jk image's steps say (pipeline.ImageCode): the verdict carries where the image went
// and its digest, the answer the agent asked for.
const imageCode = "core:image"

// agentMaxNotRun caps the N lines: one per cause.
const agentMaxNotRun = 3

// notRunLines are the steps a failure kept from running, one N line per cause, so the agent
// knows what this build did not check: a fix that turns the failure green runs them next time.
func (v *agentView) notRunLines() string {
	groups := v.notRun()
	var sb strings.Builder
	for i, g := range groups {
		if i == agentMaxNotRun {
			n := 0
			for _, g := range groups[i:] {
				n += len(g.steps)
			}
			fmt.Fprintf(&sb, "N +%d more not run: jk results\n", n)
			break
		}
		sb.WriteString("N " + v.one(g.line(func(s string) string { return s })) + "\n")
	}
	return sb.String()
}

// AgentProblems is every problem of a run, up to limit (AgentMaxAll when <= 0), each with up to
// three source lines: what `jk results -A` and the diagnostics tool print. With file, only that
// file's problems. "0 diagnostics\n" when there is none.
func AgentProblems(rec *Record, tr *TestReport, file string, limit int) string {
	if rec == nil {
		return "0 diagnostics\n"
	}
	opt := agentOptions{next: nextMarkdown, full: true, limit: AgentMaxAll}
	if file != "" {
		opt = agentOptions{next: nextFile, full: true, file: file, limit: AgentMaxAll}
	}
	if limit > 0 {
		opt.limit = limit
	}
	body := newAgentView(rec, tr).body(opt)
	if strings.TrimSpace(body) == "" {
		return "0 diagnostics\n"
	}
	return body
}

// agentView is one record as the agent report reads it.
type agentView struct {
	*view
	loci []locus
}

// locus is an error diagnostic with its location made workspace-relative.
type locus struct {
	d       DiagRecord
	file    string
	line    int
	col     int
	message string // the first real line
	test    bool
}

func newAgentView(rec *Record, tr *TestReport) *agentView {
	if tr == nil {
		tr = &TestReport{}
	}
	v := &agentView{view: newView(rec, tr)}
	seen := map[string]bool{}
	for _, d := range rec.Diagnostics {
		if !isError(d) || v.collateral(d) {
			continue
		}
		// One problem reported by two steps (the compiler and a vet over the same package) is
		// one problem to fix.
		if loc := d.Diagnostic.Location; loc != nil && loc.Line > 0 {
			k := fmt.Sprintf("%s\x00%d\x00%d\x00%s", loc.File, loc.Line, loc.Col, d.Diagnostic.Message)
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		l := locus{d: d, message: firstRealLine(d.Diagnostic.Message), test: isTestDiag(d)}
		if loc := d.Diagnostic.Location; loc != nil {
			l.file = v.rel(loc.File)
			l.line, l.col = loc.Line, loc.Col
		}
		v.loci = append(v.loci, l)
	}
	return v
}

func (v *agentView) ok() bool { return v.succeeded && !v.cancelled && !v.incomplete }

func (v *agentView) headline() string {
	r := v.r
	var sb strings.Builder
	sb.WriteString(v.outcome())
	sb.WriteString(" " + firstNonBlank(strings.TrimSpace(r.Verb), "build"))
	if name := v.name(); name != "" {
		sb.WriteString(" " + name)
	}
	c := v.counts()
	if v.ok() {
		c = v.holds()
	}
	if c != "" {
		sb.WriteString(" · " + c)
	}
	if w := v.work(); w != "" {
		sb.WriteString(" · " + w)
	} else if r.Noop != "" {
		sb.WriteString(" · " + v.allBefore())
	}
	if r.DurationMs > 0 {
		sb.WriteString(" · " + fmtDuration(max(0, r.DurationMs-r.SuspendedMs)))
	}
	if r.SuspendedMs > 0 {
		sb.WriteString(" · suspended " + fmtDuration(r.SuspendedMs))
	}
	return sb.String()
}

// name is the single failed member's name, else the workspace's leaf.
func (v *agentView) name() string {
	var failed []MemberRecord
	for _, m := range v.r.Members {
		if isFailedStatus(m.Status) && !v.stoppedMember(m) {
			failed = append(failed, m)
		}
	}
	if len(failed) == 1 && len(v.r.Members) > 1 {
		if n := firstNonBlank(failed[0].Name, failed[0].Member); n != "" && n != "." {
			return leaf(n)
		}
	}
	return leaf(v.checkout())
}

// counts: "N of M failed[, K skipped]", else "N errors", else "M tests" on a test run.
func (v *agentView) counts() string {
	total, failed, skipped := 0, 0, 0
	if t := v.r.Tests; t != nil && t.Total > 0 {
		total, failed, skipped = t.Total, t.Failed+t.Aborted, t.Skipped
	}
	if total == 0 {
		for _, l := range v.loci {
			if l.test {
				failed++
				total++
			}
		}
	}
	errors := 0
	for _, l := range v.loci {
		if !l.test {
			errors++
		}
	}
	skips, down := "", ""
	if skipped > 0 {
		skips = ", " + strconv.Itoa(skipped) + " skipped"
	}
	if t := v.r.Tests; t != nil && t.FailedContainers > 0 {
		down = ", " + containersDown(t.FailedContainers)
	}
	switch {
	case total > 0 && failed > 0:
		return fmt.Sprintf("%d of %d failed%s", failed, total, skips) + down
	case errors > 0:
		return plural(errors, "error") + down
	case total > 0:
		return plural(total, "test") + skips + down
	}
	return ""
}

// containersDown says n test containers failed before any test of theirs ran.
func containersDown(n int) string { return plural(n, "test container") + " did not run" }

// holds is what a passing run says holds for the tree as it is: the checks that ran (from the
// cache too: an agent that sees one does not ask for it) and the tests that pass, "type-check,
// vet and 15 tests pass", "4 tests pass, 1 skipped", "vet passes"; "" with neither.
func (v *agentView) holds() string {
	items := slices.Clone(v.r.Checks)
	passed, skipped := 0, 0
	if t := v.r.Tests; t != nil && t.Total > 0 {
		skipped = t.Skipped
		passed = max(0, t.Total-skipped)
		if passed > 0 {
			items = append(items, plural(passed, "test"))
		}
	}
	var sb strings.Builder
	for i, it := range items {
		switch {
		case i == 0:
		case i == len(items)-1:
			sb.WriteString(" and ")
		default:
			sb.WriteString(", ")
		}
		sb.WriteString(it)
	}
	switch {
	case len(items) == 1 && (len(v.r.Checks) == 1 || passed == 1):
		sb.WriteString(" passes")
	case len(items) > 0:
		sb.WriteString(" pass")
	}
	if skipped > 0 {
		if sb.Len() > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(strconv.Itoa(skipped) + " skipped")
	}
	if v.noTestRan() {
		if sb.Len() > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString("no test ran")
	}
	return sb.String()
}

// agentMaxRan caps the steps the headline names as run.
const agentMaxRan = 3

// work says, after what holds, how it was verified: what ran now and what passed before on
// identical inputs (its outcome kept from an earlier run of exactly these inputs, by jk or by the
// test tool's own cache), so an agent reads the whole verdict as covering the tree as it is and
// does not run it again: "41 ran now; 2853 passed before on identical inputs" (tests), "go:test
// ran now; 3 steps passed before on identical inputs", "all passed before on identical inputs".
// "" on a run that did not pass or recorded no steps. The step and test counts it folds are in
// the record's steps and test totals (-O jsonl, jk-results.md).
func (v *agentView) work() string {
	if !v.ok() {
		return ""
	}
	var ran []string
	fresh := 0
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			switch s.Status {
			case "cached":
				fresh++
			case "succeeded":
				if !slices.Contains(ran, s.Step) {
					ran = append(ran, s.Step)
				}
			}
		}
	}
	total, replayed := 0, 0
	if t := v.r.Tests; t != nil {
		total, replayed = t.Total, min(t.Replayed, t.Total)
	}
	switch {
	case len(ran) == 0 && (fresh > 0 || replayed > 0):
		return v.allBefore()
	case replayed > 0 && total > replayed:
		return fmt.Sprintf("%d ran now; %d %s", total-replayed, replayed, agentProven)
	case len(ran) == 0:
		return ""
	}
	var sb strings.Builder
	sb.WriteString(strings.Join(ran[:min(len(ran), agentMaxRan)], ", "))
	if n := len(ran) - agentMaxRan; n > 0 {
		fmt.Fprintf(&sb, " +%d more", n)
	}
	sb.WriteString(" ran now")
	switch {
	case replayed > 0:
		sb.WriteString("; " + plural(replayed, "test") + " " + agentProven)
	case fresh > 0:
		sb.WriteString("; " + plural(fresh, "step") + " " + agentProven)
	}
	return sb.String()
}

// reason is the headline's " — why": the run-level error that decided a run with nothing else to
// show (no failed step, test or located error), or the run's own error; decided is that error's
// index in loci (-1 when it is not one of them).
func (v *agentView) reason() (reason string, decided int) {
	if v.ok() || v.cancelled {
		return "", -1
	}
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			if isFailedStatus(s.Status) {
				return "", -1
			}
		}
	}
	for _, l := range v.loci {
		if l.test || l.line > 0 {
			return "", -1
		}
	}
	if t := v.r.Tests; t != nil && t.Failed > 0 {
		return "", -1
	}
	for i, l := range v.loci {
		if l.d.Step == "" && strings.TrimSpace(l.message) != "" {
			return l.message, i
		}
	}
	if e := v.r.Error; e != nil && e.Message != "" {
		return firstRealLine(e.Message), -1
	}
	if v.r.Warning != "" {
		return firstLine(v.r.Warning), -1
	}
	return "", -1
}

// noticeCodes and noticeSuffixes are the diagnostics a verdict carries that are no problem of its run:
// whole codes, and the ends of a pack's.
var (
	noticeCodes    = []string{"notice", inputChangedCode, quarantineAddedCode, formCode, snapshotCode, imageCode}
	noticeSuffixes = []string{testNotCachedSuffix, guardsNotRunSuffix, suiteUnreadableSuffix, casesUnknownSuffix, testRanAgainSuffix,
		protocol.NoTestRanSuffix, notBuiltSuffix, buildTargetSuffix, testsRefusedSuffix, testsUnselectedSuffix}
)

// notices are the run's notes that say it went without something, on every verdict.
func (v *agentView) notices(reason string) []string {
	var out []string
	moved := 0 // steps whose input moved while they ran: one edit moves the input of many
	refused := 0
	for _, d := range v.r.Diagnostics {
		if strings.HasSuffix(d.Diagnostic.Code, testsRefusedSuffix) {
			if refused++; refused > agentMaxNotRun {
				continue
			}
		}
		if d.Diagnostic.Code == inputChangedCode {
			if moved++; moved > 1 {
				continue
			}
		}
		code := d.Diagnostic.Code
		if !slices.Contains(noticeCodes, code) && !slices.ContainsFunc(noticeSuffixes, func(s string) bool { return strings.HasSuffix(code, s) }) {
			continue
		}
		line := strings.TrimSpace(firstLine(d.Diagnostic.Message))
		for _, p := range []string{"jk: warning: ", "jk: notice: "} {
			line = strings.TrimPrefix(line, p)
		}
		if line != "" && line != reason {
			// Operational, nothing to act on (why a test step ran, why its result was not
			// kept): a note, as the other agent surfaces show notes, never a W.
			mark := "W "
			switch {
			case d.Diagnostic.Severity == protocol.SeverityInfo, d.Diagnostic.Severity == protocol.SeverityNotice && strings.HasSuffix(d.Diagnostic.Code, casesUnknownSuffix):
				mark = "note: "
			case d.Diagnostic.Code == formCode:
				// What the run did to the project that the agent commits.
				mark = "notice: "
			}
			out = append(out, mark+v.one(line))
		}
	}
	if moved > 1 {
		out = append(out, fmt.Sprintf("W the same of %s: jk results", plural(moved-1, "more step")))
	}
	if n := refused - agentMaxNotRun; n > 0 {
		out = append(out, fmt.Sprintf("W %s that will not run: jk results", plural(n, "more test")))
	}
	lines := phaseLines(v.r)
	for _, l := range lines[:min(agentSlowTop, len(lines))] {
		out = append(out, "note: "+v.one(l))
	}
	if n := len(lines) - agentSlowTop; n > 0 {
		out = append(out, fmt.Sprintf("note: the same of %s: jk results", plural(n, "more step")))
	}
	return out
}

// body is the problem blocks: located errors (folded when the same message repeats in one
// directory), failed tests, failed steps; capped, with the continuation.
func (v *agentView) body(opt agentOptions) string {
	var blocks, files []string
	v.compileBlocks(opt, &blocks, &files)
	v.testBlocks(opt, &blocks, &files)
	v.stepBlocks(opt, &blocks, &files)
	if len(blocks) == 0 {
		return ""
	}
	var sb strings.Builder
	shown := min(opt.limit, len(blocks))
	for _, b := range blocks[:shown] {
		sb.WriteString(b)
	}
	if hidden := len(blocks) - shown; hidden > 0 {
		file := ""
		for _, f := range files[shown:] {
			if f != "" {
				file = f
				break
			}
		}
		fmt.Fprintf(&sb, "+%d more: %s\n", hidden, nextLine(opt, file))
	}
	return sb.String()
}

func nextLine(opt agentOptions, file string) string {
	switch opt.next {
	case nextMarkdown:
		return "jk results"
	case nextFile:
		return opt.form.Diagnostics(opt.file, AgentMaxAll)
	}
	if opt.form == callform.CLI {
		return "jk results -A"
	}
	return "jk results -A | " + opt.form.Diagnostics(file, 0)
}

func (v *agentView) compileBlocks(opt agentOptions, blocks, files *[]string) {
	var src []locus
	for _, l := range v.loci {
		if l.test || l.line <= 0 || l.file == "" || !matchesFile(l.file, opt.file) {
			continue
		}
		src = append(src, l)
	}
	used := make([]bool, len(src))
	for i, head := range src {
		if used[i] {
			continue
		}
		used[i] = true
		var more []locus
		for j := i + 1; j < len(src); j++ {
			o := src[j]
			if used[j] || o.message != head.message || filepath.ToSlash(filepath.Dir(o.file)) != filepath.ToSlash(filepath.Dir(head.file)) {
				continue
			}
			used[j] = true
			more = append(more, o)
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "E %s:%d", head.file, head.line)
		if head.col > 0 {
			fmt.Fprintf(&sb, ":%d", head.col)
		}
		if head.message != "" {
			sb.WriteString(" " + v.one(head.message))
		}
		sb.WriteByte('\n')
		appendRows(&sb, v.rows(head.d.Diagnostic, head.file, head.line, opt.full))
		if len(more) > 0 {
			fmt.Fprintf(&sb, "  +%d more at %s\n", len(more), sites(head, more))
		}
		*blocks = append(*blocks, sb.String())
		*files = append(*files, head.file)
	}
}

func (v *agentView) testBlocks(opt agentOptions, blocks, files *[]string) {
	seen := map[string]bool{}
	for _, l := range v.loci {
		if !l.test || l.d.Diagnostic.Test == nil {
			continue
		}
		id := joinTest(*l.d.Diagnostic.Test)
		if id == "" || (!matchesFile(l.file, opt.file) && !matchesFile(id, opt.file)) {
			continue
		}
		seen[l.d.Member+"\x00"+id] = true
		dg := l.d.Diagnostic
		*blocks = append(*blocks, v.testBlock(id, l.message, dg.Exception, dg.Stack, l.file, l.line, v.rows(dg, l.file, l.line, opt.full)))
		*files = append(*files, l.file)
	}
	for _, c := range v.tr.Cases {
		res := c.Result
		if res.Outcome != protocol.TestFailed && res.Outcome != protocol.TestAborted {
			continue
		}
		id := joinTest(res.Test)
		if id == "" || seen[c.Member+"\x00"+id] {
			continue
		}
		file, line := "", 0
		if res.Location != nil {
			file, line = v.rel(res.Location.File), res.Location.Line
		}
		if !matchesFile(file, opt.file) && !matchesFile(id, opt.file) {
			continue
		}
		seen[c.Member+"\x00"+id] = true
		msg := firstRealLine(res.Message)
		if msg == "" {
			msg = firstRealLine(res.Output)
		}
		var rows []agentRow
		if line > 0 {
			rows = v.rows(protocol.Diagnostic{}, file, line, opt.full)
		}
		*blocks = append(*blocks, v.testBlock(id, msg, res.Exception, res.Stack, file, line, rows))
		*files = append(*files, file)
	}
}

func (v *agentView) testBlock(id, message, exception, stack, file string, line int, rows []agentRow) string {
	var sb strings.Builder
	sb.WriteString("T " + id + "\n")
	detail := v.one(message)
	if detail == "" {
		detail = strings.TrimSpace(exception)
	}
	if detail != "" {
		sb.WriteString("  " + detail + "\n")
	}
	if line > 0 && file != "" {
		fmt.Fprintf(&sb, "  at %s:%d\n", file, line)
		appendRows(&sb, rows)
	} else if stack != "" {
		frames := 0
		for _, raw := range strings.Split(stack, "\n") {
			s := strings.TrimSpace(raw)
			if frames >= agentMaxFrames || s == "" {
				continue
			}
			if f, ok := frameLocus(s); ok {
				sb.WriteString("  at " + v.rel(f) + "\n")
				frames++
			}
		}
	}
	return sb.String()
}

// frameLocus finds "path/file.ext:line" in a stack line: the part a person would open.
func frameLocus(s string) (string, bool) {
	s = strings.TrimPrefix(s, "at ")
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' || r == '(' || r == ')' }) {
		i := strings.LastIndexByte(f, ':')
		if i <= 0 {
			continue
		}
		if _, err := strconv.Atoi(f[i+1:]); err != nil {
			continue
		}
		if j := strings.LastIndexByte(f[:i], '.'); j > 0 && !strings.ContainsAny(f[j:i], "/\\") {
			return f, true
		}
	}
	return "", false
}

func (v *agentView) stepBlocks(opt agentOptions, blocks, files *[]string) {
	if opt.file != "" {
		return
	}
	covered := map[string]bool{}
	for _, l := range v.loci {
		if l.d.Step != "" {
			covered[l.d.Member+"\x00"+l.d.Step] = true
		}
	}
	for _, l := range v.loci {
		if l.test || l.line > 0 {
			continue
		}
		step := firstNonBlank(l.d.Step, "error")
		who := step
		if m := v.memberLabel(l.d.Member); m != "" && l.d.Step != "" && len(v.r.Members) > 1 {
			who = m + " " + step
		}
		var sb strings.Builder
		sb.WriteString("E " + who + ": " + firstNonBlank(v.one(l.message), "failed") + "\n")
		if second := secondLine(l.d.Diagnostic.Message, l.message); second != "" {
			sb.WriteString("  " + v.one(second) + "\n")
		}
		*blocks = append(*blocks, sb.String())
		*files = append(*files, "")
		covered[l.d.Member+"\x00"+step] = true
	}
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			if !isFailedStatus(s.Status) || v.stoppedStep(s) || covered[m.Member+"\x00"+s.Step] || (s.Tests && v.hasFailedCases(m.Member)) {
				continue
			}
			who := s.Step
			if l := v.memberLabel(m.Member); l != "" && len(v.r.Members) > 1 {
				who = l + " " + s.Step
			}
			*blocks = append(*blocks, "E "+who+": "+v.verdictWord(s)+"\n")
			*files = append(*files, "")
		}
	}
}

func (v *agentView) hasFailedCases(member string) bool {
	for _, c := range v.tr.Cases {
		if c.Member == member && (c.Result.Outcome == protocol.TestFailed || c.Result.Outcome == protocol.TestAborted) {
			return true
		}
	}
	for _, l := range v.loci {
		if l.test && l.d.Member == member {
			return true
		}
	}
	return false
}

// agentRow is one quoted source row.
type agentRow struct {
	n    int
	text string
}

func appendRows(sb *strings.Builder, rows []agentRow) {
	for _, r := range rows {
		fmt.Fprintf(sb, "  %d|\t%s\n", r.n, r.text)
	}
}

// holdsSettings reports whether file is of a format projects keep settings in (jk.toml, a package's
// manifest). A line of one may hold a login: a token in a repository's URL, a variable's value, the very
// thing its problem is about. The problem names the file and the line, and quotes neither it nor the lines around it.
func holdsSettings(file string) bool {
	return slices.Contains([]string{".toml", ".json", ".properties", ".yaml", ".yml", ".npmrc"}, strings.ToLower(filepath.Ext(file)))
}

// rows is the offending line, or the window around it when full or when the line alone occurs
// more than once in its file (it would not be a unique Edit target). Rows come from the
// diagnostic's snippet, else from the file on disk.
func (v *agentView) rows(d protocol.Diagnostic, file string, line int, full bool) []agentRow {
	if line <= 0 || holdsSettings(file) {
		return nil
	}
	disk := v.readSource(file)
	src := map[int]string{}
	if s := d.Snippet; s != nil && len(s.Lines) > 0 {
		n := s.Start
		if n <= 0 {
			n = line
		}
		for _, l := range s.Lines {
			src[n] = strings.TrimSuffix(l, "\r")
			n++
		}
	} else if disk != "" {
		lines := strings.Split(disk, "\n")
		for n := max(1, line-1); n < max(1, line-1)+agentMaxSnippet && n <= len(lines); n++ {
			src[n] = strings.TrimSuffix(lines[n-1], "\r")
		}
	}
	hit, ok := src[line]
	if ok && len(hit) > agentMaxQuote {
		return nil
	}
	wide := full || (ok && strings.TrimSpace(hit) != "" && disk != "" && strings.Count(disk, hit) > 1)
	if !wide {
		if !ok || strings.TrimSpace(hit) == "" {
			return nil
		}
		return []agentRow{{line, hit}}
	}
	var out []agentRow
	from := max(1, line-1)
	for n := from; n < from+agentMaxSnippet; n++ {
		text, ok := src[n]
		if !ok || len(text) > agentMaxQuote {
			if n < line {
				out = out[:0]
				continue
			}
			break
		}
		out = append(out, agentRow{n, text})
	}
	return out
}

// readSource is the workspace file a problem points at, when it is small enough to quote from.
func (v *agentView) readSource(file string) string {
	if file == "" || v.r.Workspace == "" {
		return ""
	}
	p := file
	if !filepath.IsAbs(p) {
		p = filepath.Join(v.r.Workspace, filepath.FromSlash(file))
	}
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > agentMaxSource {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// sites is every folded site as "a.go:12,40; other/b.go:7": a file in the head's directory by its
// leaf, any other by its workspace-relative path.
func sites(head locus, more []locus) string {
	type fileLines struct {
		file  string
		lines []string
	}
	var order []*fileLines
	idx := map[string]*fileLines{}
	for _, m := range more[:min(len(more), AgentMaxAll)] {
		fl := idx[m.file]
		if fl == nil {
			fl = &fileLines{file: m.file}
			idx[m.file] = fl
			order = append(order, fl)
		}
		fl.lines = append(fl.lines, strconv.Itoa(m.line))
	}
	dir := filepath.ToSlash(filepath.Dir(head.file))
	var parts []string
	for _, fl := range order {
		name := fl.file
		if filepath.ToSlash(filepath.Dir(name)) == dir {
			name = leaf(name)
		}
		parts = append(parts, name+":"+strings.Join(fl.lines, ","))
	}
	s := strings.Join(parts, "; ")
	if len(more) > AgentMaxAll {
		s += "; …"
	}
	return s
}

// rel is a location as the report shows it: workspace-relative, forward slashes; an absolute
// path outside the workspace by its leaf.
func (v *agentView) rel(file string) string {
	if file == "" {
		return ""
	}
	f := strings.ReplaceAll(displayFile(file, v.r.Workspace), "\\", "/")
	if strings.HasPrefix(f, "/") || (len(f) > 2 && f[1] == ':' && f[2] == '/') {
		return leaf(f)
	}
	return f
}

// one is s on one line, cut at 240 characters.
func (v *agentView) one(s string) string {
	t := v.flat(s)
	if r := []rune(t); len(r) > agentMaxOne {
		t = strings.TrimSpace(string(r[:agentMaxOne])) + "…"
	}
	return t
}

// flat is s on one line: whitespace runs collapsed, the workspace path taken out.
func (v *agentView) flat(s string) string {
	t := strings.Join(strings.Fields(s), " ")
	if ws := v.r.Workspace; ws != "" {
		d := strings.ReplaceAll(ws, "\\", "/")
		t = strings.ReplaceAll(t, strings.TrimSuffix(d, "/")+"/", "")
		t = strings.ReplaceAll(t, ws, "")
	}
	return t
}

func matchesFile(file, filter string) bool {
	if filter == "" {
		return true
	}
	return file != "" && strings.Contains(file, strings.ReplaceAll(filter, "\\", "/"))
}

// firstRealLine is the first non-blank line, or, when it is a banner ending in ":" with more
// below, the line after it, which names the failure.
func firstRealLine(message string) string {
	first := ""
	for _, raw := range strings.Split(message, "\n") {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if first == "" {
			first = s
			if !strings.HasSuffix(s, ":") {
				return s
			}
			continue
		}
		return s
	}
	return first
}

// secondLine is the line after the cause, when the message has one that says what to do.
func secondLine(message, cause string) string {
	passed := false
	for _, raw := range strings.Split(message, "\n") {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "at ") {
			continue
		}
		if !passed {
			passed = true
			if s == cause || strings.HasSuffix(s, ":") {
				continue
			}
			return ""
		}
		if s == cause {
			continue
		}
		return s
	}
	return ""
}

func firstNonBlank(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// quarantineAddedCode is the warning a run that quarantined a flaky test carries.
const quarantineAddedCode = "core:test-quarantined"

// testNotCachedSuffix ends the code of a pack's note that a test step's result was not kept and
// why (<pack>:test-not-cached): a person sees it under -v, an agent in its verdict, since the next
// run runs the tests again.
const testNotCachedSuffix = ":test-not-cached"

// guardsNotRunSuffix ends the code of a pack's warning that a guard run left rules unjudged
// (<pack>:guards-not-run): a verdict that only said the guards pass would claim them.
const guardsNotRunSuffix = ":guards-not-run"

// suiteUnreadableSuffix ends the code of a pack's warning that a test run left out a directory
// that may hold a suite, since it cannot be read (<pack>:suite-unreadable).
const suiteUnreadableSuffix = ":suite-unreadable"

// casesUnknownSuffix ends the code of a pack's notice that tests ran whose cases it cannot know
// (<pack>:cases-unknown): a verdict without a count, or with a short one, must say so.
const casesUnknownSuffix = ":cases-unknown"

// testsRefusedSuffix ends the code of a pack's warning that a test framework found a test and will
// not run it for how it is declared (<pack>:tests-refused), and testsUnselectedSuffix of the one that
// tests were found which nothing selects (<pack>:tests-unselected): a green verdict would claim them.
const (
	testsRefusedSuffix    = ":tests-refused"
	testsUnselectedSuffix = ":tests-unselected"
)

// testRanAgainSuffix ends the code of a note that a test step ran rather than replay, and why
// (core:test-ran-again: its last run went red, was not kept, or what it read moved).
const testRanAgainSuffix = ":test-ran-again"

// notBuiltSuffix ends the code of a pack's warning that sources the run needs built are built by
// nothing it ran (node:not-built): the tests may fail for it.
const notBuiltSuffix = ":not-built"

// buildTargetSuffix ends the code of a pack's notice that the build is for another platform than this
// machine's, and what says so (go:build-target).
const buildTargetSuffix = ":build-target"

// quarantinedReason is why a passing run had failed tests in quarantined containers, "" when it
// had none: the headline says it.
func (v *agentView) quarantinedReason() string {
	var names []string
	for _, d := range v.r.Diagnostics {
		if d.Diagnostic.Code == quarantinedCode {
			if _, n, ok := strings.Cut(d.Diagnostic.Message, ": "); ok && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "quarantined flaky test failed, not your change: " + strings.Join(names, ", ")
}
