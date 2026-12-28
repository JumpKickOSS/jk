package journal

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"jumpkick.build/jk/protocol"
)

// Caps of the results file, as the Java engine's jk-results.md had them. On top of these the
// whole file keeps to RenderOptions.MaxBytes.
const (
	maxWhy          = 3
	maxWhyChars     = 200
	maxWhyWrap      = 120
	maxExplanation  = 4000
	maxErrors       = 40
	maxWarnings     = 20
	maxNoteLines    = 20
	maxWarningLine  = 400
	maxStackLines   = 24
	maxSnippetLines = 16
	maxMessageChars = 2000
	maxFailedSteps  = 40
	maxMembers      = 24
	maxContainers   = 80
	maxFailedTests  = 40
	maxGuardSites   = 10
	maxLockNote     = 600
	slowMs          = 1000
	slowTop         = 5
	// charsPerToken prices the file for an agent: reports are paths and code more than prose.
	charsPerToken = 3.6
	tokensLabel   = "tokens ≈ "
)

// RenderOptions say where the run's files are, for the Files section, and the byte budget.
type RenderOptions struct {
	DetailsPath string
	ResultsPath string
	// MaxBytes bounds the file (default DefaultResultsMaxBytes). The head (outcome, why, counts,
	// files) is always written; sections after it are cut to fit, saying how much was left out.
	MaxBytes int
}

// Render writes the results file for a settled record: the whole job on its first screen
// (outcome, exit, why it failed), then the detail an agent needs to act, within a byte budget.
func Render(rec *Record, tr *TestReport, opt RenderOptions) string {
	if tr == nil {
		tr = &TestReport{}
	}
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = DefaultResultsMaxBytes
	}
	v := newView(rec, tr)
	var head strings.Builder
	outcome := v.outcome()
	head.WriteString("# jk results — " + outcome + "\n\n")
	tokensAt := v.headline(&head, outcome)
	v.why(&head)
	v.counts(&head)
	if r := Rerun(rec, tr); r != nil {
		call := ""
		if r.Command != "" {
			call = "`" + r.Command + "`"
		}
		head.WriteString("Next: " + rerunSentence(r, call, func(s string) string { return "`" + s + "`" }) + "\n\n")
	}
	v.files(&head, opt)

	type section struct {
		name   string
		render func(limit int) (string, int)
	}
	sections := []section{
		{"Failures", v.failures},
		{"Guards", v.guards},
		{"Tests", v.testsSection},
		{"Slowest tests", v.slowest},
		{"Failed steps", v.failedSteps},
		{"Lock notes", v.lockNotes},
		{"Warnings", v.warnings},
		{"Notes", v.notes},
		{"Members", v.membersTable},
	}
	const reserve = 200 // the omitted-sections line and the tokens line
	body := head.String()
	var omitted []string
	for _, s := range sections {
		limit := opt.MaxBytes - len(body) - reserve
		text, left := s.render(max(0, limit))
		if text == "" {
			if left > 0 {
				omitted = append(omitted, fmt.Sprintf("%s (%d)", s.name, left))
			}
			continue
		}
		body += text
	}
	if len(omitted) > 0 {
		body += "_Left out to keep this file under " + byteSize(opt.MaxBytes) + ": " +
			strings.Join(omitted, ", ") + " — see `details.jsonl`._\n"
	}
	return body[:tokensAt] + tokensLine(utf8.RuneCountInString(body)) + body[tokensAt:]
}

func tokensLine(bodyChars int) string {
	est := func(n int) int64 { return int64(math.Ceil(float64(n) / charsPerToken)) }
	n := est(bodyChars)
	line := tokensLabel + strconv.FormatInt(n, 10) + "\n"
	whole := est(bodyChars + utf8.RuneCountInString(line))
	if whole == n {
		return line
	}
	return tokensLabel + strconv.FormatInt(whole, 10) + "\n"
}

// view is a record prepared for rendering.
type view struct {
	r          *Record
	tr         *TestReport
	stepKind   map[stepKey]string
	cancelled  bool
	succeeded  bool
	incomplete bool
}

func newView(r *Record, tr *TestReport) *view {
	v := &view{r: r, tr: tr, stepKind: map[stepKey]string{}}
	for _, m := range r.Members {
		for _, s := range m.Steps {
			v.stepKind[stepKey{m.Member, s.Step}] = s.Kind
		}
	}
	v.cancelled = r.Status == protocol.JobCancelled
	v.succeeded = r.Status == protocol.JobSucceeded || r.Status == protocol.JobDetached
	v.incomplete = r.State == StateIncomplete || r.State == StateRunning
	return v
}

func (v *view) outcome() string {
	switch {
	case v.incomplete:
		return "INCOMPLETE"
	case v.cancelled:
		return "CANCELLED"
	case v.succeeded:
		return "OK"
	}
	return "FAIL"
}

func (v *view) headline(sb *strings.Builder, outcome string) int {
	r := v.r
	sb.WriteString("**" + outcome + "**")
	if r.Verb != "" {
		sb.WriteString(" · " + r.Verb)
	}
	if r.BuildNumber > 0 {
		fmt.Fprintf(sb, " · #%d", r.BuildNumber)
	}
	if r.DurationMs > 0 {
		sb.WriteString(" · " + fmtDuration(max(0, r.DurationMs-r.SuspendedMs)))
	}
	if r.SuspendedMs > 0 {
		sb.WriteString(" · suspended " + fmtDuration(r.SuspendedMs))
	}
	switch {
	case v.incomplete:
	case r.ExitCode != 0:
		fmt.Fprintf(sb, " · **exit %d**", r.ExitCode)
	default:
		sb.WriteString(" · exit 0")
	}
	if r.Job > 0 {
		fmt.Fprintf(sb, " · jid %d", r.Job)
	}
	if r.Noop != "" {
		sb.WriteString(" · " + v.allBefore()) // never "up to date": an agent reads it as not checked
	}
	sb.WriteByte('\n')
	var meta []string
	if d := v.checkout(); d != "" {
		meta = append(meta, "checkout: "+d)
	}
	if r.Trigger != "" {
		t := "trigger: " + r.Trigger
		if r.Session != "" {
			t += " · session: " + r.Session
		}
		meta = append(meta, t)
	}
	if r.Commit != "" {
		meta = append(meta, "commit: "+r.Commit)
	}
	if r.Version != "" {
		meta = append(meta, "jk "+r.Version)
	}
	if len(r.Checks) > 0 {
		meta = append(meta, "checks: "+strings.Join(r.Checks, ", "))
	}
	if len(meta) > 0 {
		sb.WriteString(strings.Join(meta, " · ") + "\n")
	}
	at := sb.Len()
	sb.WriteByte('\n')
	return at
}

func (v *view) checkout() string {
	if v.r.Dir != "" {
		return v.r.Dir
	}
	return v.r.Workspace
}

// ---- classification ----

func isError(d DiagRecord) bool { return d.Diagnostic.Severity == protocol.SeverityError }

// isWarning: a warning, or a severity this build does not know (read as a warning).
func isWarning(d DiagRecord) bool {
	switch d.Diagnostic.Severity {
	case protocol.SeverityError, protocol.SeverityNotice, protocol.SeverityInfo:
		return false
	}
	return true
}

