package pack

import (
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
type offlineCalls struct {
	tokens    sync.Map // token or exec id -> struct{}
	untokened atomic.Int64
	envs      sync.Map // token -> the job's environment (map[string]string), for creds/lookup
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
