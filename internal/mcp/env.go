package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The client's environment
//
// A client program may send its environment in the Jk-Env header (EnvHeader): standard base64 of
// a JSON object of names to values. `jk mcp` sends the one the agent host started it with, so the
// jobs an agent's call causes (a build, a refactoring's check build and test run, the graph's
// exact passes) run in the environment a `jk build` from the agent's shell runs in, and share its
// keys and its tools' caches. No tool argument reaches it.
//
// It belongs to the session: fixed by the request that opens it (initialize), with or without
// one, so one session's jobs never run in two environments. A later request may leave the header
// out (the session's is used) or send the same one; one that sends another is refused, since
// a client whose environment changed opens a new session. The session log keeps only a digest:
// after a restart the first request that sends the same environment gives the reloaded session its
// values back, and one that sends none is answered as an unknown session, so its client opens a
// new one and sends it again (`jk mcp` sends it on every request).
//
// The header is refused on a request that carries Origin (a browser never needs it), and bounded:
// at most maxEnvVars variables and maxEnvBytes of names and values, every name non-empty without
// '=' or NUL, every value without NUL. Its values are never written to a log, an error or the
// session log.

const (
	maxEnvVars  = 4096
	maxEnvBytes = 256 << 10
)

// errEnvLost: a reloaded session whose environment's values were not sent again.
var errEnvLost = errors.New("this session's environment was not sent again since jkd restarted")

// errEnvDiffers: a request whose environment is not its session's.
var errEnvDiffers = errors.New(EnvHeader + " differs from the environment this session was opened with: open a new session to change it")

// parseEnv is an EnvHeader value as the variables it carries, and whether one was sent (an empty
// value is none). The error never quotes a name or a value.
func parseEnv(v string) (map[string]string, bool, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, false, nil
	}
	if base64.StdEncoding.DecodedLen(len(v)) > 2*maxEnvBytes {
		return nil, true, fmt.Errorf("over %d KiB", maxEnvBytes>>10)
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, true, errors.New("not standard base64")
	}
	var env map[string]string
	if err := json.Unmarshal(raw, &env); err != nil || env == nil {
		return nil, true, errors.New("not a JSON object of strings")
	}
	if len(env) > maxEnvVars {
		return nil, true, fmt.Errorf("more than %d variables", maxEnvVars)
	}
	size := 0
	for k, val := range env {
		size += len(k) + len(val)
		switch {
		case k == "" || strings.ContainsAny(k, "=\x00"):
			return nil, true, errors.New("a name is empty or holds '=' or NUL")
		case strings.ContainsRune(val, 0):
			return nil, true, errors.New("a value holds NUL")
		}
	}
	if size > maxEnvBytes {
		return nil, true, fmt.Errorf("over %d KiB of names and values", maxEnvBytes>>10)
	}
	return env, true, nil
}

// EncodeEnv is env as an EnvHeader value.
func EncodeEnv(env map[string]string) string {
	b, _ := json.Marshal(env)
	return base64.StdEncoding.EncodeToString(b)
}

// envDigest is the identity of an environment, as the session log keeps it: "" for none.
func envDigest(env map[string]string) string {
	if env == nil {
		return ""
	}
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(env)) {
		h.Write([]byte(k + "=" + env[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// useEnv is the environment a request on s runs in, given what it sent (sent: whether it sent one).
func (s *Session) useEnv(env map[string]string, sent bool) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !sent {
		if s.envLost {
			return nil, errEnvLost
		}
		return s.env, nil
	}
	if envDigest(env) != s.envDigest {
		return nil, errEnvDiffers
	}
	if s.envLost {
		s.env, s.envLost = env, false
	}
	return s.env, nil
}

// cliCtxKey marks the context of a call whose answer is read in a shell (CallsHeader).
type cliCtxKey struct{}

func withCLICalls(ctx context.Context) context.Context {
	return context.WithValue(ctx, cliCtxKey{}, true)
}

// CLICalls reports whether the call ctx serves is read in a shell (CallsHeader: jk's own verbs
// ask the tools): the calls its answer names are then jk's command line, for a backend handed the
// context and not the call.
func CLICalls(ctx context.Context) bool {
	v, _ := ctx.Value(cliCtxKey{}).(bool)
	return v
}

// envCtxKey carries a call's environment on the context its tool runs under.
type envCtxKey struct{}

// WithEnv is ctx carrying env as its call's environment (EnvOf): what the server gives every tool
// call; nil leaves ctx as it is.
func WithEnv(ctx context.Context, env map[string]string) context.Context {
	if env == nil {
		return ctx
	}
	return context.WithValue(ctx, envCtxKey{}, env)
}

// EnvOf is the environment of the call ctx serves (Call.Env), for a backend that is handed the
// context and not the call: nil when the client sent none. Read it, never change it.
func EnvOf(ctx context.Context) map[string]string {
	env, _ := ctx.Value(envCtxKey{}).(map[string]string)
	return env
}