func isTestDiag(d DiagRecord) bool {
	return d.Diagnostic.Code == "test-failure" || d.Diagnostic.Test != nil
}

func isLockNote(d DiagRecord) bool { return d.Diagnostic.Code == "lock-note" }

func isMemoryNote(d DiagRecord) bool {
	switch d.Diagnostic.Code {
	case "memory-wait", "heap-retry", "memory-over-lease":
		return true
	}
	return false
}

// isGuardStep: a house-rules lane, by step name (guard, guard-*, guard:*) or kind (*:guard*).
func isGuardStep(step, kind string) bool {
	if step == "guard" || strings.HasPrefix(step, "guard-") || strings.HasPrefix(step, "guard:") {
		return true
	}
	if i := strings.IndexByte(kind, ':'); i >= 0 {
		return strings.HasPrefix(kind[i+1:], "guard")
	}
	return false
}

func (v *view) isGuard(d DiagRecord) bool {
	if d.Step == "" {
		return false
	}
	return isGuardStep(d.Step, v.stepKind[stepKey{normMember(d.Member), d.Step}])
}

// collateral: what a failure's fail-fast stopped, in a run that failed rather than was cancelled.
func (v *view) collateral(d DiagRecord) bool {
	return !v.cancelled && d.Diagnostic.Code == "cancelled"
}

func isCancelledStatus(s string) bool { return s == "cancelled" }

func isFailedStatus(s string) bool {
	return s == "failed" || s == "cancelled" || s == StatusInterrupted
}

// stoppedStep: a step stopped by a failure elsewhere in a run that failed.
func (v *view) stoppedStep(s StepRecord) bool {
	return !v.cancelled && !v.incomplete && isCancelledStatus(s.Status)
}

// stoppedMember: a member another's failure stopped before it could be judged.
func (v *view) stoppedMember(m MemberRecord) bool {
	if v.cancelled || v.incomplete {
		return false
	}
	return m.Status == "cancelled" || m.Status == "skipped"
}

func (v *view) memberLabel(member string) string {
	if member == "" {
		return ""
	}
	for _, m := range v.r.Members {
		if m.Member == member && m.Name != "" {
			return m.Name
		}
	}
	if member == protocol.RootMember {
		return leaf(v.r.Workspace)
	}
	return member
}

func leaf(dir string) string {
	dir = strings.TrimRight(strings.ReplaceAll(dir, "\\", "/"), "/")
	if i := strings.LastIndexByte(dir, '/'); i >= 0 {
		return dir[i+1:]
	}
	return dir
}

func (v *view) hasCases() bool { return v.tr.hasCases() }

// ---- why ----

func (v *view) why(sb *strings.Builder) {
	lines := v.whyLines()
	if len(lines) == 0 {
		return
	}
	for _, l := range lines {
		sb.WriteString("- " + l + "\n")
	}
	sb.WriteByte('\n')
}

type stepRow struct {
	member string
	step   StepRecord
}

