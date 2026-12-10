package devloop

import (
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/workspace"
)

// The [dev] table of a jk.toml (a core lane: language-neutral, read by jk dev alone and never part
// of an action key). Its shape is the Java-only jk's:
//
//	[dev]
//	ready = "http://localhost:8080/health"   # or ready-pattern = "Started \\w+ in"
//	ready-timeout = "90s"
//
//	[dev.sidecars]
//	db  = { command = "docker compose up db", ready-pattern = "ready to accept", run-before = true }
//	web = { command = ["npm", "run", "dev"], cwd = "../web", ready = "http://localhost:5173", front-door = true }

// DefaultReadyTimeout is a probe's timeout when the manifest names none.
const DefaultReadyTimeout = 60 * time.Second

// NoProbeAlive is how long a sidecar with no probe must stay up to count as ready.
const NoProbeAlive = time.Second

// Probe says when a process is ready: an HTTP URL that answers 2xx/3xx, a pattern over its output,
// or (neither) staying alive.
type Probe struct {
	URL     string
	Pattern *regexp.Regexp
	Timeout time.Duration
}

// Declared reports whether the manifest wrote a probe.
func (p Probe) Declared() bool { return p.URL != "" || p.Pattern != nil }

func (p Probe) String() string {
	switch {
	case p.URL != "":
		return p.URL
	case p.Pattern != nil:
		return "/" + p.Pattern.String() + "/"
	}
	return "alive"
}

// Restart is what happens when a sidecar exits on its own.
type Restart string

// Restart policies.
const (
	RestartNever  Restart = "never"
	RestartOnExit Restart = "on-exit"
)

// Sidecar is one [dev.sidecars] entry.
type Sidecar struct {
	Name    string
	Argv    []string
	Dir     string            // absolute
	Env     map[string]string // laid over the inherited environment
	DotEnv  []string          // the .env files beneath the shell, lowest first
	Probe   Probe
	Front   bool // front-door
	Before  bool // run-before
	Restart Restart
}

// Spec is what one session reads from the manifests: the sidecars in start order and the
// application's own probe.
type Spec struct {
	Sidecars []Sidecar
	App      Probe
}

