package clientcfg

import (
	"slices"
	"testing"

	"jumpkick.build/jk/internal/workspace"
)

// The client's keys and the daemon's [config] keys (what jk config and the dashboard show) are
// the same set, with the same defaults; only root keys of the user file (nerd-font) are the
// client's alone (D3).
func TestKeysAgreeWithTheDaemons(t *testing.T) {
	core := map[string]string{}
	for _, k := range workspace.CoreKeys {
		core[k.Name] = k.Default
	}
	var mine []string
	for _, k := range Keys {
		if k.Root {
			continue
		}
		mine = append(mine, k.Name)
		d, ok := core[k.Name]
		if !ok {
			t.Errorf("%s: the client has it, the daemon's [config] does not", k.Name)
		} else if d != k.Default {
			t.Errorf("%s: default %q here, %q in the daemon", k.Name, k.Default, d)
		}
	}
	for name := range core {
		if !slices.Contains(mine, name) {
			t.Errorf("%s: the daemon's [config] has it, the client does not", name)
		}
	}
}
