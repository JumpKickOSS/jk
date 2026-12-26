package pack

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// Workspaces built one after another keep at most the bound's idle hosts of a pack between them:
// past it the least recently used idle host is shut down by the reap loop, a busy host neither
// counts nor is stopped, and the workspace whose host went starts it again on its next use
// (ticket JK-4FR0Y: one JVM per workspace the daemon ever built, until each one's idle-out).
func TestIdleHostsPastTheBoundRetireLeastRecentlyUsed(t *testing.T) {
	hosts := NewHostSet(2)
	pools := NewPools()
	ctx := context.Background()
	var wss []*ws
	for range 3 {
		w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Hosts = hosts; c.Pools = pools }))
		wss = append(wss, w)
	}
	host := func(i int) *Host {
		h, err := wss[i].m.Host("toy")
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	use := func(i int) {
		t.Helper()
		if _, err := host(i).Describe(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond) // a coarse clock (Windows) still orders the uses
	}
	running := func() (out [3]bool) {
		for i := range wss {
			out[i] = host(i).Status().Running
		}
		return out
	}
	waitFor := func(want [3]bool, what string) {
		t.Helper()
		deadline := time.Now().Add(hungAfter)
		for running() != want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: hosts running %v, want %v: %s", what, running(), want, hung("such hosts running"))
			}
			time.Sleep(10 * time.Millisecond)
		}
		// And it stays so: the bound stops no more than it must (three reap passes).
		time.Sleep(60 * time.Millisecond)
		if got := running(); got != want {
			t.Fatalf("%s: hosts running %v after settling, want %v", what, got, want)
		}
	}

	use(0)
	use(1)
	use(2)
	waitFor([3]bool{false, true, true}, "three workspaces used in turn, two idle hosts kept")
	if idle, busy := hosts.Running(); idle != 2 || busy != 0 {
		t.Fatalf("the set counts %d idle and %d busy hosts, want 2 and 0", idle, busy)
	}

	release, err := host(1).Hold(ctx) // busy: neither counted nor stopped
	if err != nil {
		t.Fatal(err)
	}
	use(0) // started again
	waitFor([3]bool{true, true, true}, "one busy and two idle")
	release() // now three idle: 2 was used least recently
	waitFor([3]bool{true, true, false}, "the busy host released")
	if host(2).Status().Starts != 1 || host(0).Status().Starts != 2 {
		t.Fatalf("starts: %d and %d, want workspace 0's host started twice and 2's once", host(0).Status().Starts, host(2).Status().Starts)
	}

	// A manager that shuts down leaves the set.
	sctx, cancel := context.WithTimeout(ctx, hungAfter)
	defer cancel()
	_ = wss[0].m.Shutdown(sctx)
	if n := len(hosts.all()); n != 2 {
		t.Fatalf("the set holds %d hosts after one manager's shutdown, want 2", n)
	}
}

// With no bound (0, and the default of a manager given no set) every idle host stays until its own
// idle-out.
func TestNoIdleHostBoundKeepsEveryHost(t *testing.T) {
	hosts := NewHostSet(0)
	ctx := context.Background()
	var hs []*Host
	for range 3 {
		w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Hosts = hosts }))
		h, err := w.m.Host("toy")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.Describe(ctx); err != nil {
			t.Fatal(err)
		}
		hs = append(hs, h)
	}
	time.Sleep(60 * time.Millisecond) // three reap passes
	for i, h := range hs {
		if !h.Status().Running {
			t.Fatalf("host %d was stopped with no bound", i)
		}
	}
	if n := hosts.retireIdle(time.Now()); n != 0 {
		t.Fatalf("retired %d with no bound", n)
	}
}