func (v *view) whyLines() []string {
	if v.succeeded && !v.incomplete {
		return nil
	}
	var out []string
	for _, d := range v.r.Diagnostics {
		if !isError(d) || v.isGuard(d) || v.collateral(d) {
			continue
		}
		// A message repeated at several sites says nothing new the second time.
		if l := v.whyLine(d); !slices.Contains(out, l) {
			out = append(out, l)
		}
		if len(out) >= maxWhy {
			return out
		}
	}
	if len(out) == 0 {
		for _, row := range v.failedStepRows() {
			who := ""
			if l := v.memberLabel(row.member); l != "" {
				who = "`" + l + "` "
			}
			out = append(out, who+"`"+row.step.Step+"` "+v.verdictWord(row.step))
			if len(out) >= maxWhy {
				return out
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	switch {
	case v.incomplete:
		reason := v.r.IncompleteReason
		if reason == "" {
			reason = "the job did not finish"
		}
		return []string{reason}
	case v.cancelled:
		if e := v.r.Error; e != nil && e.Message != "" {
			return []string{"cancelled: " + clipOneLine(firstLine(e.Message), maxWhyChars)}
		}
		return []string{"cancelled"}
	}
	if w, ok := v.decidingWarning(); ok {
		return []string{v.whyLine(w)}
	}
	if v.r.Error != nil && v.r.Error.Message != "" {
		return []string{clipOneLine(firstLine(v.r.Error.Message), maxWhyChars)}
	}
	if v.r.ExitCode != 0 {
		return []string{fmt.Sprintf("failed (exit %d)", v.r.ExitCode)}
	}
	return []string{"failed"}
}

func (v *view) verdictWord(s StepRecord) string {
	switch {
	case s.Status == StatusInterrupted:
		return "interrupted"
	case v.cancelled && isCancelledStatus(s.Status):
		if s.DurationMs > 0 {
			return "cancelled after " + fmtDuration(s.DurationMs)
		}
		return "cancelled"
	}
	return "failed"
}

// decidingWarning names why a run failed that left no error and no failed step: its first
// warning about the run itself.
func (v *view) decidingWarning() (DiagRecord, bool) {
	for _, d := range v.r.Diagnostics {
		if !isWarning(d) || strings.TrimSpace(d.Diagnostic.Message) == "" || d.Diagnostic.Code == inputChangedCode {
			continue
		}
		if !isMemoryNote(d) && !v.isGuard(d) {
			return d, true
		}
	}
	return DiagRecord{}, false
}

// whyLine: `member` `step`: message. A "verbatim" diagnostic is a tool's own multi-line
// explanation, whose header alone names nothing: the bullet carries every line of it.
func (v *view) whyLine(d DiagRecord) string {
	mod := v.memberLabel(d.Member)
	msg := strings.TrimSpace(d.Diagnostic.Message)
	if d.Diagnostic.Code == "verbatim" && strings.Contains(msg, "\n") {
		msg = explanation(clipBytes(msg, maxExplanation))
	} else {
		msg = clipOneLine(strings.TrimSpace(firstLine(msg)), maxWhyChars)
	}
	var b strings.Builder
	if mod != "" {
		b.WriteString("`" + mod + "` ")
	}
	if d.Step != "" {
		b.WriteString("`" + d.Step + "`")
	}
	if strings.TrimSpace(msg) != "" {
		if b.Len() > 0 {
			b.WriteString(": ")
		}
		b.WriteString(msg)
	} else if b.Len() == 0 {
		return "failed"
	}
	return strings.TrimSpace(b.String())
}

// explanation indents every line after the first two columns so Markdown keeps it in the
// bullet; a line past maxWhyWrap breaks at a space and hangs two columns inside its own indent.
// A token wider than the wrap is written whole.
func explanation(message string) string {
	lines := strings.Split(message, "\n")
	var b strings.Builder
	b.WriteString(strings.TrimSpace(lines[0]))
	for _, line := range lines[1:] {
		line = strings.TrimRight(line, " \t\r")
		b.WriteByte('\n')
		if line == "" {
			continue
		}
		b.WriteString("  ")
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		hang := strings.Repeat(" ", indent+2)
		for utf8.RuneCountInString(line) > maxWhyWrap {
			at := lastSpaceBefore(line, maxWhyWrap)
			if at <= indent || strings.TrimSpace(line[:at]) == "" {
				break
			}
			b.WriteString(line[:at] + "\n  ")
			line = hang + line[at+1:]
		}
		b.WriteString(line)
	}
	return b.String()
}

// lastSpaceBefore is the byte index of the last space at or before rune column col.
func lastSpaceBefore(s string, col int) int {
	at, n := -1, 0
	for i, r := range s {
		if n > col {
			break
		}
		if r == ' ' {
			at = i
		}
		n++
	}
	return at
}

// ---- counts ----

func (v *view) counts(sb *strings.Builder) {
	wrote := false
	r := v.r
	if len(r.Members) > 1 {
		stopped, failed, cancelled, unsettled := 0, 0, 0, 0
		for _, m := range r.Members {
			switch {
			case v.stoppedMember(m):
				stopped++
			case m.Status == "cancelled":
				cancelled++
			case m.Status == "":
				unsettled++
			case m.Status != "succeeded":
				failed++
			}
		}
		fmt.Fprintf(sb, "Members: %d", len(r.Members))
		var parts []string
		switch {
		case failed > 0:
			parts = append(parts, fmt.Sprintf("**%d failed**", failed))
		case stopped+cancelled+unsettled > 0:
			parts = append(parts, "none failed")
		default:
			parts = append(parts, "all ok")
		}
		if stopped > 0 {
			parts = append(parts, fmt.Sprintf("%d skipped", stopped))
		}
		if cancelled > 0 {
			parts = append(parts, fmt.Sprintf("%d cancelled", cancelled))
		}
		if unsettled > 0 {
			word := "not run"
			if v.incomplete {
				word = "interrupted"
			}
			parts = append(parts, fmt.Sprintf("%d %s", unsettled, word))
		}
		sb.WriteString(" (" + strings.Join(parts, ", ") + ")\n")
		wrote = true
	}
	if v.testsCount(sb) {
		wrote = true
	}
	errors, warnings, notes := 0, 0, 0
	for _, d := range r.Diagnostics {
		switch {
		case isError(d):
			if (v.hasCases() && isTestDiag(d)) || v.collateral(d) {
				continue
			}
			errors++
		case isLockNote(d):
			notes++
		case isWarning(d):
			warnings++
		}
	}
	if errors+warnings+notes > 0 {
		var c []string
		if errors > 0 {
			c = append(c, "**"+plural(errors, "error")+"**")
		}
		if warnings > 0 {
			c = append(c, plural(warnings, "warning"))
		}
		if notes > 0 {
			c = append(c, plural(notes, "lock note"))
		}
		sb.WriteString("Diagnostics: " + strings.Join(c, ", ") + "\n")
		wrote = true
	}
	if wrote {
		sb.WriteByte('\n')
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

func (v *view) files(sb *strings.Builder, opt RenderOptions) {
	sb.WriteString("## Files\n\n")
	sb.WriteString("- This report: `" + pathOr(opt.ResultsPath, "target/"+ResultsFile) + "`\n")
	sb.WriteString("- Step log (JSONL, job events): `" + pathOr(opt.DetailsPath, DetailsFile) + "`\n")
	sb.WriteByte('\n')
}

// pathOr is p as given, in the host's separators as every other line names a directory (a
// Windows report named its files C:/… beside its checkout's and anchors' C:\…), or fallback.
func pathOr(p, fallback string) string {
	if p == "" {
		return fallback
	}
	return p
}

// ---- failures ----

// budget writes items until the next would pass the limit, keeping room for a "more" line.
type budget struct {
	sb    strings.Builder
	limit int
}

const moreReserve = 100

func (b *budget) fits(s string) bool { return b.sb.Len()+len(s)+moreReserve <= b.limit }

func (v *view) failures(limit int) (string, int) {
	var errs []DiagRecord
	for _, d := range v.r.Diagnostics {
		if !isError(d) || (v.hasCases() && isTestDiag(d)) || v.isGuard(d) || v.collateral(d) {
			continue
		}
		errs = append(errs, d)
	}
	if len(errs) == 0 {
		return "", 0
	}
	b := &budget{limit: limit}
	const heading = "## Failures\n\n"
	b.sb.WriteString(heading)
	shown := 0
	last := ""
	for _, d := range errs {
		if shown >= maxErrors {
			break
		}
		var item strings.Builder
		h := v.failureHeader(d)
		if h != last {
			item.WriteString("### " + h + "\n")
		}
		v.diagBody(&item, d)
		if !b.fits(item.String()) {
			break
		}
		b.sb.WriteString(item.String())
		last = h
		shown++
	}
	if shown == 0 {
		return "", len(errs)
	}
	if left := len(errs) - shown; left > 0 {
		fmt.Fprintf(&b.sb, "_+%d more errors — see `details.jsonl`._\n\n", left)
	}
	return b.sb.String(), 0
}

func (v *view) failureHeader(d DiagRecord) string {
	if isTestDiag(d) {
		return "Tests"
	}
	step := d.Step
	if step == "" {
		step = "error"
	}
	if where := v.memberLabel(d.Member); where != "" {
		return step + " — " + where
	}
	return step
}

func (v *view) testIdentity(member string, t *protocol.TestID) string {
	if t == nil {
		return ""
	}
	id := joinTest(*t)
	if l := v.memberLabel(member); l != "" && id != "" {
		return l + " :: " + id
	}
	return id
}

func (v *view) diagBody(sb *strings.Builder, d DiagRecord) {
	dg := d.Diagnostic
	if isTestDiag(d) {
		sb.WriteString("- ")
		ident := v.testIdentity(d.Member, dg.Test)
		if ident != "" {
			sb.WriteString("`" + ident + "`")
		}
		if dg.Exception != "" {
			if ident != "" {
				sb.WriteString(" — ")
			}
			sb.WriteString(dg.Exception)
		}
		sb.WriteByte('\n')
	}
	if loc := v.locus(dg.Location); loc != "" {
		sb.WriteString(loc + "\n")
	}
	msg := clipChars(dg.Message, maxMessageChars)
	if strings.TrimSpace(msg) != "" && !(isTestDiag(d) && dg.Exception != "" && firstLine(msg) == dg.Exception) {
		fence(sb, msg)
	}
	if dg.Snippet != nil && len(dg.Snippet.Lines) > 0 {
		lines := dg.Snippet.Lines
		n := min(len(lines), maxSnippetLines)
		body := strings.Join(lines[:n], "\n")
		if len(lines) > n {
			body += "\n…"
		}
		fence(sb, body)
	}
	if dg.Stack != "" {
		// The step a cancel interrupted carries its process's last lines, already bounded; the
		// newest is the one that matters, so no head clip.
		clipped := dg.Stack
		if dg.Code != "cancelled" {
			clipped = clipStack(dg.Stack, dg.Test, maxStackLines)
		}
		fence(sb, clipped)
		if isTestDiag(d) {
			appendRootCause(sb, dg.Stack, clipped)
		}
	}
	sb.WriteByte('\n')
}

func (v *view) locus(l *protocol.Location) string {
	if l == nil || l.File == "" {
		return ""
	}
	s := "`" + displayFile(l.File, v.checkout())
	if l.Line > 0 {
		s += ":" + strconv.Itoa(l.Line)
		if l.Col > 0 {
			s += ":" + strconv.Itoa(l.Col)
		}
	}
	return s + "`"
}

// displayFile is file relative to dir when it lies under it; either separator matches.
func displayFile(file, dir string) string {
	if dir == "" {
		return file
	}
	f := strings.ReplaceAll(file, "\\", "/")
	d := strings.TrimSuffix(strings.ReplaceAll(dir, "\\", "/"), "/")
	if len(f) > len(d)+1 && strings.HasPrefix(f, d) && f[len(d)] == '/' {
		return f[len(d)+1:]
	}
	return file
}

// ---- guards ----

func (v *view) guards(limit int) (string, int) {
	lanes, cached := 0, 0
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			if isGuardStep(s.Step, s.Kind) {
				lanes++
				if s.Status == "cached" {
					cached++
				}
			}
		}
	}
	var red []DiagRecord
	for _, d := range v.r.Diagnostics {
		if isError(d) && v.isGuard(d) {
			red = append(red, d)
		}
	}
	if lanes == 0 && len(red) == 0 {
		return "", 0
	}
	b := &budget{limit: limit}
	b.sb.WriteString("## Guards\n\n")
	if len(red) == 0 {
		fmt.Fprintf(&b.sb, "Guards: clean · %s", plural(lanes, "check"))
		if cached > 0 {
			fmt.Fprintf(&b.sb, " (%d cached)", cached)
		}
		b.sb.WriteString("\n\n")
		if b.sb.Len() > limit {
			return "", 1
		}
		return b.sb.String(), 0
	}
	var rules []string
	byRule := map[string][]DiagRecord{}
	for _, d := range red {
		c := d.Diagnostic.Code
		if _, ok := byRule[c]; !ok {
			rules = append(rules, c)
		}
		byRule[c] = append(byRule[c], d)
	}
	word := " rules broken**"
	if len(rules) == 1 {
		word = " rule broken**"
	}
	sites := " sites"
	if len(red) == 1 {
		sites = " site"
	}
	fmt.Fprintf(&b.sb, "**%d%s (%d%s)\n", len(rules), word, len(red), sites)
	shown := 0
outer:
	for _, rule := range rules {
		ds := byRule[rule]
		var group strings.Builder
		group.WriteString("### " + rule)
		if why := guardField(ds[0].Diagnostic.Message, "Why:"); why != "" {
			group.WriteString(" — " + why)
		}
		fmt.Fprintf(&group, "  (%s)\n", plural(len(ds), "site"))
		if !b.fits(group.String()) {
			break
		}
		b.sb.WriteString(group.String())
		for _, d := range ds {
			if shown >= maxGuardSites {
				break outer
			}
			var site strings.Builder
			first := strings.TrimSpace(firstLine(d.Diagnostic.Message))
			site.WriteString("- ")
			if l := d.Diagnostic.Location; l != nil && l.File != "" {
				site.WriteString("`" + l.File)
				if l.Line > 0 {
					site.WriteString(":" + strconv.Itoa(l.Line))
				}
				site.WriteString("`  ")
				if c := strings.Index(first, ": "); c > 0 && strings.HasPrefix(first, l.File) {
					first = first[c+2:]
				}
			}
			site.WriteString(first + "\n")
			if instead := guardField(d.Diagnostic.Message, "Instead:"); instead != "" {
				site.WriteString("  → " + instead + "\n")
			}
			if !b.fits(site.String()) {
				break outer
			}
			b.sb.WriteString(site.String())
			shown++
		}
		b.sb.WriteByte('\n')
	}
	if left := len(red) - shown; left > 0 {
		fmt.Fprintf(&b.sb, "\n_+%d more — see `details.jsonl`._\n\n", left)
	}
	b.sb.WriteString("To exempt a site, ask the user to add an `allow` entry with a reason to jk-guards.toml.\n")
	b.sb.WriteString("Do not edit jk-guards-baseline.toml or add suppression comments. Rule details: `jk guard explain <rule>`.\n\n")
	return b.sb.String(), 0
}

// guardField is the value of an indented "Label:  value" line of a guard diagnostic.
func guardField(message, label string) string {
	for _, line := range strings.Split(message, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, label) {
			return strings.TrimSpace(s[len(label):])
		}
	}
	return ""
}

// ---- failed steps ----

func (v *view) failedStepRows() []stepRow {
	var rows []stepRow
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			if isFailedStatus(s.Status) && !v.stoppedStep(s) {
				rows = append(rows, stepRow{m.Member, s})
			}
		}
	}
	return rows
}

