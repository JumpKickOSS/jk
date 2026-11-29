package pipeline

import (
	"runtime"
	"sort"
	"strings"
)

// jobEnv is the environment a job's processes run in and its env inputs are keyed on: the one the
// submitting client sent with job/submit (the CLI sends its whole environment), or, for a submit
// that carries none (MCP, HTTP, a detached submit), jkd's minimal environment (Config.Env). The
// key and the process always read the same values: what the client does not send is unset.
type jobEnv struct {
	vars   map[string]string
	fold   bool              // names match case-insensitively (Windows)
	folded map[string]string // upper-cased name -> name, when fold
}

func newJobEnv(vars map[string]string, fallback []string) *jobEnv {
	e := &jobEnv{vars: vars, fold: runtime.GOOS == "windows"}
	if e.vars == nil {
		e.vars = map[string]string{}
		for _, kv := range fallback {
			if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
				e.vars[k] = v
			}
		}
	}
	if e.fold {
		e.folded = make(map[string]string, len(e.vars))
		for k := range e.vars {
			e.folded[strings.ToUpper(k)] = k
		}
	}
	return e
}

// lookup is os.LookupEnv over the job's environment.
func (e *jobEnv) lookup(name string) (string, bool) {
	if v, ok := e.vars[name]; ok {
		return v, true
	}
	if e.fold {
		if k, ok := e.folded[strings.ToUpper(name)]; ok {
			return e.vars[k], true
		}
	}
	return "", false
}

// environ is the environment as "NAME=value" lines, sorted.
func (e *jobEnv) environ() []string {
	out := make([]string, 0, len(e.vars))
	for k, v := range e.vars {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}
