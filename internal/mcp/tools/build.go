package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/mcp"
)

// Wait bounds.
const (
	// maxWaitS caps one wait; an agent calls build(jid=N) to keep waiting.
	maxWaitS = 3600
	// defaultWaitS is how long a call parks when it names no timeout_s: under
	// the shortest tool-call timeout among common MCP clients.
	defaultWaitS = 240
	// shortClientWaitS is the park for a client that gives up on a request
	// after 60 s and then cancels it: answering TIMEOUT first keeps the job.
	shortClientWaitS = 55
)

// shortClients are clientInfo.names of hosts with that 60 s timeout.
var shortClients = []string{"Cursor"}

// buildDescription is the build card; kinds are the job kinds the backend starts, test first.
func buildDescription(kinds []string) string {
	k := "test"
	if len(kinds) > 0 {
		k = kinds[0] + " (default)"
		if len(kinds) > 1 {
			k += "|" + strings.Join(kinds[1:], "|")
		}
	}
	return "Build and wait; the reply is the verdict. kind=" + k + "; jid=N waits; id=<id> rereads."
}

// jobFields are the job fields a build call may carry, as the decoder reads them.
var jobFields = map[string]string{
	"kind": "string", "dir": "string", "members": "list", "tests": "list", "suites": "list",
	"include_tags": "list", "exclude_tags": "list", "affected": "bool", "skip_tests": "bool", "deadline_s": "int",
	"check": "bool",
}

// runFields are the arguments build and the job tools read themselves.
var runFields = []string{goalArg, "wait", "timeout_s", "jid", "id", "decision", "action"}

func (s *Set) buildTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("kind", mcp.String()),
		mcp.P("dir", mcp.String()),
		mcp.P("members", mcp.Strings()),
		mcp.P("tests", mcp.Strings()),
		mcp.P("suites", mcp.Strings()),
		mcp.P("jid", mcp.Integer()),
		mcp.P("id", mcp.String()),
		mcp.P("decision", mcp.String()),
	}
	var kinds []string
	if s.b.Jobs != nil {
		kinds = s.b.Jobs.JobKinds()
	}
	return &tool{mcp.Spec{Name: "build", Description: buildDescription(kinds), Input: withGoal(props)}, s.build}
}

func (s *Set) build(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
	if d := strings.TrimSpace(c.Str("decision")); d != "" {
		return s.resumeDecision(ctx, c, d)
	}
	return s.buildJob(ctx, c)
}

// buildJob is build past a decision: the job, a wait on one, or an earlier verdict.
func (s *Set) buildJob(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
	if s.b.Jobs == nil {
		return mcp.ErrorText(unavailable("build") + "\n"), nil
	}
	if jid, ok := c.Int("jid"); ok {
		return mcp.Text(s.await(ctx, c, jid, "")), nil
	}
	kind := strings.ToLower(strings.TrimSpace(c.Str("kind")))
	if id := strings.TrimSpace(c.Str("id")); kind == "" && id != "" {
		return s.earlier(ctx, c, id)
	}
	if kinds := s.b.Jobs.JobKinds(); kind != "" && !slices.Contains(kinds, kind) {
		return mcp.Result{}, mcp.InvalidParams("kind=%s is not a job this jkd runs; build takes %s", kind, strings.Join(kinds, ", "))
	}
	return s.runJob(ctx, c, "")
}

// publishArgs are what the publish tool reads besides upload.
var publishArgs = []string{goalArg, "dir", "members", "skip_tests", "wait", "timeout_s", "decision"}

