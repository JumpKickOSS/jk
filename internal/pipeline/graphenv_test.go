package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// The exact facts of a pack that answers their identity (graph.envIdentity) are kept for an
// asker whose environment differs only where the pack's tools resolve it alike, and set aside,
// with the answer saying why, for one whose settings differ (JK-1ZNDZ). An agent's `jk mcp`
// session and the shell that built the project differ in PATH and HOME; with the facts keyed on
// those values, the session's first question set them aside and answered from syntactic facts.
func TestGraphFactsKeepAcrossEnvironmentsThatResolveAlike(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	goroot := filepath.Dir(filepath.Dir(goBin))
	if out, err := exec.Command(goBin, "env", "GOROOT").Output(); err == nil {
		goroot = strings.TrimSpace(string(out))
	}
	inst, ok := gopack.InspectHome(goroot)
	if !ok {
		t.Skipf("no Go install at %s", goroot)
	}
	opts := gopack.Options{Installs: func() []protocol.Install { return []protocol.Install{inst} }}
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	writeFiles(t, root, map[string]string{
		"go.mod": "module m\n\ngo 1.22\n",
		"a.go":   "package m\n\nfunc Hello() string { return \"hi\" }\n",
		"b.go":   "package m\n\nfunc World() string { return Hello() }\n",
	})
	p, err := New(Config{Home: filepath.Join(base, "jkhome"), HelperDir: t.TempDir(), Packs: []string{},
		InProcess: []InProcessPack{{Descriptor: gopack.New(opts).Descriptor(), New: func() InProcessHost { return gopack.New(opts) }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	svc := graphsvc.New(graphsvc.Config{StateDir: filepath.Join(base, "state"), SweepEvery: -1}, p.GraphSource())
	defer svc.Close()

	sep := string(os.PathListSeparator)
	path := filepath.Join(goroot, "bin") + sep + os.Getenv("PATH")
	env := func(home, path string, more ...string) map[string]string {
		e := map[string]string{"HOME": home, "PATH": path, "GOPATH": filepath.Join(base, "gopath"),
			"GOMODCACHE": filepath.Join(base, "gopath", "mod"), "GOCACHE": filepath.Join(base, "gocache"),
			"GOFLAGS": "", "GOTOOLCHAIN": "local", "GOPROXY": "off", "XDG_CONFIG_HOME": filepath.Join(home, ".config")}
		if runtime.GOOS == "windows" {
			e["USERPROFILE"], e["APPDATA"] = home, filepath.Join(home, "AppData")
		}
		for i := 0; i+1 < len(more); i += 2 {
			e[more[i]] = more[i+1]
		}
		return e
	}
	ctx := context.Background()
	shell := env(filepath.Join(base, "home-shell"), filepath.Join(base, "wrapper")+sep+filepath.Join(base, "wrapper")+sep+path)
	v, err := svc.Settled(graphsvc.WithEnv(ctx, shell), root)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Exact {
		t.Fatalf("the shell's pass: tier %s, %q", v.Tier, v.Note)
	}
	at := exactAt(t, svc, root)

	// The agent's session: another HOME (no go env -w file in either), its PATH with the wrapper
	// once, the same go settings. Its question is answered from the shell's facts, no pass.
	agent := env(filepath.Join(base, "home-agent"), filepath.Join(base, "wrapper")+sep+path, "TERM", "dumb")
	v, err = svc.Graph(graphsvc.WithEnv(ctx, agent), root)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Exact || len(v.Passes) != 0 {
		t.Fatalf("the agent's question: tier %s, %d passes, %q: facts set aside for a PATH and HOME that resolve alike", v.Tier, len(v.Passes), v.Note)
	}
	if _, err := svc.Settled(graphsvc.WithEnv(ctx, agent), root); err != nil {
		t.Fatal(err)
	}
	if got := exactAt(t, svc, root); !got.Equal(at) {
		t.Errorf("another pass ran for the agent (%v, was %v)", got, at)
	}

	// A go env -w file in the agent's HOME that sets a build tag: its settings differ, so the
	// facts are set aside until its pass lands, and the answer says why.
	goenv := filepath.Join(agent["XDG_CONFIG_HOME"], "go", "env")
	switch runtime.GOOS {
	case "windows":
		goenv = filepath.Join(agent["APPDATA"], "go", "env")
	case "darwin":
		goenv = filepath.Join(agent["HOME"], "Library", "Application Support", "go", "env")
	}
	writeFiles(t, filepath.Dir(goenv), map[string]string{"env": "GOFLAGS=-tags=other\n"})
	// A new environment (the identity is asked of the pack once per distinct one).
	tagged := env(agent["HOME"], filepath.Join(base, "other")+sep+agent["PATH"])
	v, err = svc.Graph(graphsvc.WithEnv(ctx, tagged), root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Exact || !strings.Contains(v.Note, "read in another environment") {
		t.Errorf("a question under other go settings: exact %v, %q", v.Exact, v.Note)
	}
	if v, err = svc.Settled(graphsvc.WithEnv(ctx, tagged), root); err != nil || !v.Exact || strings.Contains(v.Note, "another environment") {
		t.Errorf("after its pass: exact %v, %q, %v", v.Exact, v.Note, err)
	}
}

// exactAt is when the workspace's exact pass last landed.
func exactAt(t *testing.T, svc *graphsvc.Service, root string) (at time.Time) {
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
