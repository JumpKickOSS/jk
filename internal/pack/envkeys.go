package pack

import (
	"context"
	"path/filepath"
	"slices"
	"sync"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// envKeys is how what an action takes from the environment enters its key and its record: an env
// input's value, and key material a pack says took one (KeyItem.Env). Neither ever holds the value.
type envKeys struct {
	hidden *secrets.Set // the job's masked values: material that holds one took it, said or not
	secret func(name string) bool
	seal   func() *action.EnvSeal
}

func (x *Executor) envKeys(ctx context.Context, pa *PlannedAction) envKeys {
	return envKeys{hidden: secretsOf(ctx), secret: secretNames(pa), seal: sync.OnceValue(x.envSeal)}
}

// token is value's token under name, value having come from the variables vars. home says that the
// key made of it may not leave this machine, neither to store nor to look up: a credential's value
// is in it, or there is no key seed and the token is a plain digest, which a reader of a shared
// store could search for a short value (action.EnvSeal).
func (e envKeys) token(name, value string, vars []string) (tok string, home bool) {
	if e.hidden.In(value) || slices.ContainsFunc(vars, e.secret) {
		return action.EnvDigest(value), true
	}
	s := e.seal()
	return s.Seal(name, value), s == nil
}

// itemText is what a key item stands for as one text.
func itemText(k protocol.KeyItem) string {
	if k.Value != nil {
		return "value:" + *k.Value
	}
	return k.Digest
}

// secretNames says of a variable whether its name reads as a credential, or the workspace's (or
// the member's) .env declares it: its value keys a result on this machine only.
func secretNames(pa *PlannedAction) func(name string) bool {
	declared := sync.OnceValue(func() []map[string]string {
		var out []map[string]string
		for _, d := range []string{pa.Root, pa.Dir} {
			if d != "" {
				out = append(out, secrets.ReadDotEnv(filepath.Join(d, ".env")))
			}
		}
		return out
	})
	return func(name string) bool {
		return secrets.LooksSecret(name) || slices.ContainsFunc(declared(), func(env map[string]string) bool {
			_, ok := env[name]
			return ok
		})
	}
}
