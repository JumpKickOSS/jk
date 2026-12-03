package front

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Pipeline is what the backends read of the build pipeline (*pipeline.Pipeline).
type Pipeline interface {
	Root(dir string) (string, error)
	Journal() *journal.Journal
	ToolchainKinds() []string
	Toolchains(ctx context.Context, kind string, discover bool) ([]pipeline.ToolchainRow, error)
}

// httpBackends implements internal/httpapi's backends over the daemon and the pipeline.
type httpBackends struct{ f *Front }

var (
	_ httpapi.Status      = (*httpBackends)(nil)
	_ httpapi.Jobs        = (*httpBackends)(nil)
	_ httpapi.Projects    = (*httpBackends)(nil)
	_ httpapi.History     = (*httpBackends)(nil)
	_ httpapi.Config      = (*httpBackends)(nil)
	_ httpapi.Toolchains  = (*httpBackends)(nil)
	_ httpapi.Decisions   = (*httpBackends)(nil)
	_ httpapi.Snapshotter = (*httpBackends)(nil)
)

// rpcErr turns an internal/rpc error into an httpapi one, keeping its code.
func rpcErr(err error) error {
	if err == nil {
		return nil
	}
	var re *rpc.Error
	if errors.As(err, &re) {
		return &httpapi.Error{Code: int64(re.Code), Message: re.Message}
	}
	return &httpapi.Error{Code: httpapi.CodeRequestFailed, Message: err.Error()}
}

func invalid(msg string) error { return &httpapi.Error{Code: httpapi.CodeInvalidParams, Message: msg} }

func (b *httpBackends) Status(context.Context) (json.RawMessage, error) {
	return json.Marshal(b.f.cfg.Daemon.Status())
}

func (b *httpBackends) Submit(_ context.Context, params json.RawMessage) (json.RawMessage, error) {
	var p protocol.SubmitParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, invalid("job/submit params: " + err.Error())
	}
	if p.Dir == "" {
		return nil, invalid("job/submit: dir is required")
	}
	p.Detach = true
	fromHTTP(&p)
	dryRun := p.Build != nil && p.Build.Publish != nil && p.Build.Publish.DryRun
	if b.f.cfg.Settings.Agent.outward(p.Verb, dryRun) {
		return b.f.holdOutward(p)
	}
	j, err := b.f.cfg.Daemon.Submit(p)
	if err != nil {
		return nil, rpcErr(err)
	}
	return json.Marshal(protocol.JobOutcome{Job: j.ID, Status: protocol.JobDetached})
}

// fromHTTP drops what a job asked over HTTP may not choose: its environment (the daemon's minimal
// one, never the request's) and the audit's advisory source (a test hook; from a request it would
// send the lock's package list to a server the request names).
func fromHTTP(p *protocol.SubmitParams) {
	p.Env = nil
	if p.Build != nil && p.Build.Audit != nil {
		p.Build.Audit.Source = ""
	}
}

// holdOutward is POST /api/jobs for a verb with effects beyond this machine: the job waits on a
// decision a person answers (the dashboard, `jk decide`), and starts once it is accepted. The
// answer names the decision.
func (f *Front) holdOutward(p protocol.SubmitParams) (json.RawMessage, error) {
	question := fmt.Sprintf("Run %s in %s, asked through the HTTP API?", p.Verb, p.Dir)
	d := f.queue.Hold("outward-"+p.Verb, question, "Yes, run it", "http", p.Dir, nil)
	go func() {
		ctx, cancel := context.WithDeadline(context.Background(), d.Deadline.Add(time.Second))
		defer cancel()
		go func() {
			select {
			case <-f.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		if got := f.queue.Await(ctx, d.ID); got.State != tools.DecisionAccepted {
			return
		}
		if _, err := f.cfg.Daemon.Submit(p); err != nil {
			f.log.Warn("outward job after its decision", "verb", p.Verb, "dir", p.Dir, "err", err)
		}
	}()
	answer := "jk decide " + d.ID
	if f.url != "" {
		answer = f.url + "#/decisions/" + d.ID
	}
	return json.Marshal(map[string]any{"status": "needs-decision", "decision": d.ID, "question": question, "answer": answer})
}

func (b *httpBackends) Job(_ context.Context, id int64) (httpapi.JobInfo, error) {
	j := b.f.cfg.Daemon.Job(id)
	if j == nil {
		return httpapi.JobInfo{}, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: "no job " + strconv.FormatInt(id, 10)}
	}
	out, settled := j.Outcome()
	body := struct {
		protocol.JobSummary
		Outcome *protocol.JobOutcome `json:"outcome,omitempty"`
	}{JobSummary: j.Summary()}
	if settled {
		body.Outcome = &out
	}
	raw, err := json.Marshal(body)
	return httpapi.JobInfo{Summary: raw, LastSeq: j.LastSeq(), Settled: settled}, err
}

func (b *httpBackends) JobEvents(ctx context.Context, id, afterSeq int64, max int) ([]httpapi.Event, bool, error) {
	j := b.f.cfg.Daemon.Job(id)
	if j == nil {
		return nil, false, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: "no job " + strconv.FormatInt(id, 10)}
	}
	if err := j.WaitEvents(ctx, afterSeq); err != nil {
		return nil, false, err
	}
	raws, done := j.Events(afterSeq, max)
	out := make([]httpapi.Event, 0, len(raws))
	for _, raw := range raws {
		var h struct {
			Seq  int64  `json:"seq"`
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &h)
		out = append(out, httpapi.Event{Seq: h.Seq, Type: h.Type, Data: raw})
	}
	return out, done, nil
}

