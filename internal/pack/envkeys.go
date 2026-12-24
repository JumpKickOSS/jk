package pack

import (
	"context"
	"slices"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// envKeys is how what an action takes from the environment enters its key and its record: an env
// input's value, and key material a pack says took one (KeyItem.Env). Neither ever holds the value.
type envKeys struct {
	secrets *secrets.Set // the job's: material that holds a value of it took it, said or not
	seal    func() *action.EnvSeal
}

func (x *Executor) envKeys() envKeys {
	return envKeys{secrets: x.opts.Secrets, seal: x.envSeal}
}

// token is value's token under name, value having come from the variables vars. home says that the
// key made of it may not leave this machine, neither to store nor to look up: a credential's value
// is in it, or there is no key seed and the token is a plain digest, which a reader of a shared
// store could search for a short value (action.EnvSeal).
func (e envKeys) token(name, value string, vars []string) (tok string, home bool) {
	if e.secrets.In(value) || slices.ContainsFunc(vars, e.secrets.Credential) {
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

// sealed reports whether k may enter a key or a record only as envKeys.token makes it.
func sealed(k protocol.KeyItem) bool { return len(k.Env) > 0 || k.Personal }

// envSeal is how a variable's value enters a key: under the remote cache's key seed when there is
// one (action.EnvSeal), else as its plain digest (nil). It is asked for once in a run, so a run's
// keys are all made alike.
func (x *Executor) envSeal() *action.EnvSeal {
	x.sealOnce.Do(func() {
		if x.m != nil && x.m.cfg.Cache != nil {
			x.seal = x.m.cfg.Cache.EnvSeal(context.Background())
		}
	})
	return x.seal
}
