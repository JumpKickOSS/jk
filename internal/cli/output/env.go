package output

import (
	"os"
	"strings"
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

// IsCI is the one answer to "am I on CI": CI read as a boolean, off when absent or unrecognised.
func IsCI(env Env) bool {
	v, _ := env.boolean("CI")
	return v
}

// ForcedNonInteractive reports whether no live region may draw anywhere: a truthy CI, a non-blank
// JK_NONINTERACTIVE, or TERM=dumb.
func ForcedNonInteractive(env Env) bool {
	return IsCI(env) || env.nonBlank("JK_NONINTERACTIVE") || env.get("TERM") == "dumb"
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