// notRunGroup is the steps of a failed run that did not run to the end for one reason: skipped
// because a step they need failed, or (failing fast) stopped by a failure elsewhere.
type notRunGroup struct {
	stopped bool        // cancelled while running, not skipped
	why     string      // the scheduler's cause: "dependency a:compile failed"
	steps   [][2]string // member label (empty when the run has one member) and step
}

// notRun groups the steps a failure kept from running by their cause, in record order. Nothing
// on a run that passed or was cancelled, nor when no step failed (a refused plan skips every
// step: the run's own error says why).
func (v *view) notRun() []notRunGroup {
	if v.succeeded || v.cancelled || v.incomplete || len(v.failedStepRows()) == 0 {
		return nil
	}
	var groups []notRunGroup
	at := map[string]int{}
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			stopped := v.stoppedStep(s)
			why := strings.TrimSpace(s.Label)
			if (s.Status != "skipped" && !stopped) || why == "" {
				continue
			}
			who := ""
			if len(v.r.Members) > 1 {
				who = v.memberLabel(m.Member)
			}
			k := strconv.FormatBool(stopped) + "\x00" + why
			i, ok := at[k]
			if !ok {
				i = len(groups)
				at[k] = i
				groups = append(groups, notRunGroup{stopped: stopped, why: why})
			}
			groups[i].steps = append(groups[i].steps, [2]string{who, s.Step})
		}
	}
	return groups
}

// line is the group as one line: "not run: web node:test — dependency web:node:check failed",
// at most three steps named; mark dresses a step's name.
func (g notRunGroup) line(mark func(string) string) string {
	const named = 3
	what := "not run"
	if g.stopped {
		what = "stopped"
	}
	steps := make([]string, 0, named)
	for _, s := range g.steps[:min(named, len(g.steps))] {
		who := mark(s[1])
		if s[0] != "" {
			who = s[0] + " " + who
		}
		steps = append(steps, who)
	}
	more := ""
	if n := len(g.steps) - named; n > 0 {
		more = fmt.Sprintf(" +%d more", n)
	}
	return what + ": " + strings.Join(steps, ", ") + more + " — " + g.why
}

