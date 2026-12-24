package pack

import (
	"context"
	"slices"
	"strings"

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

func (x *Executor) envKeys(ctx context.Context) envKeys {
	return envKeys{hidden: secretsOf(ctx), secret: x.credential, seal: x.envSeal}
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

// sealed reports whether k may enter a key or a record only as envKeys.token makes it.
func sealed(k protocol.KeyItem) bool { return len(k.Env) > 0 || k.Personal }

// credential says of a variable whether its value keys a result on this machine only, whatever the
// value and whichever module reads it: its name reads as a credential, or the job takes one from it
// (RunOptions.Credentials).
func (x *Executor) credential(name string) bool {
	return secrets.LooksSecret(name) || slices.ContainsFunc(x.opts.Credentials, func(c string) bool { return strings.EqualFold(c, name) })
}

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
