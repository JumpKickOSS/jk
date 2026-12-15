package nodepack

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/pipeline"
)

// The TypeScript host's exact facts depend on nothing of the asker's environment (tsGraph names
// none): an agent session whose shell differs from the one that prepared the facts (tsbench:
// another HOME, the jk wrapper on PATH once, not twice), or sets Node's own variables, answers
// from the prepared facts with no second extraction. Before, the facts were keyed on NODE_PATH,
// which no extraction reads.
func TestGraphFactsKeepAcrossShellsThatDifferInPathAndHome(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the TypeScript host")
	}
	node := needNodeOnPath(t)
	dir := tsProject(t, 3, false)
	base := t.TempDir()
	p, err := pipeline.New(pipeline.Config{Home: filepath.Join(base, "jkhome"), HelperDir: t.TempDir(), Packs: []string{},
		InProcess: []pipeline.InProcessPack{{Descriptor: New(Options{}).Descriptor(), New: func() pipeline.InProcessHost { return New(Options{}) }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	svc := graphsvc.New(graphsvc.Config{StateDir: filepath.Join(base, "state"), SweepEvery: -1}, p.GraphSource())
	defer svc.Close()

	sep := string(os.PathListSeparator)
	path := filepath.Dir(node) + sep + os.Getenv("PATH")
	wrapper := filepath.Join(base, "wrapper")
	env := func(home, path string, more ...string) map[string]string {
		e := map[string]string{"HOME": home, "USERPROFILE": home, "PATH": path}
		for i := 0; i+1 < len(more); i += 2 {
			e[more[i]] = more[i+1]
		}
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	shell := env(filepath.Join(base, "home-shell"), wrapper+sep+wrapper+sep+path)
	v, err := svc.Settled(graphsvc.WithEnv(ctx, shell), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Exact {
		t.Fatalf("the shell's pass: tier %s, %q", v.Tier, v.Note)
	}
	at := lastExactAt(t, svc, dir)

	// Agents' sessions: another HOME, the wrapper on PATH once, and what else differs between
	// shells, Node's own variables included (the host runs in jkd's environment, not the
	// asker's). Each is answered from the shell's facts, with no pass.
	agentHome := filepath.Join(base, "home-agent")
	for _, c := range []struct {
		name string
		env  map[string]string
	}{
		{"another HOME, the wrapper once", env(agentHome, wrapper+sep+path, "TERM", "dumb")},
		{"NODE_PATH and NODE_OPTIONS set", env(agentHome, wrapper+sep+path, "NODE_PATH", filepath.Join(base, "lib"), "NODE_OPTIONS", "--max-old-space-size=512")},
		{"no environment of its own", env(agentHome, path)},
	} {
		v, err := svc.Graph(graphsvc.WithEnv(ctx, c.env), dir)
		if err != nil {
			t.Fatal(err)
		}
		if !v.Exact || len(v.Passes) != 0 {
			t.Fatalf("%s: tier %s, %d passes, %q: facts set aside for variables that decide nothing of them", c.name, v.Tier, len(v.Passes), v.Note)
		}
		if _, err := svc.Settled(graphsvc.WithEnv(ctx, c.env), dir); err != nil {
			t.Fatal(err)
		}
		if got := lastExactAt(t, svc, dir); !got.Equal(at) {
			t.Errorf("%s: another pass ran (%v, was %v)", c.name, got, at)
		}
	}

	// An edit still gets its pass: the facts follow the files, not the asker.
	write(t, dir, map[string]string{"src/m0.ts": "export function f0(x: number): number {\n  return x + 1;\n}\n"})
	if v, err = svc.Settled(graphsvc.WithEnv(ctx, shell), dir); err != nil || !v.Exact {
		t.Fatalf("after an edit: exact %v, %q, %v", v.Exact, v.Note, err)
	}
	if got := lastExactAt(t, svc, dir); !got.After(at) {
		t.Errorf("no pass after an edit (%v, was %v)", got, at)
	}
}

// lastExactAt is when the workspace's exact pass last landed.
func lastExactAt(t *testing.T, svc *graphsvc.Service, root string) (at time.Time) {
	t.Helper()
	st, err := svc.Status(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range st.Members {
		if m.ExactAt.After(at) {
			at = m.ExactAt
		}
	}
	return at
}