// publishTool is the old tool's publish: a dry run unless upload=true, which sends the members'
// signed files to the repository the project names, under the login jkd holds for it.
func (s *Set) publishTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("dir", mcp.String()),
		mcp.P("members", mcp.Strings()),
		mcp.P("upload", mcp.Boolean("Send to the project's repository (default: a dry run that sends nothing)")),
		mcp.P("skip_tests", mcp.Boolean()),
	}
	spec := mcp.Spec{Name: "publish",
		Description: "Dry-run the publish (tests, signed files); upload=true sends them to the project's repository under jkd's stored login.",
		Input:       withGoal(props)}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Jobs == nil {
			return mcp.ErrorText(unavailable("publish") + "\n"), nil
		}
		rest := map[string]any{}
		for k, v := range c.Args {
			if k != "upload" {
				rest[k] = v
			}
		}
		if unknown := c.WithArgs(rest).Unknown(publishArgs...); len(unknown) > 0 {
			return mcp.Result{}, mcp.InvalidParams("publish does not take %s", strings.Join(unknown, ", "))
		}
		job, err := decodeJob(c.WithArgs(rest), "publish")
		if err != nil {
			return mcp.Result{}, err
		}
		job.Publish = &PublishSpec{Upload: c.Flag("upload")}
		return s.runSpec(ctx, c, job)
	}}
}

// runJob starts the job a call asks for and, unless wait=false, parks for it
// and answers its verdict. pinnedKind is the kind of a tool that starts one
// kind (deps' lock); "" reads arguments.kind, default test.
func (s *Set) runJob(ctx context.Context, c *mcp.Call, pinnedKind string) (mcp.Result, error) {
	spec, err := decodeJob(c, pinnedKind)
	if err != nil {
		return mcp.Result{}, err
	}
	return s.runSpec(ctx, c, spec)
}

// runSpec starts spec and, unless wait=false, parks for it and answers its verdict.
func (s *Set) runSpec(ctx context.Context, c *mcp.Call, spec JobSpec) (mcp.Result, error) {
	if o, ok := s.b.Jobs.(Outward); ok && o.Outward(spec) {
		t := s.byName[c.Name]
		if t == nil {
			t = s.byName["build"]
		}
		stop, err := s.confirmOutward(ctx, c, t, "outward-"+spec.Kind, outwardQuestion(c, spec), "Yes, run it")
		if err != nil {
			return mcp.Result{}, err
		}
		if stop != nil {
			return *stop, nil
		}
	}
	jid, err := s.b.Jobs.Submit(ctx, spec)
	if err != nil {
		return failed(err)
	}
	if !c.FlagOr("wait", true) {
		return mcp.Text(running(spec.Kind, jid)), nil
	}
	return mcp.Text(s.await(ctx, c, jid, spec.Kind)), nil
}

// outwardQuestion is the decision an outward job waits on: what it does, where, and for which
// agent and goal.
func outwardQuestion(c *mcp.Call, spec JobSpec) string {
	what := spec.Kind
	if spec.Kind == "publish" && spec.Publish != nil && spec.Publish.Upload {
		what = "publish (upload)"
	}
	members := "every member"
	if len(spec.Members) > 0 {
		members = strings.Join(spec.Members, ", ")
	}
	q := fmt.Sprintf("Run %s of %s in %s", what, members, spec.Dir)
	if l := c.Label(); l != "" {
		q += ", asked by " + l
	}
	if g := strings.TrimSpace(c.Str(goalArg)); g != "" {
		q += " (goal: " + g + ")"
	}
	return q + "?"
}

// failed turns a backend error into the call's answer: a refusal the agent
// corrects, or the failure's text flagged isError.
func failed(err error) (mcp.Result, error) {
	var inv *InvalidError
	if errors.As(err, &inv) {
		return mcp.Result{}, mcp.InvalidParams("%s", inv.Msg)
	}
	return mcp.ErrorText(withNewline(err.Error())), nil
}