func (b *httpBackends) Cancel(_ context.Context, params json.RawMessage) (json.RawMessage, error) {
	var p protocol.CancelParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, invalid("job/cancel params: " + err.Error())
	}
	r, err := b.f.cfg.Daemon.Cancel(p)
	if err != nil {
		return nil, rpcErr(err)
	}
	return json.Marshal(r)
}

func (b *httpBackends) Suspend(_ context.Context, job int64) (json.RawMessage, error) {
	return json.Marshal(b.f.cfg.Daemon.Control(job, true))
}

func (b *httpBackends) Resume(_ context.Context, job int64) (json.RawMessage, error) {
	return json.Marshal(b.f.cfg.Daemon.Control(job, false))
}

func (b *httpBackends) ProjectInfo(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var p protocol.ProjectInfoParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, invalid("project/info params: " + err.Error())
	}
	info, err := b.f.cfg.Daemon.ProjectInfo(ctx, p)
	if err != nil {
		return nil, rpcErr(err)
	}
	return json.Marshal(info)
}

// ---- history ----

// A history id is "<build>@<workspace>": build numbers are per workspace.
func historyID(build int64, ws string) string { return strconv.FormatInt(build, 10) + "@" + ws }

func parseHistoryID(id string) (int64, string, error) {
	n, ws, _ := strings.Cut(id, "@")
	build, err := strconv.ParseInt(n, 10, 64)
	if err != nil || build <= 0 || ws == "" {
		return 0, "", invalid("a history id is <build>@<workspace>, not " + strconv.Quote(id))
	}
	return build, ws, nil
}

// History lists full records, newest first, each with its id.
func (b *httpBackends) History(ctx context.Context, q httpapi.HistoryQuery) (json.RawMessage, error) {
	h := b.f.cfg.Daemon.History()
	if h == nil {
		return nil, &httpapi.Error{Code: httpapi.CodeUnsupported, Message: "this jkd keeps no history"}
	}
	return listHistory(ctx, h, q)
}

// listHistory is History over a reader. Since and the before-record are filtered here, after the
// journal's page, so pages are read until limit records match or the history runs out.
func listHistory(ctx context.Context, h daemon.HistoryReader, q httpapi.HistoryQuery) (json.RawMessage, error) {
	limit := q.Limit
	p := protocol.HistoryListParams{Dir: q.Dir, Limit: limit}
	var before *protocol.RunRecord
	if q.Before != "" {
		build, ws, err := parseHistoryID(q.Before)
		if err != nil {
			return nil, err
		}
		r, err := h.HistoryGet(ctx, protocol.HistoryGetParams{Dir: ws, Build: build})
		if err != nil {
			return nil, rpcErr(err)
		}
		before = &r
		p.Until = r.BegunAt
		if p.Until > 0 {
			p.Until-- // strictly older
		}
	}
	out := []json.RawMessage{}
	for {
		list, err := h.HistoryList(ctx, p)
		if err != nil {
			return nil, rpcErr(err)
		}
		for _, s := range list.Runs {
			if limit > 0 && len(out) >= limit {
				break
			}
			if q.Since > 0 && s.State != protocol.RunRunning && s.FinishedAt < q.Since {
				continue
			}
			if before != nil && s.Workspace == before.Workspace && s.BuildNumber == before.BuildNumber {
				continue
			}
			rec, err := h.HistoryGet(ctx, protocol.HistoryGetParams{Dir: s.Workspace, Build: s.BuildNumber})
			if err != nil {
				continue // pruned between the list and the read
			}
			raw, err := withID(rec, historyID(s.BuildNumber, s.Workspace))
			if err == nil {
				out = append(out, raw)
			}
		}
		if list.Next == "" || (limit > 0 && len(out) >= limit) || ctx.Err() != nil {
			break
		}
		p.Cursor = list.Next
	}
	return json.Marshal(out)
}