// One host process per identity for the whole daemon: two workspaces whose packs are the same
// (one directory, one launch) plan on one process, each request naming its own root; the fetch/get
// a request sends is answered for the workspace it names; a workspace that shuts down leaves the
// process to the other, and the last one's shutdown stops it.
func TestWorkspacesOfOneIdentityShareOneHostProcess(t *testing.T) {
	hosts := NewHostSet(2)
	pools := NewPools()
	ctx := context.Background()
	a := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Hosts = hosts; c.Pools = pools }))
	b := newWS(t, nil, withConfig(func(c *Config) { c.Hosts = hosts; c.Pools = pools }))
	desc, err := ReadDescriptor(filepath.Join(a.root, "packs", "toy", DescriptorFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.m.Register(desc); err != nil {
		t.Fatal(err)
	}
	libA := a.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "a\n"})
	libB := b.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "b\n"})
	for i := range 2 {
		if r := a.run(ctx, a.plan(libA)); !r.Success {
			t.Fatalf("round %d: workspace a's build failed", i)
		}
		if r := b.run(ctx, b.plan(libB)); !r.Success {
			t.Fatalf("round %d: workspace b's build failed", i)
		}
	}
	ha, _ := a.m.Host("toy")
	hb, _ := b.m.Host("toy")
	if ha.current() != hb.current() || ha.current() == nil {
		t.Fatal("the two workspaces reach two host processes of one identity")
	}
	if n := hosts.Starts(); n != 1 {
		t.Fatalf("the host started %d times for two workspaces, want once", n)
	}
	if sa, sb := ha.Status(), hb.Status(); !sa.Running || sa.PID != sb.PID {
		t.Fatalf("status: %+v and %+v, want one running process", sa, sb)
	}
	p := ha.current()
	asks := func(token, root string) *Manager {
		m, _ := p.answersFor(token, root)
		return m
	}
	rootA, rootB := a.m.cfg.WorkspaceRoot, b.m.cfg.WorkspaceRoot
	if asks("", rootA) != a.m || asks("", rootB) != b.m {
		t.Error("a request naming a workspace is not answered for it")
	}
	if asks("", "") != nil || asks("r99", rootA) != nil || asks("", t.TempDir()) != nil {
		t.Error("a request of nobody known is answered: no name, a token of no running request, a root not served")
	}

	sctx, cancel := context.WithTimeout(ctx, hungAfter)
	defer cancel()
	_ = a.m.Shutdown(sctx)
	if !hb.Status().Running {
		t.Fatal("one workspace's shutdown stopped the host the other uses")
	}
	if asks("", rootA) != nil || asks("", "") != b.m {
		t.Error("after a's shutdown its root is answered by another, or a request naming nothing not by the one left")
	}
	if r := b.run(ctx, b.plan(libB)); !r.Success {
		t.Fatal("workspace b's build after a's shutdown failed")
	}
	if n := hosts.Starts(); n != 1 {
		t.Fatalf("the host started %d times, want once", n)
	}
	_ = b.m.Shutdown(sctx)
	if hb.Status().Running || len(hosts.all()) != 0 {
		t.Fatal("the last workspace's shutdown left its host running in the set")
	}
}

// A host's identity is its pack, its directory, the toolchain home it runs on and its launch:
// anything of those that differs is another process.
func TestHostIdentity(t *testing.T) {
	base := hostIdentity("java", "/p", "/jdk/25", []string{"java", "-jar"}, map[string]string{"A": "1"})
	for _, tc := range []struct {
		name string
		key  string
		same bool
	}{
		{"the same", hostIdentity("java", "/p", "/jdk/25", []string{"java", "-jar"}, map[string]string{"A": "1"}), true},
		{"another pack", hostIdentity("node", "/p", "/jdk/25", []string{"java", "-jar"}, map[string]string{"A": "1"}), false},
		{"another directory", hostIdentity("java", "/q", "/jdk/25", []string{"java", "-jar"}, map[string]string{"A": "1"}), false},
		{"another toolchain home", hostIdentity("java", "/p", "/jdk/21", []string{"java", "-jar"}, map[string]string{"A": "1"}), false},
		{"another launch", hostIdentity("java", "/p", "/jdk/25", []string{"java", "-cp"}, map[string]string{"A": "1"}), false},
		{"another launch environment", hostIdentity("java", "/p", "/jdk/25", []string{"java", "-jar"}, map[string]string{"A": "2"}), false},
	} {
		if (tc.key == base) != tc.same {
			t.Errorf("%s: same identity %v, want %v", tc.name, tc.key == base, tc.same)
		}
	}
}

