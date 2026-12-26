package gopack

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/protocol"
)

// One extractor per member, kept while its inputs hold, made anew when one changes: the go
// binary, the environment, the directory, and the build flags and tags the member builds with.
func TestGraphMemberKept(t *testing.T) {
	type in struct {
		member, bin string
		env, flags  []string
		tags        []string
		root, dir   string
	}
	base := in{".", "go", []string{"GOTOOLCHAIN=local"}, nil, nil, "/r", "/r"}
	get := func(p *Pack, i in) *gograph.Member {
		return p.graphMember(i.member, i.bin, i.env, i.flags, i.tags, i.root, i.dir)
	}
	p := New(Options{})
	a := get(p, base)
	with := func(f func(*in)) in { i := base; f(&i); return i }
	for _, tc := range []struct {
		name               string
		in                 in
		same               bool
		wantEnvContainsKey string
	}{
		{"same inputs", base, true, ""},
		{"another go binary", with(func(i *in) { i.bin = "/opt/go/bin/go" }), false, ""},
		{"another environment", with(func(i *in) { i.env = []string{"GOTOOLCHAIN=local", "GOCACHEPROG=x"} }), false, "GOCACHEPROG"},
		{"another directory", with(func(i *in) { i.dir = "/r/sub" }), false, ""},
		{"build tags", with(func(i *in) { i.tags = []string{"test", "sqlite"} }), false, ""},
		{"trimpath", with(func(i *in) { i.flags = []string{"-trimpath"} }), false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{})
			first := get(p, base)
			got := get(p, tc.in)
			if (got == first) != tc.same {
				t.Errorf("kept %v, want %v", got == first, tc.same)
			}
			if tc.wantEnvContainsKey != "" && !strings.Contains(strings.Join(got.Env, " "), tc.wantEnvContainsKey) {
				t.Errorf("env %v", got.Env)
			}
			if !slices.Equal(got.Tags, tc.in.tags) || !slices.Equal(got.BuildFlags, tc.in.flags) {
				t.Errorf("tags %v flags %v, want %v %v", got.Tags, got.BuildFlags, tc.in.tags, tc.in.flags)
			}
		})
	}
	if b := get(p, with(func(i *in) { i.member, i.dir = "other", "/r/other" })); b == a {
		t.Error("two members share an extractor")
	}
}

// The exact pass runs go list with the build's GOCACHEPROG: a helper that does not exist fails
// the pass, and naming it is the proof that it reached the go command.
func TestExtractUsesGraphCacheProg(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package m\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, tc := range []struct {
		name, prog string
		wantErr    bool
	}{
		{"own cache", "", false},
		{"missing helper", filepath.Join(root, "no-such-helper"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{GraphCacheProg: tc.prog})
			if _, err := p.describe(ctx, protocol.DescribeParams{Offline: true}); err != nil {
				t.Fatal(err)
			}
			frags, _, _, err := p.ExtractFragments(ctx, protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: []string{"a.go"}})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "no-such-helper") {
					t.Errorf("err %v, want the missing helper named", err)
				}
				return
			}
			if err != nil || len(frags) != 1 || len(frags[0].Decls) == 0 {
				t.Fatalf("fragments %d err %v", len(frags), err)
			}
			// The wire method answers the same facts.
			r, err := p.Host().Extract(ctx, nil, protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: []string{"a.go"}})
			var wire struct {
				Decls []json.RawMessage `json:"decls"`
			}
			if err == nil && len(r.Fragments) == 1 {
				err = json.Unmarshal(r.Fragments[0], &wire)
			}
			if err != nil || len(r.Fragments) != 1 || len(wire.Decls) != len(frags[0].Decls) {
				t.Errorf("wire answer %d fragments, %d decls, err %v", len(r.Fragments), len(wire.Decls), err)
			}
		})
	}
}