var (
	devKeys     = []string{"ready", "ready-pattern", "ready-timeout", "sidecars"}
	sidecarKeys = []string{"command", "cwd", "env", "ready", "ready-pattern", "ready-timeout", "front-door", "run-before", "restart"}
	sidecarName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`) })
)

// Parse reads one manifest's [dev] table (t.Value) into its sidecars (cwd resolved against dir,
// the manifest's directory) and its application probe. Every key it does not support is refused
// by name.
func Parse(t workspace.Table, dir string) (Spec, error) {
	var s Spec
	dev, ok := t.Value.(map[string]any)
	if !ok {
		return s, perr(t, "", "[dev] must be a table: [dev.sidecars] web = { command = \"…\" }")
	}
	for _, k := range slices.Sorted(maps.Keys(dev)) {
		if !slices.Contains(devKeys, k) {
			return s, perr(t, k, "[dev] unknown key `%s`; jk dev reads %s", k, strings.Join(devKeys, ", "))
		}
	}
	app, err := probe(t, "", "[dev]", dev)
	if err != nil {
		return s, err
	}
	s.App = app
	raw, ok := dev["sidecars"]
	if !ok {
		return s, nil
	}
	cars, ok := raw.(map[string]any)
	if !ok {
		return s, perr(t, "sidecars", "[dev] sidecars must be a table: [dev.sidecars] web = { command = \"…\" }")
	}
	for _, name := range orderedKeys(t, "sidecars", cars) {
		where := "[dev.sidecars." + name + "]"
		rel := "sidecars." + name
		v, ok := cars[name].(map[string]any)
		if !ok {
			return s, perr(t, rel, "%s must be a table: %s = { command = \"…\" }", where, name)
		}
		if !sidecarName().MatchString(name) {
			return s, perr(t, rel, "%s: a sidecar's name is letters, digits, '.', '_' and '-'", where)
		}
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if !slices.Contains(sidecarKeys, k) {
				return s, perr(t, rel+"."+k, "%s unknown key `%s`; a sidecar has %s", where, k, strings.Join(sidecarKeys, ", "))
			}
		}
		sc := Sidecar{Name: name, Dir: dir, Restart: RestartNever}
		switch c := v["command"].(type) {
		case nil:
			return s, perr(t, rel, "%s needs a command", where)
		case string:
			argv, err := SplitCommand(c)
			if err != nil {
				return s, perr(t, rel+".command", "%s command: %v", where, err)
			}
			sc.Argv = argv
		case []any:
			for i, a := range c {
				str, ok := a.(string)
				if !ok {
					return s, perr(t, fmt.Sprintf("%s.command[%d]", rel, i), "%s command: every argument is a string", where)
				}
				sc.Argv = append(sc.Argv, str)
			}
		default:
			return s, perr(t, rel+".command", "%s command is a string or an array of strings", where)
		}
		if len(sc.Argv) == 0 || sc.Argv[0] == "" {
			return s, perr(t, rel+".command", "%s command is empty", where)
		}
		if c, ok := v["cwd"]; ok {
			str, ok := c.(string)
			if !ok {
				return s, perr(t, rel+".cwd", "%s cwd is a string", where)
			}
			if filepath.IsAbs(str) {
				sc.Dir = filepath.Clean(str)
			} else {
				sc.Dir = filepath.Join(dir, filepath.FromSlash(str))
			}
		}
		if e, ok := v["env"]; ok {
			m, ok := e.(map[string]any)
			if !ok {
				return s, perr(t, rel+".env", "%s env is a table of strings", where)
			}
			sc.Env = map[string]string{}
			for k, x := range m {
				str, ok := x.(string)
				if !ok {
					return s, perr(t, rel+".env."+k, "%s env %s is a string", where, k)
				}
				sc.Env[k] = str
			}
		}
		if sc.Probe, err = probe(t, rel, where, v); err != nil {
			return s, err
		}
		for key, dst := range map[string]*bool{"front-door": &sc.Front, "run-before": &sc.Before} {
			if x, ok := v[key]; ok {
				b, ok := x.(bool)
				if !ok {
					return s, perr(t, rel+"."+key, "%s %s is true or false", where, key)
				}
				*dst = b
			}
		}
		if sc.Front && sc.Probe.URL == "" {
			return s, perr(t, rel+".front-door", "%s front-door needs a ready URL: it is the address jk dev prints", where)
		}
		if r, ok := v["restart"]; ok {
			str, _ := r.(string)
			switch Restart(str) {
			case RestartNever, RestartOnExit:
				sc.Restart = Restart(str)
			default:
				return s, perr(t, rel+".restart", "%s restart is \"never\" or \"on-exit\"", where)
			}
		}
		s.Sidecars = append(s.Sidecars, sc)
	}
	return s, nil
}

// probe reads ready, ready-pattern and ready-timeout from v (the table at rel).
func probe(t workspace.Table, rel, where string, v map[string]any) (Probe, error) {
	p := Probe{Timeout: DefaultReadyTimeout}
	at := func(k string) string {
		if rel == "" {
			return k
		}
		return rel + "." + k
	}
	_, hasURL := v["ready"]
	_, hasPat := v["ready-pattern"]
	if hasURL && hasPat {
		return p, perr(t, at("ready-pattern"), "%s has both ready and ready-pattern; a probe is one or the other", where)
	}
	if x, ok := v["ready"]; ok {
		str, _ := x.(string)
		u, err := url.Parse(str)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return p, perr(t, at("ready"), "%s ready is an http(s) URL, not %q", where, str)
		}
		p.URL = str
	}
	if x, ok := v["ready-pattern"]; ok {
		str, _ := x.(string)
		re, err := regexp.Compile(str)
		if err != nil || str == "" {
			return p, perr(t, at("ready-pattern"), "%s ready-pattern is a regular expression: %v", where, err)
		}
		p.Pattern = re
	}
	if x, ok := v["ready-timeout"]; ok {
		if rel == "" && !p.Declared() {
			return p, perr(t, at("ready-timeout"), "[dev] ready-timeout needs ready or ready-pattern")
		}
		d, err := duration(x)
		if err != nil {
			return p, perr(t, at("ready-timeout"), "%s ready-timeout: %v", where, err)
		}
		p.Timeout = d
	}
	return p, nil
}

// duration reads "60s", "2m", "500ms", "1h", or a bare number of seconds.
func duration(x any) (time.Duration, error) {
	var d time.Duration
	switch v := x.(type) {
	case int64:
		d = time.Duration(v) * time.Second
	case float64:
		d = time.Duration(v * float64(time.Second))
	case string:
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			d = time.Duration(n * float64(time.Second))
		} else if d, err = time.ParseDuration(v); err != nil {
			return 0, fmt.Errorf("%q is not a duration (\"60s\", \"2m\", \"500ms\", or seconds)", v)
		}
	default:
		return 0, fmt.Errorf("a duration is a string (\"60s\") or a number of seconds")
	}
	if d <= 0 {
		return 0, fmt.Errorf("a timeout is longer than zero")
	}
	return d, nil
}

// orderedKeys are the keys of the table at rel in the order the file writes them (by position),
// for a stable start order.
func orderedKeys(t workspace.Table, rel string, m map[string]any) []string {
	keys := slices.Sorted(maps.Keys(m))
	slices.SortStableFunc(keys, func(a, b string) int {
		pa, pb := t.At(rel+"."+a), t.At(rel+"."+b)
		if pa.Line != pb.Line {
			return pa.Line - pb.Line
		}
		return pa.Col - pb.Col
	})
	return keys
}

func perr(t workspace.Table, rel, format string, a ...any) error {
	return &workspace.Error{Pos: t.At(rel), Msg: fmt.Sprintf(format, a...)}
}

// Merge lays over's sidecars on base's: a name both declare is over's (the member's over the
// root's), in base's place; the application probe is over's when it declares one.
func Merge(base, over Spec) Spec {
	out := Spec{App: base.App, Sidecars: slices.Clone(base.Sidecars)}
	if over.App.Declared() {
		out.App = over.App
	}
	for _, sc := range over.Sidecars {
		if i := slices.IndexFunc(out.Sidecars, func(b Sidecar) bool { return b.Name == sc.Name }); i >= 0 {
			out.Sidecars[i] = sc
		} else {
			out.Sidecars = append(out.Sidecars, sc)
		}
	}
	return out
}

// SplitCommand splits a command string as a shell would split words, and nothing more: whitespace
// separates, single and double quotes group, and a backslash is literal unless it sits right before
// a quote, a space or another backslash (so C:\tools\node.exe splits as written). Nothing is
// expanded and no shell runs.
func SplitCommand(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	have := false
	var quote rune
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\'' || rs[i+1] == ' ' || rs[i+1] == '\t' || rs[i+1] == '\\') && quote != '\'':
			cur.WriteRune(rs[i+1])
			have = true
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteRune(c)
			}
		case c == '"' || c == '\'':
			quote = c
			have = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if have {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteRune(c)
			have = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unclosed %c quote", quote)
	}
	if have {
		out = append(out, cur.String())
	}
	return out, nil
}
