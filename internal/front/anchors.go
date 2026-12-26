package front

import (
	"context"
	"encoding/json"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/protocol"
)

// anchorWait bounds how long a verdict waits for the refresh its build's anchors need.
const anchorWait = 10 * time.Second

// anchorLimit bounds the check itself, which a verdict that stopped waiting leaves running: its
// result goes to the run's anchors file. It is long enough for the refresh and exact passes of a
// large workspace on a busy machine.
const anchorLimit = 2 * time.Minute

// buildVerbs are the verbs after which a passing run names the places an edit left stale.
var buildVerbs = []string{"build", "test", "compile", "check", "vet", "lint", "package", "dist"}

// anchorPush says, after a passing build, what an edit left under an old name: it refreshes the
// workspace's graph (whose refresh hook updates the stale record) and renders the lines, once per
// run, for both the MCP verdict and the run's results file. Only a graph-active workspace
// (graphsvc active.go: a graph question, a refactoring or an agent's MCP session activated it in
// the last 14 days) has a graph to compare with; for any other the build does no graph work at
// all, CI or not, and the run says so in one line (notActive).
type anchorPush struct {
	svc    *anchors.Service
	graphs *graphsvc.Service

	wait, limit time.Duration // anchorWait and anchorLimit; tests shorten them

	mu   sync.Mutex
	runs map[string]*pushRun
	// sessions are the MCP sessions' labels ("claude-code 3f9a") of the jobs they submitted, by
	// job: the session a verdict's overlap line is for (the run record carries none).
	sessions map[int64]string
	// jobs are the build-shaped jobs running, by directory, and lastEnd when one last ended
	// there: the refresh after a build waits for the workspace to be quiet (quietBefore).
	jobs    map[string]int
	lastEnd map[string]time.Time

	// wmu orders the anchors files' writes with the runs that settle and with the stale record's
	// changes: latestRun is the build number of the run whose results the latest copy at each path
	// holds; written is the last run whose anchors file was written, by workspace root, which a
	// change of the record rewrites (recordChanged).
	wmu       sync.Mutex
	latestRun map[string]int64
	written   map[string]writtenRun
}

// writtenRun is a run whose anchors file was written, and the file's text.
type writtenRun struct {
	rec  *journal.Record
	r    *pushRun
	body string
}

// quietFor is how long a workspace must have run no build-shaped job before the refresh after a
// build starts: the next command of a script or an agent (the jk test after a jk build) starts
// within it, and the refresh (reading the build's fact reports: 0.15–0.25 s of every core on a
// mid-sized project) then runs after that job rather than beside it. maxQuietWait bounds the wait.
const (
	quietFor     = 150 * time.Millisecond
	maxQuietWait = 30 * time.Second
)

// jobStarted and jobEnded track the build-shaped jobs of dir (Front.observe, on the job's event
// path: they do not block).
func (a *anchorPush) jobStarted(dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jobs == nil {
		a.jobs = map[string]int{}
	}
	a.jobs[filepath.Clean(dir)]++
}

func (a *anchorPush) jobEnded(dir string) {
	dir = filepath.Clean(dir)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jobs[dir]--; a.jobs[dir] <= 0 {
		delete(a.jobs, dir)
	}
	if a.lastEnd == nil || len(a.lastEnd) > 1024 {
		a.lastEnd = map[string]time.Time{}
	}
	a.lastEnd[dir] = time.Now()
}

