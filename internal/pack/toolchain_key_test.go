package pack

import (
	"context"
	"testing"
)

// identifier is a toolchain resolver whose installs are named by a test.
type identifier struct{ token *string }

func (identifier) Resolve(_ context.Context, token string) (string, error) { return "/opt/toy", nil }
func (i identifier) Identify(_ context.Context, kind, home string) (string, error) {
	return *i.token, nil
}

// The key of an action holds its toolchain's exact identity unless the action says
// toolchainSoft, and an action on a worker whose pool runs on a toolchain of its own holds the
// identity of the install the worker runs on (the JDK a test really ran on, not the member's):
// replacing that install with a patch release re-runs exact actions and keeps soft ones' hits
// (review C6).
func TestWorkerToolchainIdentityIsKeyed(t *testing.T) {
	cases := []struct {
		name string
		soft bool
		hit  bool // after the worker's install changed
	}{
		{"exact by default", false, false},
		{"soft when the pack says so", true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			installed := "toolchain:toyrt:toyrt-1.0.3"
			w := newWS(t, nil, withEnv("JK_TOY_WORKER_TOOLCHAIN=toyrt"), func(_ *ws, cfg *Config) {
				cfg.Toolchains = identifier{token: &installed}
			})
			w.register("toy", 0)
			table := `{}`
			if c.soft {
				table = `{"soft":true}`
			}
			lib := w.member("lib", "toy", table, map[string]string{"src/a.txt": "pub fn a\n"})
			if r := w.run(context.Background(), w.plan(lib)); !r.Success {
				t.Fatalf("first run: %+v", r.Nodes)
			}
			if r := w.run(context.Background(), w.plan(lib)); statuses(r)["lib:toy:compile"] != "cache-hit" {
				t.Fatalf("an unchanged install missed: %v", statuses(r))
			}
			installed = "toolchain:toyrt:toyrt-1.0.5"
			r := w.run(context.Background(), w.plan(lib))
			if got := statuses(r)["lib:toy:compile"] == "cache-hit"; got != c.hit {
				t.Fatalf("after the worker's install moved to 1.0.5: hit = %v, want %v (%v)", got, c.hit, statuses(r))
			}
		})
	}
}
