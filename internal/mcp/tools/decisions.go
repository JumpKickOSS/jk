package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/mcp"
)

// DecisionState is where a decision stands.
type DecisionState string

// Decision states.
const (
	DecisionOpen     DecisionState = "open"
	DecisionAccepted DecisionState = "accepted"
	DecisionDeclined DecisionState = "declined"
	DecisionExpired  DecisionState = "expired"
)

// Decision is one question a destructive call put to the person behind the
// agent.
type Decision struct {
	ID         string
	Kind       string // the operation: toolchain-uninstall, …
	Question   string
	Detail     []string
	Yes        string // what accepting does
	State      DecisionState
	AnsweredBy string // host-form, host-url, dashboard, cli …
	Session    string
	Project    string
	Deadline   time.Time
	spent      bool
	tool       string
	args       map[string]any
	settled    chan struct{}
}

// DecisionOptions configure a [DecisionQueue].
type DecisionOptions struct {
	// TTL is how long a decision stays open (default 1h).
	TTL time.Duration
	// Link is the dashboard URL that answers a decision, or "" for none; with
	// one, a host that declared URL elicitation is sent there.
	Link func(id string) string
	// Command is the CLI line that answers it (default "jk decide <id>").
	Command func(id string) string
	// Now is the clock.
	Now func() time.Time
}

// DecisionQueue holds the decisions waiting for a person. Any surface may
// settle one ([DecisionQueue.Answer]): the host's form, a dashboard link, the
// CLI. A call continues an open one with build(decision=<id>).
type DecisionQueue struct {
	opt DecisionOptions
	mu  sync.Mutex
	all map[string]*Decision
}

