package pack

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// A job warms its packs' catalogs once it calls their hosts (HostCalls.After, as
// internal/pipeline's warmCatalogs does): a plan answered from the plan cache calls no host, so
// the warm-up starts none (a no-op build after the host idled out started one for a catalog its
// binds did not read, whenever the copy on disk was stale or its ask had failed); a plan that asks
// the host warms the catalog on the host it starts, one start for both.
func TestCatalogWarmUpWaitsForTheJobsHostCall(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cached    bool // the job's plan comes from the plan cache, with no host running
		wantWarm  bool
		wantStart int
	}{
		{"a plan from the plan cache", true, false, 0},
		{"a plan that asks the host", false, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := keptWS(t, keptDecl)
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n", "jk.toml": "[toy]\n"})
			if tc.cached {
				if p := w.plan(lib); p.Asked == 0 {
					t.Fatal("the first plan asked nothing")
				}
				w.restart() // the host gone, the plan cache kept
			}
			tools, err := toolchain.New(toolchain.Config{Root: filepath.Join(t.TempDir(), "toolchains"), HomeDir: t.TempDir(),
				Getenv: func(string) string { return "" }})
			if err != nil {
				t.Fatal(err)
			}
			if err := tools.Register(toolchain.Descriptor{Kind: "toyrt", Level: protocol.ToolchainLevel{Components: 1},
				Identity: "{vendor}-{version}", Catalog: protocol.ToolchainCatalog{FromPack: true}}); err != nil {
				t.Fatal(err)
			}
			h, err := w.m.Host("toy")
			if err != nil {
				t.Fatal(err)
			}

			job, cancel := context.WithCancel(context.Background())
			defer cancel()
			job, calls := WithHostCalls(job)
			warmed := make(chan error, 1)
			var fired atomic.Bool
			calls.After("other", func() { t.Error("a call to the toy host ran what waits for another pack's") })
			calls.After("toy", func() {
				fired.Store(true)
				go func() { warmed <- tools.WarmPackCatalog(job, "toyrt", hostIndex(h, "toyrt", tools.Platform())) }()
			})
			p, err := w.m.Plan(job, PlanRequest{Verb: "build", Members: []Member{lib}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.cached && (p.Asked != 0 || p.Reused == 0) {
				t.Fatalf("plan asked %d reused %d; want every answer from the plan cache", p.Asked, p.Reused)
			}
			if fired.Load() != tc.wantWarm {
				t.Fatalf("the warm-up began %v, want %v", fired.Load(), tc.wantWarm)
			}
			if tc.wantWarm {
				select {
				case err := <-warmed:
					if err != nil {
						t.Fatalf("the warm-up: %v", err)
					}
				case <-time.After(30 * time.Second):
					t.Fatal("the warm-up did not end")
				}
			}
			cancel() // the job ends
			if got := w.m.Status()[0].Starts; got != tc.wantStart {
				t.Fatalf("the host started %d times, want %d", got, tc.wantStart)
			}
			// A call that comes after the first runs what waits for it at once.
			ran := false
			if calls.After("toy", func() { ran = true }); ran != tc.wantWarm {
				t.Fatalf("After on a host the job reached ran %v, want %v", ran, tc.wantWarm)
			}
		})
	}
}