// withID is the record's JSON with an "id" property first.
func withID(rec protocol.RunRecord, id string) (json.RawMessage, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	idj, _ := json.Marshal(id)
	return append(append([]byte(`{"id":`), idj...), append([]byte{','}, b[1:]...)...), nil
}

func (b *httpBackends) Record(ctx context.Context, id string) (json.RawMessage, error) {
	h := b.f.cfg.Daemon.History()
	if h == nil {
		return nil, &httpapi.Error{Code: httpapi.CodeUnsupported, Message: "this jkd keeps no history"}
	}
	build, ws, err := parseHistoryID(id)
	if err != nil {
		return nil, err
	}
	rec, err := h.HistoryGet(ctx, protocol.HistoryGetParams{Dir: ws, Build: build})
	if err != nil {
		return nil, rpcErr(err)
	}
	return withID(rec, id)
}

func (b *httpBackends) Details(ctx context.Context, id string) (string, []byte, error) {
	h := b.f.cfg.Daemon.History()
	if h == nil {
		return "", nil, &httpapi.Error{Code: httpapi.CodeUnsupported, Message: "this jkd keeps no history"}
	}
	build, ws, err := parseHistoryID(id)
	if err != nil {
		return "", nil, err
	}
	list, err := h.HistoryList(ctx, protocol.HistoryListParams{Dir: ws, Limit: 200})
	if err != nil {
		return "", nil, rpcErr(err)
	}
	for _, s := range list.Runs {
		if s.BuildNumber == build && s.DetailsPath != "" {
			body, err := os.ReadFile(s.DetailsPath)
			if err != nil {
				return "", nil, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: "the details of " + id + " are gone"}
			}
			return "application/jsonl; charset=utf-8", body, nil
		}
	}
	return "", nil, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: id + " is not in the journal"}
}

// ---- config, toolchains ----

func (b *httpBackends) Config(context.Context) (json.RawMessage, error) {
	return json.Marshal(configRows(b.f.cfg.Home))
}

// configRows is the machine configuration: the [config] keys of <home>/config.toml with their
// defaults and effective values, and the [daemon] keys this daemon read.
func configRows(home string) map[string]any {
	path := home + string(os.PathSeparator) + "config.toml"
	out := map[string]any{"path": path}
	cfg, err := workspace.LoadConfig(workspace.ConfigOptions{UserFile: path, Env: os.LookupEnv})
	rows := []map[string]any{}
	if err != nil {
		out["parseError"] = err.Error()
	} else {
		if len(cfg.Problems) > 0 {
			out["parseError"] = strings.Join(cfg.Problems, "; ")
		}
		for _, k := range workspace.CoreKeys {
			s, _ := cfg.Lookup(k.Name)
			rows = append(rows, map[string]any{"key": k.Name, "default": k.Default, "value": s.Value,
				"overridden": s.Layer != "" && s.Layer != workspace.LayerDefault})
		}
	}
	st, _ := ReadSettings(home, os.Getenv)
	rows = append(rows,
		map[string]any{"key": "daemon.http", "default": "true", "value": strconv.FormatBool(!st.Disabled), "overridden": st.Disabled},
		map[string]any{"key": "daemon.http-addr", "default": "", "value": st.Addr, "overridden": st.Addr != ""})
	out["rows"] = rows
	return out
}

