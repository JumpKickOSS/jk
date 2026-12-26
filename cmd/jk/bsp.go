package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/bsp"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

const bspVersion = bsp.Version

func (c *client) bspCommand() *args.Command {
	return &args.Command{
		Name: "bsp", Help: "Build Server Protocol server for IDEs: serve on stdio (default), or install .bsp/jk.json",
		Params: []args.Param{{Name: "ACTION", Help: "serve (the IDE starts this) or install", Arity: args.ZeroOrOne}},
		Run:    c.cmdBsp,
	}
}

func (c *client) cmdBsp(ctx context.Context, inv *args.Invocation) int {
	action := "serve"
	if pos := inv.Positionals(); len(pos) > 0 {
		action = pos[0]
	}
	dir, err := c.jobDir(inv)
	if err != nil {
		fmt.Fprintln(c.stderr, "jk bsp:", err)
		return tui.ExitFailure
	}
	switch action {
	case "serve", "run":
	case "install":
		d := c.decide(inv, true)
		con := c.console(d)
		defer con.Close()
		conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
		if err != nil {
			return c.fail(con, "BSP", errText(err))
		}
		defer conn.Close()
		var r protocol.IdeModelResult
		if err := conn.Call(ctx, "ide/model", protocol.IdeModelParams{Dir: dir, Env: envMap(c.environ()), Bsp: true}, &r); err != nil {
			return c.fail(con, "BSP", projectError(err))
		}
		root := ideRoot(r.Models)
		if root == "" {
			root = dir
		}
		p, err := writeBspConnection(root, c.jkBinary(), ideLanguages(r.Models))
		if err != nil {
			return c.fail(con, "BSP", err.Error())
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "BSP", "Wrote "+relWithin(dir, p)))
		con.Out("Open this project in an IDE with BSP support, such as IntelliJ or Metals.")
		return tui.ExitOK
	default:
		fmt.Fprintf(c.stderr, "jk bsp: expected serve or install (got %s)\n", action)
		return tui.ExitUsage
	}
	// Serving: stdout is the IDE's, every line of ours goes to stderr.
	b := &bspBackend{c: c, dir: dir}
	defer b.close()
	s := bsp.New(b, os.Stdin, c.stdout)
	if c.boolSetting(inv, "verbose") {
		s.Log = func(m string) { fmt.Fprintln(c.stderr, "jk bsp:", m) }
	}
	return s.Serve(ctx)
}

// bspBackend is the BSP server's jkd: one connection for the session, its job events routed to
// the job that asked.
type bspBackend struct {
	c   *client
	dir string
	seq atomic.Int64

	dialing sync.Mutex // held while dialing, so requests at once dial once
	mu      sync.Mutex
	root    string // the workspace's, where a diagnostic's relative file is
	conn    Daemon
	on      map[string]*bspListener // the runs under way, by origin
}

// bspListener is one run: job is its id once jkd said it (0 before).
type bspListener struct {
	job atomic.Int64
	fn  func(protocol.DiagnosticEvent)
}

func (b *bspBackend) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		_ = b.conn.Close()
	}
}

// drop forgets conn when err says it closed (jkd stopped, restarted or crashed), so the next
// request dials again; it reports whether it did.
func (b *bspBackend) drop(conn Daemon, err error) bool {
	if !errors.Is(err, rpc.ErrClosed) {
		return false
	}
	_ = conn.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == conn {
		b.conn = nil
	}
	return true
}

// event hands a job's event to the run that asked for the job.
func (b *bspBackend) event(e protocol.JobEvent) {
	h := e.Header()
	switch v := e.(type) {
	case *protocol.JobQueued:
		b.began(v.Origin, h.Job)
	case *protocol.JobStarted:
		b.began(v.Origin, h.Job)
	case *protocol.DiagnosticEvent:
		b.mu.Lock()
		var hear []func(protocol.DiagnosticEvent)
		for _, l := range b.on {
			if l.job.Load() == h.Job {
				hear = append(hear, l.fn)
			}
		}
		b.mu.Unlock()
		for _, fn := range hear {
			fn(*v)
		}
	}
}

func (b *bspBackend) began(origin string, job int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l := b.on[origin]; l != nil {
		l.job.Store(job)
	}
}

func (b *bspBackend) connect(ctx context.Context) (Daemon, error) {
	b.dialing.Lock()
	defer b.dialing.Unlock()
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn != nil {
		return conn, nil
	}
	mux := rpc.NewMux()
	mux.Register(protocol.MethodJobEvent, rpc.Notification(func(_ context.Context, raw json.RawMessage) {
		e, err := protocol.DecodeJobEvent(raw)
		if err == nil {
			b.event(e)
		}
	}))
	mux.Register("env/ask", rpc.Typed(func(_ context.Context, p protocol.EnvAskParams) (protocol.EnvAskResult, error) {
		return tui.EnvAnswer(p, b.c.environ(), b.c.windows), nil
	}))
	conn, _, err := b.c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true, Handler: mux})
	if err != nil {
		return nil, errors.New(errText(err))
	}
	b.mu.Lock()
	b.conn = conn
	b.mu.Unlock()
	return conn, nil
}