// quietBefore waits until no build-shaped job under root has run for quietFor, at most
// maxQuietWait (or ctx's end): the work after a build is not the next job's.
func (a *anchorPush) quietBefore(ctx context.Context, root string) {
	root = filepath.Clean(root)
	deadline := time.Now().Add(maxQuietWait)
	for {
		a.mu.Lock()
		busy, last := false, time.Time{}
		for d, n := range a.jobs {
			if n > 0 && within(d, root) {
				busy = true
			}
		}
		for d, t := range a.lastEnd {
			if within(d, root) && t.After(last) {
				last = t
			}
		}
		a.mu.Unlock()
		wait := quietFor - time.Since(last)
		if busy {
			wait = quietFor
		}
		if wait <= 0 || time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// within reports whether dir is root or below it.
func within(dir, root string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// noteSession records that session submitted job.
func (a *anchorPush) noteSession(job int64, session string) {
	if a == nil || session == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions == nil || len(a.sessions) > 4096 {
		a.sessions = map[int64]string{}
	}
	a.sessions[job] = session
}

func (a *anchorPush) sessionOf(job int64) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[job]
}

// anchorsFile is where a graph-active workspace's passing build gets its stale-anchor lines,
// beside both copies of its results file. The check needs a graph refresh, which runs once the
// build has settled (and the workspace is quiet), so the results file, whole when the build
// returns, says the check is running and names this file; the file appears, written whole, when
// the check is done.
const anchorsFile = "jk-anchors.md"

// pushRun is one passing run's stale-anchor lines: decided when the run settles (active), computed
// once (compute), for the MCP verdict and the run's anchors file.
type pushRun struct {
	done    chan struct{}
	started bool
	// active says the workspace was graph-active when the run settled: the lines need a refresh.
	active bool
	// own and latest are the run's results files, as the journal wrote them ("" when the run did
	// not settle through this daemon's journal; latest "" when no latest copy was written).
	own, latest string
	// text is the lines with their follow-up calls as tools (an MCP verdict); cli the same with
	// them as jk's command line (a verdict read in a shell).
	text, cli string
	checked   bool // the check ran (text "" then means nothing is stale)
	// root is the workspace whose stale record the check read, places the record's places then,
	// and overlap the verdict's line about other sessions ("" when none): the anchors file is
	// rendered from them when it is written (anchorsMarkdown).
	root    string
	places  []anchors.Place
	overlap string
}

func newAnchorPush(svc *anchors.Service, g *graphsvc.Service) *anchorPush {
	a := &anchorPush{svc: svc, graphs: g, wait: anchorWait, limit: anchorLimit, runs: map[string]*pushRun{}}
	svc.OnChange(a.recordChanged)
	return a
}

// passing reports whether rec is a passing build-shaped run: the runs that name what an edit left
// under an old name.
func passing(rec *journal.Record) bool {
	return rec != nil && rec.Status == protocol.JobSucceeded && slices.Contains(buildVerbs, rec.Verb)
}

func runKey(rec *journal.Record) string {
	return rec.Workspace + "#" + strconv.FormatInt(rec.BuildNumber, 10)
}

// runLocked is rec's pushRun, made (and its workspace's state decided) when it is new. a.mu is
// held.
func (a *anchorPush) runLocked(rec *journal.Record) *pushRun {
	key := runKey(rec)
	if r := a.runs[key]; r != nil {
		return r
	}
	r := &pushRun{done: make(chan struct{}), active: a.graphs.Active(rec.Workspace)}
	a.runs[key] = r
	if len(a.runs) > 256 {
		for k, o := range a.runs {
			if k != key {
				select {
				case <-o.done:
					delete(a.runs, k)
				default:
				}
			}
		}
	}
	return r
}

// start computes r's lines once, in the build's environment env (its submit's; nil when it sent
// none or is not known): the refresh and its exact passes run in it.
func (a *anchorPush) start(rec *journal.Record, env map[string]string) *pushRun {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.runLocked(rec)
	if !r.started {
		r.started = true
		go func() {
			defer close(r.done)
			a.compute(rec, r, env)
		}()
	}
	return r
}

// forRun is the run's lines for its verdict, their calls in form ("" when there are none or the
// run did not pass; notActive when the workspace is not graph-active), computed once and waited
// for at most anchorWait. Past that the lines say that the check still runs and where its result
// will be: a verdict without them reads as "nothing is stale".
func (a *anchorPush) forRun(rec *journal.Record, env map[string]string, form callform.Form) string {
	if !passing(rec) {
		return ""
	}
	r := a.start(rec, env)
	select {
	case <-r.done:
		if form == callform.CLI {
			return r.cli
		}
		return r.text
	case <-time.After(a.wait):
		a.mu.Lock()
		file := r.file()
		a.mu.Unlock()
		return stillChecking(rec, file)
	}
}

// stillChecking is what a verdict says when the check outlasts its wait; file is the run's anchors
// file ("" when its results went nowhere).
func stillChecking(rec *journal.Record, file string) string {
	text := "Stale anchors are still being checked"
	if file != "" {
		text += fmt.Sprintf(": read %s for build #%d's result", file, rec.BuildNumber)
	}
	return text + "\n"
}

// file is where the run's anchors file will be: beside the latest copy of its results when there is
// one, else beside its own; "" before the run settled. The caller holds a.mu.
func (r *pushRun) file() string {
	switch {
	case r.latest != "":
		return filepath.Join(filepath.Dir(r.latest), anchorsFile)
	case r.own != "":
		return filepath.Join(filepath.Dir(r.own), anchorsFile)
	}
	return ""
}

// notFinished is what a passing build's verdict says when its check was given up.
const notFinished = "Stale anchors not checked:\n" +
	"the graph refresh after the build did not finish\n"

// notActive is what a passing build's results say when its workspace is not graph-active: no
// stale-anchor check ran, and why.
const notActive = "Stale anchors not checked:\n" +
	"no active graph: a graph question (jk code) or an agent session starts one\n" +
	"an unused graph is deleted after 14 days\n"

// resultsTail is the journal's ResultsTail: the section a passing build's results file ends with,
// in the file as the journal writes it when the run settles. A workspace that is not graph-active
// gets notActive (no graph work); a graph-active one gets a section that says the check is
// running and where its result will be (afterJob writes it). It runs on the job's settle and
// does not block: a stat, and the removal of the previous run's anchors file beside the latest
// copy, which no longer describes the latest run.
func (a *anchorPush) resultsTail(rec *journal.Record, own, latest string) string {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	if latest != "" {
		if a.latestRun == nil || len(a.latestRun) > 1024 {
			a.latestRun = map[string]int64{}
		}
		a.latestRun[filepath.Clean(latest)] = rec.BuildNumber
		_ = os.Remove(filepath.Join(filepath.Dir(latest), anchorsFile))
	}
	if !passing(rec) {
		return ""
	}
	a.mu.Lock()
	r := a.runLocked(rec)
	r.own, r.latest = own, latest
	where := r.file()
	a.mu.Unlock()
	work := "none"
	if r.active {
		work = "refresh"
	}
	// The phase trace says which work the run gets (none, a refresh).
	phases.Mark("settle.anchors", time.Now(), "job", rec.Job, "work", work)
	if !r.active {
		return anchors.Markdown(notActive)
	}
	return "## Stale anchors being checked\n\n" +
		"- the graph refresh after this build runs once the workspace is quiet\n" +
		"- its result will be in `" + where + "`\n"
}

// compute sets r's lines, their calls as tools and as jk's command line, and whether the check
// ran: notActive for a workspace that was not graph-active when the run settled, else what the
// refreshed graph's stale record holds.
func (a *anchorPush) compute(rec *journal.Record, r *pushRun, env map[string]string) {
	if !r.active {
		r.text, r.cli, r.checked = notActive, notActive, true
		return
	}
	ws := rec.Workspace
	ctx, cancel := context.WithTimeout(graphsvc.WithEnv(context.Background(), env), a.limit)
	defer cancel()
	a.quietBefore(ctx, ws)
	refreshStart := time.Now()
	v, ran, err := a.graphs.Background(ctx, ws)
	phases.Mark("afterJob.refresh", refreshStart, "job", rec.Job)
	if err != nil || !ran {
		r.text, r.cli = notFinished, notFinished
		return
	}
	r.root, r.places = v.Root, a.svc.Places(v.Root)
	session := a.sessionOf(rec.Job)
	r.overlap = a.svc.Overlaps.Line(v.Root, session, session, time.Now(), func(files []string) map[string]bool {
		return anchors.AnchorsOf(v.Graph, files)
	})
	r.text, r.cli = withLine(anchors.Tail(r.places, callform.MCP), r.overlap), withLine(anchors.Tail(r.places, callform.CLI), r.overlap)
	r.checked = true
}

// withLine is text with line after it, when there is one.
func withLine(text, line string) string {
	if line == "" {
		return text
	}
	return text + line + "\n"
}

// anchorsMarkdown is a run's anchors file: the check's lines, or that nothing is stale, or that
// the check did not finish. now is the stale record as the file is written: a place the check
// found that the record has dropped since (a later edit or rename changed its file) is not
// listed, as the file is read after it.
func anchorsMarkdown(build int64, r *pushRun, now []anchors.Place) string {
	md := "# Stale anchors after build " + strconv.FormatInt(build, 10) + "\n\n"
	if !r.checked {
		return md + "## Stale anchors not checked\n\n- the graph refresh after the build did not finish\n"
	}
	var still []anchors.Place
	for _, p := range r.places {
		if slices.Contains(now, p) {
			still = append(still, p)
		}
	}
	text := withLine(anchors.Tail(still, callform.MCP), r.overlap)
	if text == "" {
		return md + "## No stale anchors\n\n- no place still uses a name an edit changed\n"
	}
	return md + anchors.Markdown(text)
}

// afterJob runs once a passing build-shaped job settled: it computes the run's lines in the
// build's environment and, for a graph-active workspace, writes them whole (a new file renamed
// over the old) beside the run's results file and, while it is still the latest run, beside the
// latest copy. The results file itself is the journal's alone: written once, when the run
// settled (resultsTail).
func (f *Front) afterJob(job int64, env map[string]string) {
	if f.push == nil || f.cfg.Pipeline == nil {
		return
	}
	j := f.cfg.Pipeline.Journal()
	if j == nil {
		return
	}
	// The run settled before its job-finished event was sent; the loop is for a record another
	// writer is still finishing.
	var s *journal.Summary
	for i := 0; i < 200; i++ {
		if got, ok := j.FindJob(job); ok && got.State != journal.StateRunning {
			s = got
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if s == nil {
		return
	}
	rec, err := j.Get(s.Workspace, s.BuildNumber)
	if err != nil || !passing(rec) {
		return
	}
	pushStart := time.Now()
	r := f.push.start(rec, env)
	<-r.done // compute is bounded (anchorLimit)
	if !r.active || r.own == "" {
		return
	}
	f.push.writeAnchors(rec, r)
	phases.Mark("afterJob.anchors", pushStart, "job", job)
}

// forget drops the last run remembered of root, whose graph is gone.
func (a *anchorPush) forget(root string) {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	delete(a.written, root)
}

// writeAnchors writes r's anchors file beside the run's own results file and, while rec is the
// latest run there, beside the latest copy; never into a directory that is gone (a jk clean
// after the build). The file is rendered from the stale record as it is now, under wmu, and the
// run is remembered for recordChanged: whichever of a write and a change of the record comes
// last, the file never lists a place the record has dropped.
func (a *anchorPush) writeAnchors(rec *journal.Record, r *pushRun) {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	body := a.writeLocked(rec, r, "")
	if r.checked && r.root != "" {
		if a.written == nil || len(a.written) > 1024 {
			a.written = map[string]writtenRun{}
		}
		a.written[r.root] = writtenRun{rec: rec, r: r, body: body}
	}
}

// render is r's anchors file as it would be written now.
func (a *anchorPush) render(rec *journal.Record, r *pushRun) string {
	var now []anchors.Place
	if r.root != "" {
		now = a.svc.Places(r.root)
	}
	return anchorsMarkdown(rec.BuildNumber, r, now)
}

// writeLocked writes the run's anchors file unless its text is was; wmu is held.
func (a *anchorPush) writeLocked(rec *journal.Record, r *pushRun, was string) string {
	md := a.render(rec, r)
	if md == was {
		return md
	}
	body := []byte(bom + md)
	write := func(results string, perm os.FileMode) {
		_ = cas.WriteFileAtomicExisting(filepath.Join(filepath.Dir(results), anchorsFile), body, perm)
	}
	write(r.own, 0o600)
	if r.latest != "" && a.latestRun[filepath.Clean(r.latest)] == rec.BuildNumber {
		write(r.latest, 0o644)
	}
	return md
}

// recordChanged rewrites the anchors file of the last run written in root when the stale record
// changed after it: a place a later edit took away is no longer listed (the anchors service's
// OnChange, on the refresh's goroutine).
func (a *anchorPush) recordChanged(root string) {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	w, ok := a.written[root]
	if !ok {
		return
	}
	w.body = a.writeLocked(w.rec, w.r, w.body)
	a.written[root] = w
}

// bom leads the anchors file as it leads the results file: PowerShell 5.1 reads a file without
// one in the ANSI codepage.
const bom = "\uFEFF"

// settledOK reports whether a job-finished event's outcome succeeded.
func settledOK(raw json.RawMessage) bool {
	var e struct {
		Outcome struct {
			Status protocol.JobStatus `json:"status"`
		} `json:"outcome"`
	}
	return json.Unmarshal(raw, &e) == nil && e.Outcome.Status == protocol.JobSucceeded
}

// activateGraph marks the workspace holding dir graph-active: an agent's MCP session made its
// first call there (graphsvc active.go).
func (f *Front) activateGraph(dir string) {
	if f.graphs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := f.graphs.svc.Activate(ctx, dir); err != nil && f.log != nil {
		f.log.Debug("graph: an MCP session's workspace not marked active", "dir", dir, "err", err)
	}
}