// NewDecisionQueue is an empty queue.
func NewDecisionQueue(opt DecisionOptions) *DecisionQueue {
	if opt.TTL <= 0 {
		opt.TTL = time.Hour
	}
	if opt.Link == nil {
		opt.Link = func(string) string { return "" }
	}
	if opt.Command == nil {
		opt.Command = func(id string) string { return "jk decide " + id }
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	return &DecisionQueue{opt: opt, all: map[string]*Decision{}}
}

// Get is a snapshot of decision id; false when there is none.
func (q *DecisionQueue) Get(id string) (Decision, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := q.find(id)
	if d == nil {
		return Decision{}, false
	}
	return *d, true
}

// Open is every open decision.
func (q *DecisionQueue) Open() []Decision {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []Decision
	for id := range q.all {
		if d := q.find(id); d != nil && d.State == DecisionOpen {
			out = append(out, *d)
		}
	}
	return out
}

// Answer settles an open decision from any surface. False when it is not
// open (gone, expired, or settled already).
func (q *DecisionQueue) Answer(id string, accept bool, by string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := q.find(id)
	if d == nil || d.State != DecisionOpen {
		return false
	}
	d.State, d.AnsweredBy = DecisionDeclined, by
	if accept {
		d.State = DecisionAccepted
	}
	close(d.settled)
	return true
}

// find is decision id, expired when its deadline passed; caller holds mu.
func (q *DecisionQueue) find(id string) *Decision {
	d := q.all[strings.TrimSpace(id)]
	if d != nil && d.State == DecisionOpen && q.opt.Now().After(d.Deadline) {
		d.State = DecisionExpired
		close(d.settled)
	}
	return d
}

func (q *DecisionQueue) open(kind, question, yes, session, project, tool string, args map[string]any) *Decision {
	q.mu.Lock()
	defer q.mu.Unlock()
	for id, d := range q.all {
		if d = q.find(id); d != nil && d.State == DecisionOpen && d.Kind == kind && d.Session == session &&
			d.tool == tool && reflect.DeepEqual(d.args, args) {
			return d
		}
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	d := &Decision{ID: "d" + hex.EncodeToString(b), Kind: kind, Question: question, Yes: yes, State: DecisionOpen,
		Session: session, Project: project, Deadline: q.opt.Now().Add(q.opt.TTL), tool: tool, args: args,
		settled: make(chan struct{})}
	q.all[d.ID] = d
	return d
}

// Hold opens a decision for an operation no tool call continues (an outward job from the HTTP
// API): a person settles it on any surface, and [DecisionQueue.Await] tells the caller.
func (q *DecisionQueue) Hold(kind, question, yes, session, project string, detail []string) Decision {
	d := q.open(kind, question, yes, session, project, "", nil)
	q.mu.Lock()
	d.Detail = detail
	snap := *d
	q.mu.Unlock()
	return snap
}

// Await is decision id once it is settled or ctx ends, as it then stands.
func (q *DecisionQueue) Await(ctx context.Context, id string) Decision { return q.await(ctx, id) }

func (q *DecisionQueue) await(ctx context.Context, id string) Decision {
	q.mu.Lock()
	d := q.find(id)
	q.mu.Unlock()
	if d == nil {
		return Decision{}
	}
	select {
	case <-d.settled:
	case <-ctx.Done():
	}
	snap, _ := q.Get(id)
	return snap
}

func (q *DecisionQueue) settledChan(id string) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	if d := q.find(id); d != nil {
		return d.settled
	}
	return nil
}

// spend uses an accepted decision once.
func (q *DecisionQueue) spend(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := q.find(id)
	if d == nil || d.State != DecisionAccepted || d.spent {
		return false
	}
	d.spent = true
	return true
}

func (q *DecisionQueue) call(id string) (string, map[string]any, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := q.find(id)
	if d == nil || d.tool == "" {
		return "", nil, false
	}
	return d.tool, d.args, true
}

// callArgs is a call's arguments without decision: what a decision was asked
// about.
func callArgs(c *mcp.Call) map[string]any {
	out := map[string]any{}
	for k, v := range c.Args {
		if k != "decision" && v != nil {
			out[k] = v
		}
	}
	return out
}

// confirm asks the person behind a call whether a destructive operation the
// call confirmed may go on. nil to go on; else the tool's answer (DECLINED,
// EXPIRED, NEEDS-YOU), or the -32042 error that sends a host which can open a
// link but not hear this call's question to the dashboard. A host that cannot
// ask is taken at the call's word.
func (s *Set) confirm(ctx context.Context, c *mcp.Call, t mcp.Tool, kind, question, yes string) (*mcp.Result, error) {
	return s.decide(ctx, c, t, kind, question, yes, false)
}

// confirmOutward is confirm for an operation with effects beyond this
// machine: a host that cannot ask is not taken at its word, the decision waits
// in the queue for a person (NEEDS-YOU names the dashboard link or the CLI line).
func (s *Set) confirmOutward(ctx context.Context, c *mcp.Call, t mcp.Tool, kind, question, yes string) (*mcp.Result, error) {
	return s.decide(ctx, c, t, kind, question, yes, true)
}

// decide is confirm; strict holds a call from a host that cannot ask.
func (s *Set) decide(ctx context.Context, c *mcp.Call, t mcp.Tool, kind, question, yes string, strict bool) (*mcp.Result, error) {
	q := s.queue
	if named := strings.TrimSpace(c.Str("decision")); named != "" {
		d, ok := q.Get(named)
		if !ok {
			return askAgain(named), nil
		}
		if d.Kind != kind || !reflect.DeepEqual(d.args, callArgs(c)) {
			r := mcp.ErrorText(fmt.Sprintf("decision %s answers another call; call again without decision to ask about this one\n", d.ID))
			return &r, nil
		}
		return s.answered(ctx, c, d, false), nil
	}
	if !c.CanAsk() && !strict {
		return nil, nil
	}
	d := q.open(kind, question, yes, c.Label(), c.Dir(), t.Spec().Name, callArgs(c))
	if !c.CanAsk() {
		snap, _ := q.Get(d.ID)
		return s.needsYou(snap), nil
	}
	wait := time.Duration(clientWaitS(c)) * s.timing.Second
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	modes := c.Session().Modes()
	link := q.opt.Link(d.ID)
	if modes.Form && c.CanStream() {
		form := mcp.Elicitation{Message: d.Question, Schema: mcp.ObjectOf([]mcp.Prop{
			mcp.P("confirm", mcp.Schema{Type: "boolean", Description: yes}),
		}, "confirm")}
		res := c.Elicit(wctx, form, wait, q.settledChan(d.ID))
		switch res.Outcome {
		case mcp.ElicitAccepted:
			ok, _ := mcp.ParseBool(res.Content["confirm"])
			q.Answer(d.ID, ok, "host-form")
			snap, _ := q.Get(d.ID)
			return s.answered(ctx, c, snap, true), nil
		case mcp.ElicitDeclined, mcp.ElicitCancelled:
			q.Answer(d.ID, false, "host-form")
			snap, _ := q.Get(d.ID)
			return s.answered(ctx, c, snap, true), nil
		case mcp.ElicitClosed:
			snap, _ := q.Get(d.ID)
			return s.answered(ctx, c, snap, true), nil
		case mcp.ElicitTimedOut:
			snap, _ := q.Get(d.ID)
			return s.needsYou(snap), nil
		}
	}
	if modes.URL && link != "" {
		ask := mcp.Elicitation{Message: d.Question + ": answer it in the dashboard", URL: link, ElicitationID: d.ID}
		if !c.CanStream() {
			// The host can open a link but this call cannot carry the request:
			// the -32042 error tells it to, then call again.
			return nil, mcp.URLElicitationRequired("this call needs a decision: open the link, then call again", ask)
		}
		res := c.Elicit(wctx, ask, wait, q.settledChan(d.ID))
		switch res.Outcome {
		case mcp.ElicitAccepted, mcp.ElicitClosed:
			snap := q.await(wctx, d.ID)
			if snap.State != DecisionOpen {
				c.ElicitationComplete(d.ID)
			}
			return s.answered(ctx, c, snap, true), nil
		case mcp.ElicitDeclined, mcp.ElicitCancelled:
			q.Answer(d.ID, false, "host-url")
			snap, _ := q.Get(d.ID)
			return s.answered(ctx, c, snap, true), nil
		}
	}
	snap, _ := q.Get(d.ID)
	return s.needsYou(snap), nil
}

// answered is the tool's answer for d as it stands: go on when accepted
// (once), stop when declined or expired, and for an open one wait out the
// call's budget, then NEEDS-YOU again.
func (s *Set) answered(ctx context.Context, c *mcp.Call, d Decision, justAsked bool) *mcp.Result {
	if d.State == DecisionOpen && !justAsked {
		wctx, cancel := context.WithTimeout(ctx, time.Duration(clientWaitS(c))*s.timing.Second)
		d = s.queue.await(wctx, d.ID)
		cancel()
	}
	var r mcp.Result
	switch d.State {
	case DecisionAccepted:
		if s.queue.spend(d.ID) {
			return nil
		}
		r = mcp.ErrorText(fmt.Sprintf("decision %s was already used; call again without decision to ask anew\n", d.ID))
	case DecisionDeclined:
		by := ""
		if d.AnsweredBy != "" {
			by = "by " + d.AnsweredBy + "\n"
		}
		r = mcp.Text("DECLINED " + d.Question + "\n" + by + "nothing changed\n")
	case DecisionExpired:
		r = mcp.Text("EXPIRED " + d.Question + "\nnobody answered by the deadline; nothing changed\nrepeat the call without decision to ask anew\n")
	default:
		return s.needsYou(d)
	}
	return &r
}

// needsYou is the question, how a person answers it, and the continuation.
func (s *Set) needsYou(d Decision) *mcp.Result {
	var b strings.Builder
	b.WriteString("NEEDS-YOU " + d.Question + "\n")
	for _, l := range d.Detail {
		b.WriteString("  " + l + "\n")
	}
	how := s.queue.opt.Link(d.ID)
	if how == "" {
		how = s.queue.opt.Command(d.ID)
	}
	b.WriteString("the user answers it: " + how + "\n")
	b.WriteString("build(decision=" + d.ID + ")\n")
	r := mcp.Text(b.String())
	return &r
}

func askAgain(id string) *mcp.Result {
	r := mcp.Text("ASK-AGAIN decision " + id + " is gone: it expired or was lost, and nothing changed\nrepeat the call that asked it, without decision, to ask anew\n")
	return &r
}

// resumeDecision is build(decision=<id>): the call the decision continues,
// made again with its arguments and the decision, which answers it once the
// decision is settled.
func (s *Set) resumeDecision(ctx context.Context, c *mcp.Call, id string) (mcp.Result, error) {
	if _, ok := s.queue.Get(id); !ok {
		return *askAgain(id), nil
	}
	name, args, ok := s.queue.call(id)
	t := s.byName[name]
	if !ok || t == nil {
		return mcp.ErrorText("no call waits on decision " + id + ": the call it answers was already continued\n"), nil
	}
	again := map[string]any{}
	for k, v := range args {
		again[k] = v
	}
	again["decision"] = id
	if name == "build" {
		return s.buildJob(ctx, c.WithArgs(again))
	}
	return t.Call(ctx, c.WithArgs(again))
}

func asInvalid(err error, target **InvalidError) bool { return errors.As(err, target) }