// A handle stays on the process it reached while that process runs, though the identity it would
// resolve to now differs (a call without the job's hints, which chose the toolchain home, resolves
// to another install): the home is chosen when a host starts, as before one host served many
// workspaces. Once that process is gone, the handle reaches the identity it resolves to then.
func TestAHandleStaysOnItsRunningProcess(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Hosts = NewHostSet(2) }))
	h, err := w.m.Host("toy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Describe(ctx); err != nil {
		t.Fatal(err)
	}
	first := h.current()
	other := *h.disk
	other.Host.Env = maps.Clone(other.Host.Env)
	if other.Host.Env == nil {
		other.Host.Env = map[string]string{}
	}
	other.Host.Env["JK_TEST_OTHER_IDENTITY"] = "1"
	h.disk = &other // what the handle resolves to now is another identity
	if _, err := h.Describe(ctx); err != nil {
		t.Fatal(err)
	}
	if h.current() != first || w.m.cfg.Hosts.Starts() != 1 {
		t.Fatalf("a call while the process runs reached another (starts %d)", w.m.cfg.Hosts.Starts())
	}
	first.stop(ctx)
	if _, err := h.Describe(ctx); err != nil {
		t.Fatal(err)
	}
	if h.current() == first || h.current().key == first.key {
		t.Fatal("once the process was gone, the handle did not reach the identity it resolves to now")
	}
}

// homeByHints resolves a host's toolchain home as the pipeline does when two installs of one
// version are on the machine: the job's environment names one (hinted), jkd's own discovery finds
// the other (found).
type homeByHints struct{ hinted, found string }

func (r homeByHints) Resolve(context.Context, string) (string, error) { return r.found, nil }

func (r homeByHints) ResolveHost(ctx context.Context, _, _ string) (string, error) {
	if JobEnvOf(ctx) != nil {
		return r.hinted, nil
	}
	return r.found, nil
}

func (r homeByHints) HoldsHost(_ context.Context, _, _, home string) bool { return isDir(home) }

// For one workspace and unchanged inputs a pack host's toolchain home, and with it the identity
// its process and its plan-cache answers are kept under, is the same whichever caller asks and
// whether or not the host runs: a call without a job's environment (project/info, the AGENTS.md
// refresh, a background graph pass) after the host idled out reaches the home the job's hints
// chose, not the install jkd's own discovery picks (CI's runner: setup-java's JDK named by
// JAVA_HOME beside /usr/lib/jvm's; the plan cache dropped every answer and a host was started).
// A home that is gone is resolved again.
func TestAHostsHomeStaysForCallsWithoutAJob(t *testing.T) {
	cases := []struct {
		name       string
		removeHome bool
		want       string // "hinted" or "found"
	}{
		{"the job's home", false, "hinted"},
		{"the job's home was removed", true, "found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := homeByHints{hinted: t.TempDir(), found: t.TempDir()}
			w := newWS(t, []string{"toy"}, withConfig(func(cfg *Config) {
				cfg.Hosts = NewHostSet(2)
				cfg.Toolchains = r
			}))
			h, err := w.m.Host("toy")
			if err != nil {
				t.Fatal(err)
			}
			d := *h.disk
			d.Host.Toolchain = "toy"
			h.disk = &d
			bg := context.Background()
			job := WithJobEnv(bg, map[string]string{"TOY_HOME": r.hinted})
			desc, err := h.Describe(job)
			if err != nil {
				t.Fatal(err)
			}
			if got := h.runtime(); got != r.hinted {
				t.Fatalf("the job's host runs on %s, want %s", got, r.hinted)
			}
			ident := w.m.packIdentity(h, desc)
			h.current().stop(bg) // idled out
			if c.removeHome {
				if err := os.Remove(r.hinted); err != nil {
					t.Fatal(err)
				}
			}
			want := map[string]string{"hinted": r.hinted, "found": r.found}[c.want]
			// What a plan without a job asks first: the descriptor known, and the identity.
			if known := h.known(bg); (known != nil) != (c.want == "hinted") {
				t.Fatalf("descriptor known without a start: %v", known != nil)
			}
			if got := h.runtime(); got != want {
				t.Fatalf("a call without a job reached %s, want %s", got, want)
			}
			if same := w.m.packIdentity(h, desc) == ident; same != (c.want == "hinted") {
				t.Fatalf("the pack's identity unchanged: %v", same)
			}
			if _, err := h.Describe(bg); err != nil {
				t.Fatal(err)
			}
			if got := h.runtime(); got != want || w.m.cfg.Hosts.Starts() != 2 {
				t.Fatalf("a start without a job ran on %s (starts %d), want %s", got, w.m.cfg.Hosts.Starts(), want)
			}
		})
	}
}