// The exact pass runs in the asker's environment (ExtractParams.Env): a GOFLAGS the go command
// refuses fails the pass, naming it, and the same pass without it succeeds. The descriptor asks
// for the go settings, not for every variable of a shell.
func TestExtractRunsInTheAskersEnvironment(t *testing.T) {
	d := New(Options{}).Descriptor()
	if d.Graph == nil || len(d.Graph.Env) == 0 || slices.Contains(d.Graph.Env, "*") || !slices.Contains(d.Graph.Env, "GO*") {
		t.Fatalf("graph.env %v: want the go settings, not everything", d.Graph)
	}
	if testing.Short() {
		t.Skip("runs the go command")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package m\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p := New(Options{})
	if _, err := p.describe(ctx, protocol.DescribeParams{Offline: true}); err != nil {
		t.Fatal(err)
	}
	in := protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: []string{"a.go"}, Env: map[string]string{"GOFLAGS": "-no-such-flag"}}
	if _, _, _, err := p.ExtractFragments(ctx, in); err == nil || !strings.Contains(err.Error(), "no-such-flag") {
		t.Fatalf("err %v: the asker's GOFLAGS did not reach the go command", err)
	}
	in.Env = map[string]string{"GOFLAGS": "-mod=mod"}
	if frags, _, _, err := p.ExtractFragments(ctx, in); err != nil || len(frags) != 1 {
		t.Fatalf("fragments %d err %v", len(frags), err)
	}
}