// decodeJob reads a call's arguments as the job they ask for. A field in
// neither the job's set nor the tool's own is refused by name.
func decodeJob(c *mcp.Call, pinnedKind string) (JobSpec, error) {
	var unknown []string
	for k := range c.Args {
		if k == "modules" {
			return JobSpec{}, mcp.InvalidParams("unknown field modules: write members")
		}
		if _, ok := jobFields[k]; !ok && !slices.Contains(runFields, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		noun := "unknown field "
		if len(unknown) > 1 {
			noun = "unknown fields "
		}
		return JobSpec{}, mcp.InvalidParams("%s%s", noun, strings.Join(unknown, ", "))
	}
	for k, typ := range jobFields {
		v, ok := c.Args[k]
		if !ok || v == nil {
			continue
		}
		switch typ {
		case "string":
			if _, ok := v.(string); !ok {
				return JobSpec{}, mcp.InvalidParams("%s must be a string", k)
			}
		case "list":
			switch l := v.(type) {
			case string:
			case []any:
				for _, x := range l {
					if _, ok := x.(string); !ok {
						return JobSpec{}, mcp.InvalidParams("%s must be strings", k)
					}
				}
			default:
				return JobSpec{}, mcp.InvalidParams("%s must be a string array", k)
			}
		case "bool":
			if _, ok := mcp.ParseBool(v); !ok {
				return JobSpec{}, mcp.InvalidParams("%s must be true or false", k)
			}
		case "int":
			n, ok := c.Int(k)
			if !ok {
				return JobSpec{}, mcp.InvalidParams("%s must be an integer", k)
			}
			if n < 0 {
				return JobSpec{}, mcp.InvalidParams("%s must be >= 0 (0 = no deadline)", k)
			}
		}
	}
	dir, err := c.RequiredDir()
	if err != nil {
		return JobSpec{}, err
	}
	kind := pinnedKind
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(c.Str("kind")))
	}
	if kind == "" {
		kind = "test"
	}
	spec := JobSpec{Kind: kind, Dir: dir, Members: c.List("members"), Tests: c.List("tests"),
		Suites: c.List("suites"), IncludeTags: c.List("include_tags"), ExcludeTags: c.List("exclude_tags"),
		Affected: c.Flag("affected"), SkipTests: c.Flag("skip_tests"), Check: c.Flag("check"), Session: c.Label(), Goal: c.Str(goalArg),
		Env: c.Env()}
	if n, ok := c.Int("deadline_s"); ok {
		spec.DeadlineMs = n * 1000
		if n == 0 {
			spec.DeadlineMs = -1
		}
	}
	return spec, nil
}

// running is a job that has not finished; the second line collects its
// verdict.
func running(kind string, jid int64) string {
	return fmt.Sprintf("RUNNING %s jid=%d\n%s", kind, jid, continuation(jid))
}

// timeout is a wait that ended before the job did; same continuation.
func timeout(kind string, jid int64) string {
	return fmt.Sprintf("TIMEOUT %s jid=%d\n%s", kind, jid, continuation(jid))
}

func continuation(jid int64) string { return fmt.Sprintf("build(jid=%d)\n", jid) }

// timeoutS is how long one call parks before it answers TIMEOUT.
func (s *Set) timeoutS(c *mcp.Call) int { return c.Count("timeout_s", clientWaitS(c), 1, maxWaitS) }

// clientWaitS is how long one call may stay outstanding before the client's
// own tool-call timeout would cancel it.
func clientWaitS(c *mcp.Call) int {
	if slices.Contains(shortClients, c.ClientName()) {
		return shortClientWaitS
	}
	return defaultWaitS
}

