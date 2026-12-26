package pack

import (
	"errors"
	"fmt"
	"net/url"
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
// It also holds which workspace's manager each running call and execution is for (owners): a host or
// a warm worker serves every workspace of the daemon, so what it asks jkd for is answered by the
// workspace the asking execution runs for, never by the one that started the process.
type offlineCalls struct {
	tokens    sync.Map // token or exec id -> struct{}
	untokened atomic.Int64
	envs      sync.Map // token -> the job's environment (map[string]string), for creds/lookup
	owners    sync.Map // token or exec id -> *Manager
}

// withEnv records the job's environment under token while the call runs, and returns its end.
func (o *offlineCalls) withEnv(token string, env map[string]string) func() {
	if token == "" || env == nil {
		return func() {}
	}
	o.envs.Store(token, env)
	return func() { o.envs.Delete(token) }
}

// envOf is the job's environment of the call token names, or nil.
func (o *offlineCalls) envOf(token string) map[string]string {
	if o == nil || token == "" {
		return nil
	}
	v, _ := o.envs.Load(token)
	e, _ := v.(map[string]string)
	return e
}

// own records that the call or execution token names runs for m, and returns its end.
func (o *offlineCalls) own(token string, m *Manager) func() {
	o.owners.Store(token, m)
	return func() { o.owners.Delete(token) }
}

// owner is the manager of the running call or execution token names, or nil.
func (o *offlineCalls) owner(token string) *Manager {
	v, _ := o.owners.Load(token)
	m, _ := v.(*Manager)
	return m
}

// answersFor is the manager a request of a worker process answers for: the one of the running
// execution it names or, when it names none, the one every running execution is for. An error when
// that leaves no single workspace: guessing would send one workspace's login or reach its
// repositories for another's build.
func (o *offlineCalls) answersFor(token string) (*Manager, error) {
	if token != "" {
		if m := o.owner(token); m != nil {
			return m, nil
		}
		return nil, fmt.Errorf("the execution %s it names is not running", token)
	}
	var one *Manager
	several := false
	o.owners.Range(func(_, v any) bool {
		m := v.(*Manager)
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

// redactURL drops a URL's user information and query (either may carry a secret).
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<unparsable URL>"
	}
	u.User = nil
	u.RawQuery = ""
	return u.String()
}
