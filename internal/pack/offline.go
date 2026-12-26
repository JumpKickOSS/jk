package pack

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/protocol"
)

// offlineCalls is what one connection to a host or worker has in flight that asked for no
// network, so jkd's fetch/get and fetch/put refuse what such a request sends instead of reaching
// a registry: requests by the token (a host request's) or execution id (a worker's) they carry,
// and a count of offline calls that carry none, during which a fetch that names no request is
// refused as well (it may be theirs).
//
// It also holds which workspace's manager each running call and execution is for (jobs): a host or
// a warm worker serves every workspace of the daemon, so what it asks jkd for is answered by the
// workspace the asking execution runs for, never by the one that started the process.
type offlineCalls struct {
	tokens    sync.Map // token or exec id -> struct{}
	untokened atomic.Int64
	jobs      sync.Map // token or exec id -> callJob
}

// callJob is the job a call or an execution serves: its environment, for a login (nil: none known),
// and the manager of its workspace, which answers what the call asks of a registry.
type callJob struct {
	env map[string]string
	by  *Manager
}

// serving records the job a call serves under its token while it runs, and returns its end.
func (o *offlineCalls) serving(token string, job callJob) func() {
	if token == "" {
		return func() {}
	}
	o.jobs.Store(token, job)
	return func() { o.jobs.Delete(token) }
}

// jobOf is the job of the call token names, zero when none is known.
func (o *offlineCalls) jobOf(token string) callJob {
	if o == nil || token == "" {
		return callJob{}
	}
	v, _ := o.jobs.Load(token)
	j, _ := v.(callJob)
	return j
}

// answersFor is the manager a request of a worker process answers for: the one of the running
// execution it names or, when it names none, the one every running execution is for. An error when
// that leaves no single workspace: guessing would send one workspace's login or reach its
// repositories for another's build.
func (o *offlineCalls) answersFor(token string) (*Manager, error) {
	if token != "" {
		if m := o.jobOf(token).by; m != nil {
			return m, nil
		}
		return nil, fmt.Errorf("the execution %s it names is not running", token)
	}
	var one *Manager
	several := false
	o.jobs.Range(func(_, v any) bool {
		m := v.(callJob).by
		several = one != nil && one != m
		one = m
		return !several
	})
	switch {
	case several:
		return nil, errors.New("it names no execution, and the worker runs some for several workspaces")
	case one == nil:
		return nil, errors.New("it names no execution, and the worker runs none")
	}
	return one, nil
}

// begin records an offline call under token ("" for one without), and returns its end.
func (o *offlineCalls) begin(token string, offline bool) func() {
	if !offline {
		return func() {}
	}
	if token == "" {
		o.untokened.Add(1)
		return func() { o.untokened.Add(-1) }
	}
	o.tokens.Store(token, struct{}{})
	return func() { o.tokens.Delete(token) }
}

// refuses says whether a fetch naming token serves an offline request.
func (o *offlineCalls) refuses(token string) bool {
	if o == nil {
		return false
	}
	if token == "" {
		return o.untokened.Load() > 0
	}
	_, ok := o.tokens.Load(token)
	return ok
}

// offlineParams is whether a request's params ask for no network (the job's or the command's
// offline setting).
func offlineParams(params any) bool {
	switch p := params.(type) {
	case protocol.DepsParams:
		return p.Offline
	case *protocol.DepsParams:
		return p != nil && p.Offline
	case protocol.DepsEditParams:
		return p.Offline
	case *protocol.DepsEditParams:
		return p != nil && p.Offline
	case protocol.NewProjectParams:
		return p.Offline
	case *protocol.NewProjectParams:
		return p != nil && p.Offline
	case protocol.ImportParams:
		return p.Offline
	case *protocol.ImportParams:
		return p != nil && p.Offline
	case protocol.MemberReadParams:
		return p.Offline
	case *protocol.MemberReadParams:
		return p != nil && p.Offline
	case protocol.ResolveParams:
		return p.Offline
	case protocol.PlanParams:
		return p.Request != nil && p.Request.Offline
	case protocol.SelectParams:
		return p.Offline
	}
	return false
}
