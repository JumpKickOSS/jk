package output

import (
	"os"
	"strings"

	"jumpkick.build/jk/internal/ci"
)

// Env looks up an environment variable, as os.LookupEnv does.
type Env func(key string) (string, bool)

// OSEnv is the process environment.
func OSEnv() Env { return os.LookupEnv }

// MapEnv is an environment of exactly m.
func MapEnv(m map[string]string) Env {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func (e Env) get(key string) string {
	if e == nil {
		return ""
	}
	v, _ := e(key)
	return v
}

// parseBool reads a boolean as jk reads every boolean: true/false, yes/no, on/off, 1/0.
func parseBool(raw string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

func (e Env) boolean(key string) (value, ok bool) { return parseBool(e.get(key)) }

func (e Env) nonBlank(key string) bool { return strings.TrimSpace(e.get(key)) != "" }

// onCI reports whether env declares a CI (ci.Declared: the CI variable itself). What a person
// sees is never changed by a CI's own variable alone, which a developer may export for another
// tool (JENKINS_URL for the Jenkins CLI).
func onCI(env Env) bool { return ci.Declared(env.get) }

// ForcedNonInteractive reports whether no live region may draw anywhere: a declared CI
// (ci.Declared), a non-blank JK_NONINTERACTIVE, or TERM=dumb.
func ForcedNonInteractive(env Env) bool {
	return onCI(env) || env.nonBlank("JK_NONINTERACTIVE") || env.get("TERM") == "dumb"
}

// MachineRequested reports whether -O (flag, else JK_OUTPUT) asks for JSON lines: "jsonl", any
// case. There is no one-document "json" format; the args layer refuses -O json with a hint.
func MachineRequested(flag string, env Env) bool {
	v := flag
	if strings.TrimSpace(v) == "" {
		v = env.get("JK_OUTPUT")
	}
	v = strings.TrimSpace(v)
	return strings.EqualFold(v, "jsonl")
}