// The GOCACHEPROG line's program, as the go command splits it, is looked for before the pass.
func TestCacheProgStarts(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "with space", exeName("helper"))
	if err := os.MkdirAll(filepath.Dir(helper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(filepath.Dir(helper), exeName("jk"))
	if err := cacheProgStarts(cacheProgLine(missing, "", "/x", "/y")); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("a missing helper in a quoted dir: %v", err)
	}
	for _, line := range []string{`"` + helper + `" -dir x`, "'" + helper + "'", helper} {
		if strings.Contains(line, " ") && !strings.ContainsAny(line, `"'`) {
			continue // unquoted with a space: not a line cacheProgLine writes
		}
		if err := cacheProgStarts(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	if err := cacheProgStarts(filepath.Join(dir, "no-such-helper") + " -dir x"); err == nil || !strings.Contains(err.Error(), "no-such-helper") {
		t.Errorf("missing: %v", err)
	}
}

// The exact pass reads the member as its builds do with the [go] tables the call hands it (no
// plan has read the member): a package whose files all need -tags test is read by the host pass
// with tags = ["test"]; without them a tags pass reads it, and the go command's "build
// constraints exclude all Go files" there is no problem.
func TestExtractReadsTheMembersTags(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	root := t.TempDir()
	for p, body := range map[string]string{
		"go.mod":              "module m\n\ngo 1.22\n",
		"a.go":                "package m\n\nfunc A() {}\n",
		"scenarios/s.go":      "//go:build test\n\npackage scenarios\n\nfunc S() {}\n",
		"scenarios/t_test.go": "//go:build test\n\npackage scenarios\n\nimport \"testing\"\n\nfunc TestS(t *testing.T) { S() }\n",
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	files := []string{"a.go", "scenarios/s.go", "scenarios/t_test.go"}
	for _, tc := range []struct {
		name   string
		tables string
		passes []string
	}{
		{"the member's tags", `{"go":{"tags":["test"]}}`, []string{"host"}},
		{"no tags", "", []string{"-tags=test", "host"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{})
			if _, err := p.describe(ctx, protocol.DescribeParams{Offline: true}); err != nil {
				t.Fatal(err)
			}
			params := protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: files}
			if tc.tables != "" {
				params.Tables = json.RawMessage(tc.tables)
			}
			frags, diags, _, err := p.ExtractFragments(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			read := false
			for _, f := range frags {
				for _, fl := range f.Files {
					read = read || fl.Path == "scenarios/s.go"
				}
			}
			var passes []string
			for _, ps := range p.graphs["."].m.LastPasses() {
				passes = append(passes, ps.Pass)
			}
			slices.Sort(passes)
			if len(diags) > 0 || !read || !slices.Equal(passes, tc.passes) {
				t.Errorf("scenarios/s.go read %v by passes %v (want %v); problems %v", read, passes, tc.passes, diags)
			}
		})
	}
}

// The identity of the exact facts under an environment (graph/extract with Identity set) is what
// the go command resolves it to: a PATH, HOME or proxy that differ while the settings found
// through them do not give the same identity; a GOFLAGS set in the environment or in the go env
// -w file a HOME locates gives another (JK-1ZNDZ).
func TestEnvIdentityIsTheResolvedGoEnv(t *testing.T) {
	if d := New(Options{}).Descriptor(); d.Graph == nil || !d.Graph.EnvIdentity {
		t.Fatal("the descriptor does not say the pack answers its facts' identity")
	}
	if testing.Short() {
		t.Skip("runs the go command")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Where the go command looks for its env file: a user's configuration directory, which on macOS
	// only HOME moves.
	tagged := filepath.Join(base, "tagged")
	taggedBy, goenv := map[string]string{"XDG_CONFIG_HOME": tagged, "APPDATA": tagged}, filepath.Join(tagged, "go", "env")
	if runtime.GOOS == "darwin" {
		taggedBy, goenv = map[string]string{"HOME": tagged}, filepath.Join(tagged, "Library", "Application Support", "go", "env")
	}
	if err := os.MkdirAll(filepath.Dir(goenv), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goenv, []byte("GOFLAGS=-tags=other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Dir(goBin) + string(os.PathListSeparator) + os.Getenv("PATH")
	env := func(change map[string]string) map[string]string {
		e := map[string]string{"PATH": path, "HOME": filepath.Join(base, "home"), "XDG_CONFIG_HOME": filepath.Join(base, "home", ".config"),
			"APPDATA": filepath.Join(base, "home", "AppData"), "USERPROFILE": filepath.Join(base, "home"),
			"GOPATH": filepath.Join(base, "gopath"), "GOCACHE": filepath.Join(base, "gocache"), "GOTOOLCHAIN": "local", "GOFLAGS": ""}
		for k, v := range change {
			e[k] = v
		}
		return e
	}
	// The go command leaves a process behind that writes its telemetry under the home, while the
	// test's directory is removed.
	off := exec.Command(goBin, "telemetry", "off")
	for k, v := range env(nil) {
		off.Env = append(off.Env, k+"="+v)
	}
	if runtime.GOOS == "windows" {
		off.Env = append(off.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	if out, err := off.CombinedOutput(); err != nil {
		t.Fatalf("go telemetry off: %v\n%s", err, out)
	}
	p := New(Options{})
	ctx := context.Background()
	identity := func(e map[string]string) string {
		t.Helper()
		r, err := p.Host().Extract(ctx, nil, protocol.ExtractParams{Root: root, Tier: "exact", Env: e, Identity: true})
		if err != nil || r.Identity == "" || len(r.Fragments) != 0 {
			t.Fatalf("identity %q, %d fragments, err %v", r.Identity, len(r.Fragments), err)
		}
		return r.Identity
	}
	want := identity(env(nil))
	for _, c := range []struct {
		name   string
		change map[string]string
		same   bool
	}{
		{"PATH with an entry twice", map[string]string{"PATH": filepath.Join(base, "w") + string(os.PathListSeparator) + filepath.Join(base, "w") + string(os.PathListSeparator) + path}, true},
		{"another HOME with no go env file", map[string]string{"HOME": filepath.Join(base, "other"), "USERPROFILE": filepath.Join(base, "other"),
			"XDG_CONFIG_HOME": filepath.Join(base, "other", ".config"), "APPDATA": filepath.Join(base, "other", "AppData")}, true},
		{"a proxy", map[string]string{"HTTPS_PROXY": "http://proxy.invalid:3128", "GOPROXY": "off"}, true},
		{"GOFLAGS", map[string]string{"GOFLAGS": "-tags=other"}, false},
		{"a go env file setting GOFLAGS", taggedBy, false},
		{"another module cache", map[string]string{"GOPATH": filepath.Join(base, "gopath2")}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := identity(env(c.change)); (got == want) != c.same {
				t.Errorf("same identity %v, want %v", got == want, c.same)
			}
		})
	}
}

func exeName(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}
