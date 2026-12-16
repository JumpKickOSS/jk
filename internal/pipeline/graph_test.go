package pipeline

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A pack's exact pass is handed the part of the asker's environment its descriptor's graph.env
// names and nothing else, none when it names none (its planEnv is the plan's, not the facts'); an
// asker without one stands for jkd's minimal environment (Config.Env).
func TestGraphSourceHandsEachPackTheEnvironmentItAsks(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"ws\"\n"})
	exact := func(name string, planEnv, graphEnv []string) InProcessPack {
		ip := fakeInProcess(name)
		ip.Descriptor.PlanEnv = planEnv
		ip.Descriptor.Methods = []string{"graph/extract"}
		ip.Descriptor.Graph = &protocol.GraphSupport{Exact: true, Env: graphEnv}
		return ip
	}
	// A pack whose facts come with its builds answers graph/extract's refactoring questions only:
	// asked through Extract, never given a pass.
	asks := func(name string, graphEnv []string) InProcessPack {
		ip := fakeInProcess(name)
		ip.Descriptor.Methods = []string{"graph/extract"}
		ip.Descriptor.Graph = &protocol.GraphSupport{Env: graphEnv}
		return ip
	}
	minimal := []string{"PATH=/bin", "HOME=/h", "GOPATH=/min"}
	p, err := New(Config{Home: filepath.Join(root, ".home"), HelperDir: t.TempDir(), Env: func() []string { return minimal },
		InProcess: []InProcessPack{
			exact("narrow", []string{"*"}, []string{"GO*", "HOME"}),
			exact("planned", []string{"ACME_*"}, nil),
			exact("nothing", nil, nil),
			asks("asks", []string{"ASK_*"}),
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	w, err := p.GraphSource().Workspace(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.ExactPacks, []string{"narrow", "planned", "nothing"}) || w.PackEnv == nil {
		t.Fatalf("exact packs %v, PackEnv set %v", w.ExactPacks, w.PackEnv != nil)
	}
	if !slices.Equal(w.AskPacks, []string{"asks"}) || w.Extract == nil {
		t.Fatalf("asked packs %v, Extract set %v", w.AskPacks, w.Extract != nil)
	}
	asker := map[string]string{"GOFLAGS": "-tags=x", "HOME": "/u", "TERM": "xterm", "ACME_MODE": "fast", "SECRET": "s3"}
	for _, c := range []struct {
		pack string
		env  map[string]string
		want map[string]string
	}{
		{"narrow", asker, map[string]string{"GOFLAGS": "-tags=x", "HOME": "/u"}},
		{"narrow", nil, map[string]string{"GOPATH": "/min", "HOME": "/h"}},
		{"planned", asker, nil},
		{"planned", nil, nil},
		{"nothing", asker, nil},
		{"asks", map[string]string{"ASK_X": "1", "HOME": "/u"}, map[string]string{"ASK_X": "1"}},
	} {
		if got := w.PackEnv(c.pack, c.env); !maps.Equal(got, c.want) {
			t.Errorf("%s handed %v from %v, want %v", c.pack, got, c.env, c.want)
		}
	}
}

// An exact pass a worker pool answers runs on the member's own toolchain of the pool's kind as its
// last plan bound it (not a role's), and on none a plan did not bind.
func TestBoundToolchainForAWorkerPass(t *testing.T) {
	e := &wsEntry{toolchains: map[string][]protocol.BoundToolchain{
		"web": {{Member: "web", Toolchain: "toolchain:node:24.1.0", Role: "tools"}, {Member: "web", Toolchain: "toolchain:node:22.3.0"}},
		"api": {{Member: "api", Toolchain: "toolchain:jdk:temurin-25"}},
	}}
	for _, c := range []struct{ member, kind, want string }{
		{"web", "node", "toolchain:node:22.3.0"},
		{"api", "node", ""},
		{"api", "jdk", "toolchain:jdk:temurin-25"},
		{"gone", "node", ""},
		{"web", "", ""},
	} {
		if got := e.boundToolchain(c.member, c.kind); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.member, c.kind, got, c.want)
		}
	}
}