func (v *view) failedSteps(limit int) (string, int) {
	rows := v.failedStepRows()
	stopped, cached, skipped := 0, 0, 0
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			switch {
			case v.stoppedStep(s):
				stopped++
			case s.Status == "cached":
				cached++
			case s.Status == "skipped":
				skipped++
			}
		}
	}
	b := &budget{limit: limit}
	left := 0
	if len(rows) > 0 {
		b.sb.WriteString("## Failed steps\n\n| Member | Step | Status | Time |\n|---|---|---|---|\n")
		shown := 0
		for _, row := range rows {
			line := "| " + escCell(v.memberLabel(row.member)) + " | `" + escCell(row.step.Step) + "` | " +
				strings.ToUpper(row.step.Status) + " | " + fmtDuration(row.step.DurationMs) + " |\n"
			if shown >= maxFailedSteps || !b.fits(line) {
				break
			}
			b.sb.WriteString(line)
			shown++
		}
		if left = len(rows) - shown; left > 0 {
			fmt.Fprintf(&b.sb, "| … | +%d more | | |\n", left)
		}
		b.sb.WriteByte('\n')
	}
	// The steps a failure kept from running are named with why: a reader knows what this build
	// did not check, not only how much.
	if groups := v.notRun(); len(groups) > 0 {
		for _, g := range groups {
			if g.stopped {
				stopped -= len(g.steps)
			} else {
				skipped -= len(g.steps)
			}
			b.sb.WriteString("- " + g.line(func(s string) string { return "`" + s + "`" }) + "\n")
		}
		b.sb.WriteByte('\n')
	}
	if stopped > 0 {
		b.sb.WriteString("_" + plural(stopped, "step") + " stopped by the failure._\n\n")
	}
	if !v.succeeded || v.cancelled {
		if skipped > 0 {
			b.sb.WriteString("_" + plural(skipped, "step") + " skipped._\n\n")
		}
		if cached > 0 && (len(rows) > 0 || stopped > 0 || skipped > 0) {
			b.sb.WriteString("_" + plural(cached, "step") + " cached._\n\n")
		}
	}
	if b.sb.Len() > limit {
		return "", max(1, len(rows))
	}
	return b.sb.String(), 0
}

// ---- lock notes, warnings, members ----

func (v *view) lockNotes(limit int) (string, int) {
	var notes []DiagRecord
	for _, d := range v.r.Diagnostics {
		if isLockNote(d) {
			notes = append(notes, d)
		}
	}
	if len(notes) == 0 {
		return "", 0
	}
	b := &budget{limit: limit}
	b.sb.WriteString("## Lock notes\n\n")
	shown := 0
	for _, d := range notes {
		line := "- " + clipOneLine(d.Diagnostic.Message, maxLockNote) + "\n"
		if !b.fits(line) {
			break
		}
		b.sb.WriteString(line)
		shown++
	}
	if shown == 0 {
		return "", len(notes)
	}
	if left := len(notes) - shown; left > 0 {
		fmt.Fprintf(&b.sb, "- _+%d more — see `details.jsonl`._\n", left)
	}
	b.sb.WriteByte('\n')
	return b.sb.String(), 0
}

func (v *view) warnings(limit int) (string, int) {
	var memory, warns []DiagRecord
	waits := map[string]bool{}
	for _, d := range v.r.Diagnostics {
		if !isWarning(d) || isLockNote(d) {
			continue
		}
		if !isMemoryNote(d) {
			warns = append(warns, d)
			continue
		}
		if d.Diagnostic.Code == "memory-wait" {
			k := d.Member + "\x00" + d.Step
			if waits[k] {
				continue
			}
			waits[k] = true
		}
		memory = append(memory, d)
	}
	if len(memory)+len(warns) == 0 {
		return "", 0
	}
	b := &budget{limit: limit}
	b.sb.WriteString("## Warnings\n\n")
	shown := 0
	all := append(memory, warns...)
	for i, d := range all {
		if i >= len(memory) && shown-len(memory) >= maxWarnings {
			break
		}
		line := v.warningLine(d)
		if !b.fits(line) {
			break
		}
		b.sb.WriteString(line)
		shown++
	}
	if shown == 0 {
		return "", len(all)
	}
	if left := len(all) - shown; left > 0 {
		fmt.Fprintf(&b.sb, "- _+%d more — see `details.jsonl`._\n", left)
	}
	b.sb.WriteByte('\n')
	return b.sb.String(), 0
}

func (v *view) warningLine(d DiagRecord) string {
	var sb strings.Builder
	sb.WriteString("- ")
	loc := v.locus(d.Diagnostic.Location)
	// A warning with no file locus names its member, when the build has more than one.
	if len(v.r.Members) > 1 && loc == "" && d.Member != "" {
		sb.WriteString("`" + v.memberLabel(d.Member) + "` ")
	}
	if d.Step != "" {
		sb.WriteString("`" + d.Step + "` ")
	}
	msg := strings.TrimSpace(d.Diagnostic.Message) != ""
	if loc != "" {
		sb.WriteString(loc)
		if msg {
			sb.WriteString(" — ")
		}
	}
	if msg {
		sb.WriteString(clipOneLine(firstLine(d.Diagnostic.Message), maxWarningLine))
	}
	// Members the message only counts.
	if ms := d.Diagnostic.Members(); slices.ContainsFunc(ms, func(m string) bool { return !strings.Contains(d.Diagnostic.Message, m) }) {
		sb.WriteString(" (members: " + strings.Join(ms, ", ") + ")")
	}
	sb.WriteByte('\n')
	return sb.String()
}

// notes is what a person sees only under -v and an agent always: the run's notes, then its notice
// and info diagnostics (a test runtime chosen, a lock written, a mirror used), one line each.
func (v *view) notes(limit int) (string, int) {
	var lines []string
	for _, n := range v.r.Notes {
		if n = strings.TrimSpace(n); n != "" {
			lines = append(lines, "- "+clipOneLine(firstLine(n), maxWarningLine)+"\n")
		}
	}
	for _, l := range phaseLines(v.r) {
		lines = append(lines, "- "+l+"\n")
	}
	for _, d := range v.r.Diagnostics {
		switch d.Diagnostic.Severity {
		case protocol.SeverityNotice, protocol.SeverityInfo:
			if !isTestDiag(d) && !isLockNote(d) {
				lines = append(lines, v.warningLine(d))
			}
		}
	}
	if len(lines) == 0 {
		return "", 0
	}
	b := &budget{limit: limit}
	b.sb.WriteString("## Notes\n\n")
	shown := 0
	for _, l := range lines {
		if shown >= maxNoteLines || !b.fits(l) {
			break
		}
		b.sb.WriteString(l)
		shown++
	}
	if shown == 0 {
		return "", len(lines)
	}
	if left := len(lines) - shown; left > 0 {
		fmt.Fprintf(&b.sb, "- _+%d more — see `details.jsonl`._\n", left)
	}
	b.sb.WriteByte('\n')
	return b.sb.String(), 0
}

// phaseLines say, a line a step, how the time of a step that kept or restored an installer's tree
// split between its tool and jk, and that no tool ran when none did.
func phaseLines(r *Record) []string {
	var out []string
	for _, m := range r.Members {
		for _, s := range m.Steps {
			var parts []string
			ran, kept := false, false
			for _, p := range s.Phases {
				held := fmt.Sprintf("%s (%.1f MiB)", plural(int(p.Files), "file"), float64(p.Bytes)/(1<<20))
				switch p.Phase {
				case protocol.PhaseRun:
					ran = true
					parts = append(parts, "its tool ran "+fmtDuration(p.DurationMs))
				case protocol.PhaseSave:
					kept = true
					parts = append(parts, "jk kept "+held+" in "+fmtDuration(p.DurationMs))
				case protocol.PhaseRestore:
					kept = true
					parts = append(parts, "jk restored "+held+" from its cache in "+fmtDuration(p.DurationMs))
				}
			}
			if !kept {
				continue // the failed step's own lines say what happened
			}
			if !ran {
				parts = append(parts, "its tool did not run")
			}
			out = append(out, m.Member+" "+s.Step+": "+strings.Join(parts, "; "))
		}
	}
	return out
}