func (b *bspBackend) Answers(ctx context.Context) (bsp.Answers, error) {
	var out bsp.Answers
	var r protocol.IdeModelResult
	for again := false; ; again = true {
		conn, err := b.connect(ctx)
		if err != nil {
			return out, err
		}
		r = protocol.IdeModelResult{}
		err = conn.Call(ctx, "ide/model", protocol.IdeModelParams{Dir: b.dir, Env: envMap(b.c.environ()), Bsp: true, Sources: true}, &r)
		if err == nil {
			break
		}
		if !b.drop(conn, err) || again || ctx.Err() != nil {
			return out, errors.New(projectError(err))
		}
	}
	for _, d := range r.Diagnostics {
		fmt.Fprintf(b.c.stderr, "jk bsp: %s: %s\n", d.Severity, d.Message)
		if d.Severity == protocol.SeverityError {
			return out, fmt.Errorf("the workspace does not resolve: %s", d.Message)
		}
	}
	for _, m := range r.Models {
		if len(m.Bsp) == 0 {
			fmt.Fprintf(b.c.stderr, "jk bsp: the %s pack gives no BSP answers; its members are not targets\n", m.Pack)
			continue
		}
		var a bsp.Answers
		if err := json.Unmarshal(m.Bsp, &a); err != nil {
			return out, fmt.Errorf("the %s pack's BSP answers: %w", m.Pack, err)
		}
		if err := out.Merge(a); err != nil {
			return out, err
		}
	}
	if len(out.Initialize) == 0 {
		return out, errors.New("no pack of this workspace gives BSP answers")
	}
	if root := ideRoot(r.Models); root != "" {
		b.mu.Lock()
		b.root = root
		b.mu.Unlock()
	}
	return out, nil
}

// Run submits the job with the members' directories relative to the client's directory. One a
// closed connection took before jkd accepted it is submitted once more, to the daemon that answers
// now; one jkd had accepted is not run twice.
func (b *bspBackend) Run(ctx context.Context, job bsp.Job, on func(protocol.DiagnosticEvent)) (int, error) {
	code, accepted, err := b.submit(ctx, job, on)
	if err != nil && !accepted && ctx.Err() == nil && errors.Is(err, rpc.ErrClosed) {
		code, _, err = b.submit(ctx, job, on)
	}
	if err != nil {
		return 0, errors.New(errText(err))
	}
	return code, nil
}

func (b *bspBackend) submit(ctx context.Context, job bsp.Job, on func(protocol.DiagnosticEvent)) (code int, accepted bool, err error) {
	conn, err := b.connect(ctx)
	if err != nil {
		return 0, false, err
	}
	b.mu.Lock()
	root := b.root
	b.mu.Unlock()
	if root == "" {
		root = b.dir
	}
	origin := "jk-bsp-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(b.seq.Add(1), 10) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	l := &bspListener{
		fn: func(ev protocol.DiagnosticEvent) {
			if loc := ev.Diagnostic.Location; loc != nil && loc.File != "" && !filepath.IsAbs(loc.File) {
				l := *loc
				l.File = filepath.Join(root, filepath.FromSlash(l.File))
				ev.Diagnostic.Location = &l
			}
			on(ev)
		}}
	b.mu.Lock()
	if b.on == nil {
		b.on = map[string]*bspListener{}
	}
	b.on[origin] = l
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.on, origin)
		b.mu.Unlock()
	}()
	req := &protocol.BuildRequest{SkipTests: job.Verb == "build"}
	for _, d := range job.Dirs {
		// jkd names d by its real path; b.dir may be spelled through a link.
		if rel, err := filepath.Rel(osfile.RealPath(b.dir), osfile.RealPath(d)); err == nil {
			req.Members = append(req.Members, filepath.ToSlash(rel))
		} else {
			req.Members = append(req.Members, d)
		}
	}
	if job.Verb == "test" {
		req.TestOnly = true
		if len(job.Suites) > 0 {
			req.Tests = &protocol.TestSelection{Suites: job.Suites}
		}
	}
	params := protocol.SubmitParams{Origin: origin, Verb: job.Verb, Dir: b.dir, Build: req, Trigger: "bsp", Env: envMap(b.c.environ())}
	var outcome protocol.JobOutcome
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-callCtx.Done()
		if ctx.Err() != nil {
			if id := l.job.Load(); id != 0 {
				cctx, cc := context.WithTimeout(context.Background(), 5*time.Second)
				defer cc()
				_ = conn.Call(cctx, "job/cancel", protocol.CancelParams{Job: id}, &protocol.CancelResult{})
			}
		}
	}()
	if err := conn.Call(callCtx, "job/submit", params, &outcome); err != nil {
		b.drop(conn, err)
		return 0, l.job.Load() != 0, err
	}
	return outcome.ExitCode, true, nil
}