// With two installs of one version on the machine, the home a job's hints chose is the host's for
// the first call of the next daemon too, when that call carries no job's environment
// (project/info): the build after it, with the hints, reaches the identity that call reached, and
// neither starts a host for what the kept plan cache knows. A worker pool with a request of its
// own runs there as well for a job without an environment.
func TestAHostsHomeOutlivesTheDaemon(t *testing.T) {
	r := homeByHints{hinted: t.TempDir(), found: t.TempDir()}
	home := t.TempDir()
	w := newWS(t, []string{"toy"}, withConfig(func(cfg *Config) {
		cfg.Hosts = NewHostSet(2)
		cfg.Toolchains = r
		cfg.PlanCacheDir = filepath.Join(home, "plan")
	}))
	bg := context.Background()
	job := WithJobEnv(bg, map[string]string{"TOY_HOME": r.hinted})
	host := func() *Host {
		t.Helper()
		h, err := w.m.Host("toy")
		if err != nil {
			t.Fatal(err)
		}
		d := *h.disk
		d.Host.Toolchain = "toy"
		h.disk = &d
		return h
	}
	reach := func(h *Host, ctx context.Context) string {
		t.Helper()
		p, err := h.proc(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p.key
	}
	h := host()
	if _, err := h.Describe(job); err != nil {
		t.Fatal(err)
	}
	built := reach(h, job)

	w.restart()
	h = host()
	info := reach(h, bg)
	if info != built {
		t.Errorf("after a restart project/info reached %q, the build before it %q", info, built)
	}
	if known := h.known(bg); known == nil {
		t.Error("the host's descriptor was not known without a start")
	}
	if after := reach(h, job); after != info {
		t.Errorf("the build after project/info reached %q, it %q", after, info)
	}
	launch := &protocol.WorkerLaunch{Pool: "toyc", Toolchain: "toy", ToolchainRequest: "3"}
	if got, err := w.m.workerToolchain(job, launch, ""); err != nil || got != r.hinted {
		t.Fatalf("a job's worker runs on %s %v", got, err)
	}
	if got, err := w.m.workerToolchain(bg, launch, ""); err != nil || got != r.hinted {
		t.Errorf("the worker of a job without an environment runs on %s %v, want the last job's %s", got, err, r.hinted)
	}
	// The home gone: jkd's own discovery decides.
	if err := os.Remove(r.hinted); err != nil {
		t.Fatal(err)
	}
	w.restart()
	if p, err := host().proc(bg); err != nil || p.home != r.found {
		t.Errorf("the kept home is gone: reached %+v %v, want %s", p, err, r.found)
	}
}