// await parks on job until it settles or the call's wait runs out, sending
// progress meanwhile, and answers the verdict or the TIMEOUT continuation. A
// notifications/cancelled naming the call cancels the job, and the call
// still answers with the job's verdict.
func (s *Set) await(ctx context.Context, c *mcp.Call, jid int64, kind string) string {
	if kind == "" {
		kind = "build"
		if p, ok := s.b.Jobs.Progress(jid); ok && p.Kind != "" {
			kind = p.Kind
		}
	}
	c.OnCancel(func() { _, _ = s.b.Jobs.Cancel(context.Background(), jid) })
	wctx, cancel := context.WithTimeout(ctx, time.Duration(s.timeoutS(c))*s.timing.Second)
	defer cancel()
	settled := make(chan error, 1)
	go func() { settled <- s.b.Jobs.Wait(wctx, jid) }()
	prog := &jobProgress{c: c, jobs: s.b.Jobs, jid: jid, t: s.timing}
	tick := time.NewTicker(s.timing.Tick)
	defer tick.Stop()
	for {
		select {
		case err := <-settled:
			switch {
			case errors.Is(err, ErrUnknownJob):
				return fmt.Sprintf("FAIL %s jid=%d\nno run record\n", kind, jid)
			case err != nil:
				return timeout(kind, jid)
			}
			return s.verdict(ctx, jid, kind, prog.totalHeld)
		case now := <-tick.C:
			prog.tick(now)
		}
	}
}

// verdict is a settled job's agent report. The record may lag the job by a
// moment: poll for it briefly.
func (s *Set) verdict(ctx context.Context, jid int64, kind string, heldMs int64) string {
	deadline := time.Now().Add(s.timing.JournalSettle)
	noRecord := fmt.Sprintf("FAIL %s jid=%d\nno run record\n", kind, jid)
	if s.b.Journal == nil {
		return noRecord
	}
	for {
		run, ok, err := s.b.Journal.FindJob(ctx, jid)
		if err == nil && ok {
			text, err := s.b.Journal.Verdict(ctx, run)
			if err != nil || strings.TrimSpace(text) == "" {
				return noRecord
			}
			text = withNewline(text)
			if heldMs >= 1000 {
				text += fmt.Sprintf("on hold for memory %ds in all\n", heldMs/1000)
			}
			return text
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return noRecord
		}
		time.Sleep(s.timing.Tick)
	}
}

// earlier is build(id=<id>): a finished build's verdict; latest is the
// newest. An id that is a live job's jid waits on it (an agent handed
// TIMEOUT … jid=N often asks for id=N).
func (s *Set) earlier(ctx context.Context, c *mcp.Call, id string) (mcp.Result, error) {
	if s.b.Journal == nil {
		return mcp.ErrorText(unavailable("the journal") + "\n"), nil
	}
	if strings.EqualFold(id, "last") {
		id = IDLatest
	}
	run, ok, err := s.b.Journal.Find(ctx, c.Dir(), strings.ToLower(id))
	if err != nil {
		return failed(err)
	}
	if !ok {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			if _, live := s.b.Jobs.Progress(n); live {
				return mcp.Text(s.await(ctx, c, n, "")), nil
			}
		}
		return mcp.ErrorText("no matching build\n"), nil
	}
	text, err := s.b.Journal.Verdict(ctx, run)
	if err != nil {
		return failed(err)
	}
	return mcp.Text(withNewline(text)), nil
}

// jobProgress is a parked call's notifications/progress: the job's running
// step and percent when they change (at most once per ChangeGap), at least
// every Heartbeat while it runs, and its hold for memory. The first note goes
// out ChangeGap into the wait, so a quick call answers plain JSON.
type jobProgress struct {
	c         *mcp.Call
	jobs      Jobs
	jid       int64
	t         Timing
	first     time.Time
	looked    time.Time
	sentAt    time.Time
	last      string
	held      bool
	totalHeld int64
}

// waiting is the words a hold starts with, on every surface.
const waiting = "JumpKick is waiting for system memory to become available…"