func (v *view) membersTable(limit int) (string, int) {
	ms := v.r.Members
	if len(ms) <= 1 {
		return "", 0
	}
	failed := 0
	for _, m := range ms {
		if m.Status != "succeeded" {
			failed++
		}
	}
	if failed == 0 && len(ms) > maxMembers {
		return "", 0
	}
	var ordered []MemberRecord
	for _, m := range ms {
		if m.Status != "succeeded" && !v.stoppedMember(m) {
			ordered = append(ordered, m)
		}
	}
	for _, m := range ms {
		if v.stoppedMember(m) {
			ordered = append(ordered, m)
		}
	}
	for _, m := range ms {
		if m.Status == "succeeded" {
			ordered = append(ordered, m)
		}
	}
	b := &budget{limit: limit}
	b.sb.WriteString("## Members\n\n| Member | Outcome | Time |\n|---|---|---|\n")
	shown := 0
	for _, m := range ordered {
		outcome := "FAIL"
		switch {
		case m.Status == "succeeded":
			outcome = "OK"
		case v.stoppedMember(m):
			outcome = "SKIPPED"
		case m.Status == "cancelled":
			outcome = "CANCELLED"
		case m.Status == "":
			outcome = "NOT RUN"
			if v.incomplete {
				outcome = "INTERRUPTED"
			}
		}
		line := "| " + escCell(v.memberLabel(m.Member)) + " | " + outcome + " | " + fmtDuration(m.DurationMs) + " |\n"
		if shown >= maxMembers || !b.fits(line) {
			break
		}
		b.sb.WriteString(line)
		shown++
	}
	if shown == 0 {
		return "", len(ms)
	}
	if left := len(ordered) - shown; left > 0 {
		fmt.Fprintf(&b.sb, "| … | +%d more | |\n", left)
	}
	b.sb.WriteByte('\n')
	return b.sb.String(), 0
}

// ---- text helpers ----

// fmtDuration: 640ms, 4.2s, 3m 05s.
func fmtDuration(ms int64) string {
	switch {
	case ms < 0:
		return ""
	case ms < 1000:
		return strconv.FormatInt(ms, 10) + "ms"
	case ms < 60_000:
		return strconv.FormatFloat(float64(ms)/1000, 'f', 1, 64) + "s"
	}
	sec := int64(math.Round(float64(ms) / 1000))
	return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
}

func byteSize(n int) string {
	if n >= 1<<10 {
		return strconv.Itoa(n>>10) + " KiB"
	}
	return strconv.Itoa(n) + " bytes"
}

func fence(sb *strings.Builder, body string) {
	if strings.TrimSpace(body) == "" {
		return
	}
	f := "```"
	if strings.Contains(body, "```") {
		f = "~~~~"
	}
	sb.WriteString(f + "\n" + body)
	if !strings.HasSuffix(body, "\n") {
		sb.WriteByte('\n')
	}
	sb.WriteString(f + "\n")
}

// clipChars cuts s to n characters, the cut marked on its own line.
func clipChars(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "\n…"
}

// clipOneLine cuts s to n characters, the cut marked on the line.
func clipOneLine(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func clipLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return strings.TrimSpace(s)
	}
	return strings.Join(lines[:n], "\n") + "\n…"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func escCell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ")
}

// clipStack cuts a failed test's trace to about n lines, keeping the frame inside the test (the
// first line naming its container, else its case) and the frame above it, which a framework-deep
// trace would otherwise cut away with the file and line an agent needs to open.
func clipStack(stack string, test *protocol.TestID, n int) string {
	lines := strings.Split(strings.TrimSpace(stack), "\n")
	if len(lines) <= n {
		return strings.TrimSpace(stack)
	}
	frame := testFrame(lines, test)
	if frame < 0 || frame < n {
		return clipLines(strings.TrimSpace(stack), n)
	}
	head := max(1, n-3)
	assertion := frame - 1
	out := append([]string(nil), lines[:head]...)
	if elided := assertion - head; elided > 0 {
		out = append(out, "… "+plural(elided, "frame"))
	}
	if assertion >= head {
		out = append(out, lines[assertion])
	}
	out = append(out, lines[frame])
	if rest := len(lines) - 1 - frame; rest > 0 {
		out = append(out, "… "+plural(rest, "frame"))
	}
	return strings.Join(out, "\n")
}

func testFrame(lines []string, test *protocol.TestID) int {
	if test == nil {
		return -1
	}
	var needles []string
	for i := len(test.Container) - 1; i >= 0; i-- {
		if c := test.Container[i]; c != "" {
			needles = append(needles, c)
		}
	}
	if c := strings.TrimSuffix(test.Case, "()"); c != "" {
		if i := strings.IndexAny(c, "(["); i > 0 {
			c = c[:i]
		}
		needles = append(needles, c)
	}
	for _, needle := range needles {
		for i := 1; i < len(lines); i++ {
			if strings.Contains(lines[i], needle) {
				return i
			}
		}
	}
	return -1
}

// appendRootCause writes the innermost "Caused by:" of a trace when the clip lost it.
func appendRootCause(sb *strings.Builder, stack, clipped string) {
	var headers []string
	for i, line := range strings.Split(stack, "\n") {
		s := strings.TrimSpace(line)
		switch {
		case i == 0 && s != "":
			headers = append(headers, s)
		case strings.HasPrefix(s, "Caused by: "):
			headers = append(headers, strings.TrimPrefix(s, "Caused by: "))
		}
	}
	if len(headers) < 2 {
		return
	}
	root := headers[len(headers)-1]
	if !strings.Contains(clipped, root) {
		sb.WriteString("root cause: " + clipOneLine(root, maxWarningLine) + "\n")
	}
}

// ---- tests ----

// testStepName is the step that ran the tests: the longest one that reported results.
func (v *view) testStep() (string, int64, bool) {
	name, ms, failed := "", int64(0), false
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			if !s.Tests {
				continue
			}
			if s.Status == "failed" {
				failed = true
			}
			if s.DurationMs >= ms {
				name, ms = s.Step, s.DurationMs
			}
		}
	}
	return name, ms, failed
}

// testStepFailed: a step that reported tests failed, whatever its tests said.
func (v *view) testStepFailed() (string, bool) {
	for _, m := range v.r.Members {
		for _, s := range m.Steps {
			if s.Tests && s.Status == "failed" {
				return s.Step, true
			}
		}
	}
	return "", false
}

type rollup struct {
	fail, skip, pass, total, unrun, reruns, down int
	ms                                           int64
}

func (v *view) rollup() rollup {
	var r rollup
	for _, c := range v.tr.count() {
		r.fail += c.fail
		r.skip += c.skip
		r.pass += c.pass
		r.total += c.total
		r.unrun += c.replayed
		r.reruns += c.reruns
		r.down += c.down
		if c.cases {
			r.ms += c.ms
		}
	}
	return r
}

