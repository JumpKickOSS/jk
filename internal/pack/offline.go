package pack

import (
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/protocol"
)

// offlineCalls is what one connection to a host or worker has in flight that asked for no
// network, so jkd's fetch/get and fetch/put refuse what such a request sends instead of reaching
// a registry: requests by the token (a host request's) or execution id (a worker's) they carry,
// and a count of offline calls that carry none, during which a fetch that names no request is
// refused as well (it may be theirs).
type offlineCalls struct {
	tokens    sync.Map // token or exec id -> struct{}
	untokened atomic.Int64
	jobs      sync.Map // token -> callJob, for the login a request of the call needs (creds/lookup)
}

// callJob is what the job a call serves says of a login: its environment (nil: none known) and
// the root of its workspace.
type callJob struct {
	env  map[string]string
	root string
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