func (p *jobProgress) tick(now time.Time) {
	if p.first.IsZero() {
		p.first = now
	}
	snap, live := p.jobs.Progress(p.jid)
	if live {
		p.totalHeld = max(p.totalHeld, snap.TotalHeldMs)
	}
	if !p.c.CanStream() || p.c.Token == nil {
		return
	}
	if live && snap.Held != p.held {
		p.held = snap.Held
		if snap.Held {
			msg := waiting
			if snap.NeedBytes > 0 {
				msg += fmt.Sprintf(" (need %s, free %s)", formatBytes(snap.NeedBytes), formatBytes(snap.FreeBytes))
			}
			p.send(now, math.NaN(), msg)
		} else {
			p.send(now, math.NaN(), fmt.Sprintf("Resumed: the build was on hold %ds for memory", snap.TotalHeldMs/1000))
		}
		return
	}
	if p.held {
		if now.Sub(p.sentAt) >= p.t.HeldEvery {
			p.send(now, math.NaN(), fmt.Sprintf("On hold %ds waiting for system memory", snap.HeldMs/1000))
		}
		return
	}
	if now.Sub(p.first) < p.t.ChangeGap || now.Sub(p.looked) < p.t.ChangeGap || !live {
		return
	}
	p.looked = now
	msg := progressMessage(snap)
	if msg != p.last || now.Sub(p.sentAt) >= p.t.Heartbeat {
		p.send(now, snap.Percent, msg)
	}
}

func (p *jobProgress) send(now time.Time, percent float64, msg string) {
	p.sentAt, p.last = now, msg
	p.c.Progress(percent, msg)
}

// progressMessage is the running step with the job's percent when known:
// "api: compile · 45%".
func progressMessage(p JobProgress) string {
	what := p.Step
	if what == "" {
		what = p.Kind
	}
	if what == "" {
		what = "running"
	}
	if math.IsNaN(p.Percent) {
		return what
	}
	return fmt.Sprintf("%s · %d%%", what, int(math.Round(p.Percent)))
}

func formatBytes(n int64) string {
	const gib, mib = 1 << 30, 1 << 20
	if n >= gib {
		return strconv.FormatFloat(float64(n)/gib, 'f', 1, 64) + " GiB"
	}
	return strconv.FormatInt(n/mib, 10) + " MiB"
}

// --- cancel, status ---

func (s *Set) cancelTool() mcp.Tool {
	spec := mcp.Spec{Name: "cancel", Description: "Cancel an in-flight job by jid, or every live job for a dir. Grace then force workers.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("jid", mcp.Integer("Job id from build")),
			mcp.P("dir", mcp.String("Cancel every live job for this checkout")),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Jobs == nil {
			return mcp.ErrorText(unavailable("cancel") + "\n"), nil
		}
		if jid, ok := c.Int("jid"); ok {
			done, err := s.b.Jobs.Cancel(ctx, jid)
			if err != nil {
				return failed(err)
			}
			if done {
				return mcp.Text(fmt.Sprintf("cancelled %d\n", jid)), nil
			}
			return mcp.ErrorText(fmt.Sprintf("jid %d not cancelled: unknown or already finished jid\n", jid)), nil
		}
		dir := strings.TrimSpace(c.Str("dir"))
		if dir == "" {
			return mcp.Result{}, mcp.InvalidParams("cancel requires arguments.jid (or dir)")
		}
		if abs, err := c.ResolveDir(dir); err == nil {
			dir = abs
		}
		n, err := s.b.Jobs.CancelDir(ctx, dir)
		if err != nil {
			return failed(err)
		}
		summary := "no running jobs for dir"
		if n > 0 {
			summary = fmt.Sprintf("cancelled %d job(s)", n)
		}
		return mcp.Structured(mcp.Envelope("cancel", mcp.Obj("dir", dir, "cancelled", n), false, nil, ""), summary), nil
	}}
}

func (s *Set) statusTool() mcp.Tool {
	spec := mcp.Spec{Name: "status", ReadOnly: true, Description: "Daemon vitals (pid, version, memory, active jobs, MCP connections).",
		Input: mcp.ObjectOf(nil)}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		st := s.statusPayload(ctx, c)
		return mcp.Structured(mcp.Object(st), fmt.Sprintf("daemon %v pid %v", st.get("version"), st.get("pid"))), nil
	}}
}