func (b *httpBackends) Toolchains(ctx context.Context) (json.RawMessage, error) {
	pl := b.f.cfg.Pipeline
	if pl == nil {
		return nil, &httpapi.Error{Code: httpapi.CodeUnsupported, Message: "no toolchain store"}
	}
	rows, err := pl.Toolchains(ctx, "", false)
	if err != nil {
		return nil, &httpapi.Error{Code: httpapi.CodeRequestFailed, Message: err.Error()}
	}
	return json.Marshal(map[string]any{"kinds": pl.ToolchainKinds(), "toolchains": rows})
}

// ---- decisions ----

func decisionJSON(d decisionView) map[string]any {
	m := map[string]any{"id": d.ID, "kind": d.Kind, "question": d.Question, "state": string(d.State),
		"session": d.Session, "project": d.Project, "deadline": d.Deadline.UnixMilli()}
	if len(d.Detail) > 0 {
		m["detail"] = d.Detail
	}
	if d.Yes != "" {
		m["yes"] = d.Yes
	}
	if d.AnsweredBy != "" {
		m["answeredBy"] = d.AnsweredBy
	}
	return m
}

func (b *httpBackends) Decisions(context.Context) (json.RawMessage, error) {
	open := b.f.queue.Open()
	slices.SortFunc(open, func(a, c decisionView) int { return a.Deadline.Compare(c.Deadline) })
	rows := make([]map[string]any, 0, len(open))
	for _, d := range open {
		rows = append(rows, decisionJSON(d))
	}
	return json.Marshal(map[string]any{"decisions": rows})
}

func (b *httpBackends) Decision(_ context.Context, id string) (json.RawMessage, error) {
	d, ok := b.f.queue.Get(id)
	if !ok {
		return nil, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: "no decision " + id}
	}
	return json.Marshal(decisionJSON(d))
}

func (b *httpBackends) Answer(_ context.Context, id string, answer json.RawMessage) (json.RawMessage, error) {
	var a struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(answer, &a); err != nil || (a.Action != "accept" && a.Action != "decline") {
		return nil, invalid(`answer with {"action": "accept"} or {"action": "decline"}`)
	}
	if _, ok := b.f.queue.Get(id); !ok {
		return nil, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: "no decision " + id}
	}
	if !b.f.queue.Answer(id, a.Action == "accept", "dashboard") {
		return nil, &httpapi.Error{Code: httpapi.CodeAlreadyRunning, Message: "decision " + id + " is already settled"}
	}
	d, _ := b.f.queue.Get(id)
	raw, err := json.Marshal(decisionJSON(d))
	if err == nil && b.f.srv != nil {
		b.f.srv.Publish("decision", raw)
	}
	return raw, err
}

// ---- snapshot ----

// snapshotTypes are the events a joining dashboard needs to draw a job in flight.
var snapshotTypes = map[string]bool{
	"job-started": true, "plan": true, "member-started": true, "member-finished": true,
	"step-started": true, "step-finished": true, "diagnostic": true, "test-container": true,
	"job-suspended": true, "job-resumed": true, "hold-started": true, "hold-ended": true,
}

// Snapshot is, first, a status frame (so the vitals panels draw at once rather than waiting for
// the first tick), then for each job in flight its events compacted: the structural ones, and the
// newest progress and eta.
func (b *httpBackends) Snapshot(context.Context) ([]httpapi.Event, error) {
	var out []httpapi.Event
	if raw, err := json.Marshal(b.f.cfg.Daemon.Status()); err == nil {
		out = append(out, httpapi.Event{Type: "status", Data: raw})
	}
	for _, j := range b.f.cfg.Daemon.LiveJobs() {
		raws, _ := j.Events(0, 0)
		var last map[string]httpapi.Event = map[string]httpapi.Event{}
		for _, raw := range raws {
			var h struct {
				Seq  int64  `json:"seq"`
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &h) != nil {
				continue
			}
			e := httpapi.Event{Seq: h.Seq, Type: h.Type, Data: raw}
			switch {
			case snapshotTypes[h.Type]:
				out = append(out, e)
			case h.Type == "progress" || h.Type == "eta":
				last[h.Type] = e
			}
		}
		for _, t := range []string{"progress", "eta"} {
			if e, ok := last[t]; ok {
				out = append(out, e)
			}
		}
	}
	return out, nil
}

// decisionView is a decision as the queue reports it.
type decisionView = tools.Decision