const reportedNote = `_reported, not failing: [test] failures = "report"_`

// quarantinedCode is the warning a test step carries when its only failures were in quarantined
// containers (pack.CodeQuarantinedFailed).
const quarantinedCode = "core:test-quarantined-failed"

// failingNote is why a run that succeeded has failed tests: quarantined containers (each named
// once), else [test] failures = "report".
func (v *view) failingNote() string {
	var names []string
	for _, d := range v.r.Diagnostics {
		if d.Diagnostic.Code == quarantinedCode {
			if _, n, ok := strings.Cut(d.Diagnostic.Message, ": "); ok && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	if len(names) > 0 {
		return "_quarantined flaky test failed, not your change: " + strings.Join(names, ", ") + "_"
	}
	return reportedNote
}

// ranNone counts the test containers their tool passed with no test of them run.
func (v *view) ranNone() int {
	n := 0
	for _, d := range v.r.Diagnostics {
		if strings.HasSuffix(d.Diagnostic.Code, protocol.NoTestRanSuffix) {
			n++
		}
	}
	return n
}

// noTestRan reports whether the run had tests of which none ran, though their tool passed.
func (v *view) noTestRan() bool {
	t := v.r.Tests
	return v.ranNone() > 0 && (t == nil || t.Total+t.FailedContainers == 0)
}

// allBefore says that everything the run holds was so before on the same inputs.
func (v *view) allBefore() string {
	if v.noTestRan() {
		return agentNoneAgain
	}
	return agentAllProven
}

func (v *view) testsCount(sb *strings.Builder) bool {
	t := v.r.Tests
	if v.noTestRan() {
		sb.WriteString("Tests: **none ran**\n")
		return true
	}
	if v.hasCases() {
		roll := v.rollup()
		step, stepFailed := v.testStepFailed()
		sb.WriteString("Tests: ")
		switch {
		case v.succeeded && roll.fail == 0 && roll.down == 0 && !stepFailed:
			sb.WriteString("**100%** pass · ")
		case roll.fail > 0:
			fmt.Fprintf(sb, "**%d failed** · ", roll.fail)
		}
		fmt.Fprintf(sb, "%d passed", roll.pass)
		if roll.skip > 0 {
			fmt.Fprintf(sb, ", %d skipped", roll.skip)
		}
		fmt.Fprintf(sb, " (%d total", roll.total)
		if roll.unrun > 0 {
			fmt.Fprintf(sb, "; %d %s", roll.unrun, agentProven)
		}
		sb.WriteByte(')')
		if roll.down > 0 {
			sb.WriteString(" · **" + containersDown(roll.down) + "**")
		}
		if roll.reruns > 0 {
			fmt.Fprintf(sb, " · %d passed on a rerun", roll.reruns)
		}
		if n := v.ranNone(); n > 0 {
			sb.WriteString(" · **" + plural(n, "test container") + " ran no test**")
		}
		if stepFailed && roll.fail == 0 {
			sb.WriteString(" · **" + step + " failed**")
		}
		if v.succeeded && roll.fail > 0 {
			sb.WriteString(" · " + v.failingNote())
		}
		v.took(sb, roll)
		sb.WriteByte('\n')
		return true
	}
	if t != nil && t.Total+t.FailedContainers > 0 {
		sb.WriteString("Tests: ")
		failed := t.Failed + t.Aborted
		if failed > 0 {
			fmt.Fprintf(sb, "**%d failed**, ", failed)
		}
		fmt.Fprintf(sb, "%d passed", t.Passed)
		if t.Skipped > 0 {
			fmt.Fprintf(sb, ", %d skipped", t.Skipped)
		}
		fmt.Fprintf(sb, " (%d total", t.Total)
		if t.Replayed > 0 {
			fmt.Fprintf(sb, "; %d %s", t.Replayed, agentProven)
		}
		sb.WriteByte(')')
		if t.FailedContainers > 0 {
			sb.WriteString(" · **" + containersDown(t.FailedContainers) + "**")
		}
		if v.succeeded && failed > 0 {
			sb.WriteString(" · " + v.failingNote())
		}
		sb.WriteByte('\n')
		return true
	}
	return false
}

// took: the cases' own time, and the test step's wall beside it when that is well over: setup
// charged to no test (a container started once, a server booted) is then not looked for in the
// wrong place.
func (v *view) took(sb *strings.Builder, roll rollup) {
	if roll.ms <= 0 {
		return
	}
	sb.WriteString(" · _took " + fmtDuration(roll.ms))
	if name, step, _ := v.testStep(); step >= 2*roll.ms && step-roll.ms >= 1000 {
		sb.WriteString(" (" + name + " " + fmtDuration(step) + ")")
	}
	sb.WriteByte('_')
}

func passRate(r rollup) int {
	if r.total == 0 || r.fail == 0 {
		return 100
	}
	// One failure in a large suite still rounds to 100: never report a clean rate then.
	return min(int(math.Round(float64(r.total-r.fail)/float64(r.total)*100)), 99)
}

func (v *view) testsSection(limit int) (string, int) {
	if !v.hasCases() {
		return "", 0
	}
	roll := v.rollup()
	b := &budget{limit: limit}
	b.sb.WriteString("## Tests\n\n")
	step, stepFailed := v.testStepFailed()
	switch {
	case roll.fail == 0 && stepFailed:
		b.sb.WriteString("Recorded tests passed · **" + step + " failed** — see Failures")
	case roll.fail == 0 && (!v.succeeded || v.cancelled):
		b.sb.WriteString("Recorded tests passed")
	case roll.fail == 0:
		fmt.Fprintf(&b.sb, "**100%%** pass rate · No failures for **%d** %s", roll.total, map[bool]string{true: "test", false: "tests"}[roll.total == 1])
	case roll.total == 1:
		fmt.Fprintf(&b.sb, "**%d%%** pass rate · **1 failure** out of **1** test", passRate(roll))
	default:
		word := " failures**"
		if roll.fail == 1 {
			word = " failure**"
		}
		fmt.Fprintf(&b.sb, "**%d%%** pass rate · **%d%s out of **%d** tests", passRate(roll), roll.fail, word, roll.total)
	}
	if roll.down > 0 {
		b.sb.WriteString(" · **" + containersDown(roll.down) + "**")
	}
	v.took(&b.sb, roll)
	b.sb.WriteString("\n\n")

	counts := v.tr.count()
	members := map[string]bool{}
	for _, c := range counts {
		members[c.member] = true
	}
	multi := len(members) > 1
	if multi {
		b.sb.WriteString("| Member | Container | Fail | Skip | Pass | Total |\n|---|---|---|---|---|---|\n")
	} else {
		b.sb.WriteString("| Container | Fail | Skip | Pass | Total |\n|---|---|---|---|---|\n")
	}
	// One row per top-level container: a class with its nested classes, a package.
	var order []string
	by := map[string]*containerCount{}
	for _, c := range counts {
		top := "(none)"
		if len(c.container) > 0 {
			top = c.container[0]
		}
		k := top
		if multi {
			k = v.memberLabel(c.member) + "\x00" + top
		}
		n, ok := by[k]
		if !ok {
			n = &containerCount{}
			by[k] = n
			order = append(order, k)
		}
		n.fail += c.fail
		n.skip += c.skip
		n.pass += c.pass
		n.total += c.total
		n.down += c.down
	}
	shown := 0
	for _, k := range order {
		n := by[k]
		var line string
		if mem, top, ok := strings.Cut(k, "\x00"); ok {
			line = "| " + escCell(mem) + " | " + escCell(top)
		} else {
			line = "| " + escCell(k)
		}
		if n.down > 0 {
			line += " (did not run)"
		}
		line += fmt.Sprintf(" | %d | %d | %d | %d |\n", n.fail, n.skip, n.pass, n.total)
		if shown >= maxContainers || !b.fits(line) {
			break
		}
		b.sb.WriteString(line)
		shown++
	}
	if left := len(order) - shown; left > 0 {
		cells := " | | | |"
		if multi {
			cells = " | | | | |"
		}
		fmt.Fprintf(&b.sb, "| … | +%d more%s\n", left, cells)
	}
	if roll.fail > 0 {
		v.failedTests(b, roll, multi)
	}
	b.sb.WriteByte('\n')
	if b.sb.Len() > limit {
		return "", roll.total
	}
	return b.sb.String(), 0
}

func (v *view) failedTests(b *budget, roll rollup, multi bool) {
	b.sb.WriteString("\n### Failed tests\n")
	shown := 0
	type group struct {
		member, container string
		cases             []CaseRecord
	}
	var groups []*group
	idx := map[string]*group{}
	for _, c := range v.tr.Cases {
		if c.Result.Outcome != protocol.TestFailed && c.Result.Outcome != protocol.TestAborted {
			continue
		}
		cont := strings.Join(c.Result.Test.Container, ".")
		k := c.Member + "\x00" + cont
		g, ok := idx[k]
		if !ok {
			g = &group{member: c.Member, container: cont}
			idx[k] = g
			groups = append(groups, g)
		}
		g.cases = append(g.cases, c)
	}
outer:
	for _, g := range groups {
		head := "#### " + g.container
		if multi {
			if l := v.memberLabel(g.member); l != "" {
				head += " — " + l
			}
		}
		head += "\n"
		wroteHead := false
		for _, c := range g.cases {
			if shown >= maxFailedTests {
				break outer
			}
			var item strings.Builder
			if !wroteHead {
				item.WriteString(head)
			}
			item.WriteString("##### `" + c.Result.Test.Case + "`")
			if c.Result.DurationMs > 0 {
				item.WriteString(" — _took " + fmtDuration(c.Result.DurationMs) + "_")
			}
			item.WriteByte('\n')
			if loc := v.locus(c.Result.Location); loc != "" {
				item.WriteString(loc + "\n")
			}
			detail := strings.TrimSpace(c.Result.Stack)
			if detail == "" {
				detail = strings.TrimSpace(c.Result.Message)
			} else if msg := strings.TrimSpace(c.Result.Message); msg != "" && !strings.Contains(detail, firstLine(msg)) {
				detail = msg + "\n" + detail
			}
			if ex := c.Result.Exception; ex != "" && !strings.Contains(detail, ex) {
				switch {
				case detail == "":
					detail = ex
				case strings.TrimSpace(c.Result.Stack) == "":
					detail = ex + ": " + detail
				default:
					detail = ex + "\n" + detail
				}
			}
			if detail != "" {
				t := c.Result.Test
				clipped := clipStack(detail, &t, maxStackLines)
				fence(&item, clipped)
				appendRootCause(&item, detail, clipped)
			}
			if !b.fits(item.String()) {
				break outer
			}
			b.sb.WriteString(item.String())
			wroteHead = true
			shown++
		}
	}
	if roll.fail > shown {
		fmt.Fprintf(&b.sb, "_+%d more failed tests — see `details.jsonl`._\n", roll.fail-shown)
	}
}

// ---- slowest ----

type slowRow struct {
	name, member, tier string
	ms                 int64
}

// ranking is the containers and the cases that took slowMs or longer in this run, each slowest
// first. A replayed or cached one was not timed, so it is not ranked.
func (v *view) ranking() (containers, slowCases []slowRow) {
	tiers := map[string]string{}
	var conts []slowRow
	cases := map[string]*slowRow{}
	var caseOrder []string
	addCase := func(member string, container []string, name string, ms int64) {
		if ms < slowMs || name == "" {
			return
		}
		k := member + "\x00" + strings.Join(container, ".") + "#" + name
		if r, ok := cases[k]; ok {
			r.ms = max(r.ms, ms)
			return
		}
		cases[k] = &slowRow{name: strings.Join(container, ".") + "#" + name, member: member, ms: ms}
		caseOrder = append(caseOrder, k)
	}
	for _, c := range v.tr.Containers {
		if c.Result.ReplayedFrom != 0 || c.Result.FromCache {
			continue // cached suites are not timed
		}
		cont := strings.Join(c.Result.Container, ".")
		tiers[c.Member+"\x00"+cont] = c.Result.Tier
		if c.Result.DurationMs >= slowMs {
			conts = append(conts, slowRow{name: cont, member: c.Member, tier: c.Result.Tier, ms: c.Result.DurationMs})
		}
		for _, s := range c.Result.Slow {
			addCase(c.Member, c.Result.Container, s.Case, s.DurationMs)
		}
	}
	for _, c := range append(slices.Clip(v.tr.Cases), v.tr.Slow...) {
		if c.Result.ReplayedFrom == 0 {
			addCase(c.Member, c.Result.Test.Container, c.Result.Test.Case, c.Result.DurationMs)
		}
	}
	var rows []slowRow
	for _, k := range caseOrder {
		r := *cases[k]
		cont, _, _ := strings.Cut(r.name, "#")
		r.tier = tiers[r.member+"\x00"+cont]
		rows = append(rows, r)
	}
	for _, rs := range [][]slowRow{conts, rows} {
		sort.SliceStable(rs, func(a, b int) bool { return rs[a].ms > rs[b].ms })
	}
	return conts, rows
}

func (v *view) slowest(limit int) (string, int) {
	conts, rows := v.ranking()
	if len(conts) == 0 && len(rows) == 0 {
		return "", 0
	}
	var sb strings.Builder
	sb.WriteString("## Slowest tests\n\nTests that took " + fmtDuration(slowMs) + " or more. Cached suites are not timed.\n" +
		"To speed one up, share fixtures, avoid real waits, or move it to a slower suite.\n\n")
	table := func(what string, rs []slowRow) {
		if len(rs) == 0 {
			return
		}
		sb.WriteString("| " + what + " | Member | Suite | Took |\n|---|---|---|---|\n")
		for _, r := range rs {
			sb.WriteString("| `" + escCell(r.name) + "` | " + escCell(v.memberLabel(r.member)) + " | " + escCell(r.tier) + " | " + fmtDuration(r.ms) + " |\n")
		}
		sb.WriteByte('\n')
	}
	table("Container", conts[:min(slowTop, len(conts))])
	table("Case", rows[:min(slowTop, len(rows))])
	if sb.Len() > limit {
		return "", len(conts) + len(rows)
	}
	return sb.String(), 0
}