func (s *Set) statusPayload(ctx context.Context, c *mcp.Call) statusEnvelope {
	fields := mcp.Object{}
	if s.b.Daemon != nil {
		v, err := s.b.Daemon.Vitals(ctx)
		if err != nil {
			fields = fields.With("error", err.Error())
		}
		for _, k := range sortedKeys(v) {
			fields = fields.With(k, v[k])
		}
	}
	if d := c.BoundDir(); d != "" {
		fields = fields.With("boundDir", d)
	}
	var jobs []JobRow
	if s.b.Jobs != nil {
		jobs = s.b.Jobs.Live()
	}
	if jobs == nil {
		jobs = []JobRow{}
	}
	fields = fields.With("jobs", jobs)
	counts := c.SessionCounts()
	fields = fields.With("mcpMaxSessions", counts.Max).With("mcpLoadedConnections", counts.Loaded).
		With("mcpActiveConnections", counts.Active)
	return statusEnvelope(mcp.Envelope("status", fields, false, nil, ""))
}

type statusEnvelope mcp.Object

func (e statusEnvelope) get(k string) any {
	v, _ := mcp.Object(e).Get(k)
	if v == nil {
		return ""
	}
	return v
}

// MarshalJSON writes the envelope.
func (e statusEnvelope) MarshalJSON() ([]byte, error) { return mcp.Object(e).MarshalJSON() }

// --- run ---

// logPath is the run tool's log argument read from dir; "" stays "".
func logPath(dir, log string) string {
	if strings.TrimSpace(log) == "" {
		return ""
	}
	return joinPath(dir, strings.TrimSpace(log))
}

const runDescription = "Run the app: action=start builds, starts and waits for its port (READY, or FAIL with why); action=logs tails its stdout, stderr and log=<path> or [run] log (request=<text>|/regex/ keeps one request's lines); action=stop."

func (s *Set) runTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("action", mcp.OneOf("start", "logs", "stop")),
		mcp.P("dir", mcp.String(boundRoot)),
		mcp.P("port", mcp.Integer("start: port to wait for (default: [dev] ready, else the one the app logs)")),
		mcp.P("args", mcp.Strings("start: program arguments")),
		mcp.P("request", mcp.String("logs: only lines with this text, or matching /regex/")),
		mcp.P("lines", mcp.Integer("logs: at most this many (default 60, max 400)")),
		mcp.P("log", mcp.String("logs: a file the app writes, tailed after stdout and stderr")),
	}
	allowed := []string{"action", "dir", "port", "args", "timeout_s", "request", "lines", "log", goalArg}
	spec := mcp.Spec{Name: "run", Description: runDescription, Input: mcp.ObjectOf(props, "action"), Paths: []string{"log"}}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if c.Has("kind") {
			return mcp.Result{}, mcp.InvalidParams("run starts the app; builds and tests are build(kind=…)")
		}
		if unknown := c.Unknown(allowed...); len(unknown) > 0 {
			return mcp.Result{}, mcp.InvalidParams("run does not take %s", strings.Join(unknown, ", "))
		}
		action := c.Action("")
		switch action {
		case "start", "logs", "stop":
		case "":
			return mcp.Result{}, mcp.InvalidParams("run needs action: start, logs or stop")
		default:
			return mcp.Result{}, mcp.InvalidParams("action is start, logs or stop")
		}
		if s.b.Apps == nil {
			return mcp.ErrorText(unavailable("run") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		port, _ := c.Int("port")
		text, isErr, err := s.b.Apps.Run(ctx, AppRequest{Action: action, Dir: dir, Port: int(port), Args: c.List("args"),
			Request: c.Str("request"), Lines: c.Count("lines", 60, 1, 400), Log: logPath(dir, c.Str("log")),
			TimeoutS: c.Count("timeout_s", 0, 0, maxWaitS), Session: c.Label()})
		if err != nil {
			return failed(err)
		}
		return mcp.Result{Text: withNewline(text), IsError: isErr}, nil
	}}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
