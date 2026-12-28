package gopack

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/gopack/testwatch"
	"jumpkick.build/jk/protocol"
)

var record = flag.Bool("record", false, "re-record testdata/planmod-golist.json with the real go command")

// TestRecordGoList re-records the go list output the plan tests replay. Standard-library packages
// are dropped (the planner keys them through the toolchain) and paths become $MOD.
func TestRecordGoList(t *testing.T) {
	if !*record {
		t.Skip("run with -record to re-record")
	}
	mod, _ := filepath.Abs("testdata/planmod")
	out, err := golist.ExecRunner{}.Run(context.Background(), "go", mod, []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod"}, golist.ListArgs(true)...)
	if err != nil {
		t.Fatal(err)
	}
	pkgs, err := golist.ParseList(out)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "\t")
	for _, p := range pkgs {
		if p.Standard {
			continue
		}
		if p.IsTestMain() {
			p.GoFiles, p.CompiledGoFiles = nil, nil // generated, in the build cache
		}
		p.Target = "" // the install path, under the recording machine's GOPATH
		var deps []string
		for _, d := range p.Deps {
			if strings.Contains(strings.SplitN(d, "/", 2)[0], ".") {
				deps = append(deps, d)
			}
		}
		p.Deps = deps
		if err := enc.Encode(p); err != nil {
			t.Fatal(err)
		}
	}
	s := strings.ReplaceAll(buf.String(), mod, "$MOD")
	if err := os.WriteFile("testdata/planmod-golist.json", []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// replayRunner answers go list with the recorded output, rooted at the fixture's real path.
type replayRunner struct {
	data  []byte
	calls [][]string
	env   map[string]string // go env -json's answer: defaultGoEnv with these set
	envs  [][]string        // the environment of each call
}

// defaultGoEnv is a go env -json answer: cgo off, nothing set, a GOGCCFLAGS naming a temporary
// directory (it changes on every real call).
var defaultGoEnv = map[string]string{"CGO_ENABLED": "0", "GOFLAGS": "", "GOOS": "linux", "GOARCH": "amd64",
	"GOAMD64": "v1", "GOEXPERIMENT": "", "CC": "gcc", "GOENV": "off", "GOVERSION": "go1.27.3", "GOROOT": "/sdk/go1.27.3", "GOMODCACHE": "/mod"}

var gccFlagsCall atomic.Int32

func (r *replayRunner) goenv() string {
	m := maps.Clone(defaultGoEnv)
	maps.Copy(m, r.env)
	m["GOGCCFLAGS"] = fmt.Sprintf("-ffile-prefix-map=/tmp/go-build%d=/tmp/go-build", gccFlagsCall.Add(1))
	b, _ := json.Marshal(m)
	return string(b)
}

func (r *replayRunner) Run(ctx context.Context, goBin, dir string, env []string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, args)
	r.envs = append(r.envs, env)
	if len(args) > 0 && args[0] == "env" {
		return []byte(r.goenv()), nil
	}
	if len(args) == 0 || args[0] != "list" {
		return nil, fmt.Errorf("unexpected go %v", args)
	}
	return r.data, nil
}

func newReplay(t *testing.T) (*replayRunner, string) {
	t.Helper()
	mod, _ := filepath.Abs("testdata/planmod")
	data, err := os.ReadFile("testdata/planmod-golist.json")
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := json.Marshal(mod)
	data = bytes.ReplaceAll(data, []byte("$MOD"), enc[1:len(enc)-1])
	return &replayRunner{data: data}, mod
}

func fakeInstalls() []protocol.Install {
	return []protocol.Install{{Home: "/sdk/go1.27.3", Toolchain: Token("1.27.3", linuxAmd64), Version: "1.27.3"}}
}

func planFixture(t *testing.T, verb string, req *protocol.BuildRequest, tables string) (protocol.PlanResult, *replayRunner) {
	t.Helper()
	return planFixtureEnv(t, verb, req, tables, nil, nil)
}

// planFixtureEnv plans with a job environment and a go env -json answer (over defaultGoEnv).
func planFixtureEnv(t *testing.T, verb string, req *protocol.BuildRequest, tables string, jobEnv, goenv map[string]string) (protocol.PlanResult, *replayRunner) {
	t.Helper()
	r, mod := newReplay(t)
	return planJob(t, r, mod, verb, req, tables, jobEnv, goenv, Token("1.27.3", linuxAmd64)), r
}

// planJob plans the fixture with a toolchain bound.
func planJob(t *testing.T, r *replayRunner, mod, verb string, req *protocol.BuildRequest, tables string, jobEnv, goenv map[string]string, toolchain string) protocol.PlanResult {
	t.Helper()
	r.env = goenv
	p := New(Options{Runner: r, CacheProg: "${pack}/jk gocacheprog -dir /c", Installs: fakeInstalls, Exe: filepath.Join("opt", "jk", "jk")})
	ctx := context.Background()
	if _, err := p.describe(ctx, protocol.DescribeParams{JkdVersion: "1", Platform: linuxAmd64}); err != nil {
		t.Fatal(err)
	}
	mr := protocol.MemberReadParams{Root: filepath.Dir(mod), Member: "planmod", Dir: mod}
	if tables != "" {
		mr.Tables = json.RawMessage(tables)
	}
	if _, err := p.memberRead(ctx, mr); err != nil {
		t.Fatal(err)
	}
	res, err := p.plan(ctx, protocol.PlanParams{Root: filepath.Dir(mod), Verb: verb, Members: []protocol.PlanInput{{Member: "planmod", Dir: mod}}, Request: req, Platform: linuxAmd64, Env: jobEnv,
		Toolchains: []protocol.BoundToolchain{{Member: "planmod", Toolchain: toolchain, Home: "/sdk/go1.27.3"}}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func actionByID(res protocol.PlanResult, id string) *protocol.Action {
	for i := range res.Actions {
		if res.Actions[i].ID == id {
			return &res.Actions[i]
		}
	}
	return nil
}

func ids(res protocol.PlanResult) []string {
	var out []string
	for _, a := range res.Actions {
		out = append(out, a.ID)
	}
	return out
}

func keyNames(a *protocol.Action) []string {
	var out []string
	for _, k := range a.Key.Material {
		out = append(out, k.Name)
	}
	return out
}

func inputPaths(a *protocol.Action, role string) []string {
	var out []string
	for _, in := range a.Inputs {
		if in.Role == role {
			out = append(out, in.Path+in.Glob+in.Env)
		}
	}
	return out
}

func TestPlanVerbs(t *testing.T) {
	tests := []struct {
		verb string
		req  *protocol.BuildRequest
		want []string
	}{
		// The build writes the host's executables itself: no host link.
		// go vet is jk check's (go test vets what the tests compile).
		{"build", nil, []string{"planmod:go:build", "planmod:go:test"}},
		{"build", &protocol.BuildRequest{SkipTests: true}, []string{"planmod:go:build"}},
		{"build", &protocol.BuildRequest{SkipKinds: []string{"go:vet", "go:link"}}, []string{"planmod:go:build", "planmod:go:test"}},
		// go test ./... compiles every package: no go build before it.
		{"test", nil, []string{"planmod:go:test"}},
		{"run", nil, []string{"planmod:go:link:cmd/app"}},
		{"check", nil, []string{"planmod:go:vet"}},
		{"compile", nil, []string{"planmod:go:build"}},
		{"publish", nil, nil},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s %+v", tt.verb, tt.req), func(t *testing.T) {
			res, _ := planFixture(t, tt.verb, tt.req, "")
			if got := ids(res); !slices.Equal(got, tt.want) {
				t.Errorf("actions %v, want %v", got, tt.want)
			}
			for _, d := range res.Diagnostics {
				t.Errorf("diagnostic %+v", d)
			}
		})
	}
}

func TestPlanActions(t *testing.T) {
	res, r := planFixture(t, "build", nil, `{"go":{"targets":["linux/arm64","windows/amd64"],"tags":["netgo"],"vet":true}}`)
	if len(r.calls) != 2 || !slices.Equal(r.calls[0], []string{"env", "-json"}) || !slices.Equal(r.calls[1], golist.ListArgs(true)) {
		t.Errorf("go calls %v", r.calls)
	}
	tok := Token("1.27.3", linuxAmd64)

	build := actionByID(res, "planmod:go:build")
	if build == nil {
		t.Fatalf("no build in %v", ids(res))
	}
	if got := inputPaths(build, "source"); !slices.Equal(got, []string{"cmd/app/main.go", "internal/strs/strs.go", "lib/lib.go"}) {
		t.Errorf("build sources %v", got)
	}
	if got := inputPaths(build, "embed"); !slices.Equal(got, []string{"lib/greeting.txt"}) {
		t.Errorf("build embeds %v", got)
	}
	if got := inputPaths(build, "module"); !slices.Equal(got, []string{"go.mod"}) {
		t.Errorf("module inputs %v", got)
	}
	if got := inputPaths(build, "env"); !slices.Equal(got, []string{"GOAMD64"}) {
		t.Errorf("env inputs %v", got)
	}
	// go install into GOBIN: every package compiled, the executables written (not go build -o
	// <dir>/, which compiles only the main packages' closure).
	wantArgv := []string{"${toolchain}/bin/go", "install", "-json", "-buildvcs=false", "-tags=netgo", "./..."}
	if build.Run.Exec.Env["GOBIN"] != "${output:bin}" {
		t.Errorf("build env GOBIN %q", build.Run.Exec.Env["GOBIN"])
	}
	if !slices.Equal(build.Run.Exec.Argv, wantArgv) || build.Run.Exec.Stdout != "log" || build.Run.Exec.Stderr != "log" {
		t.Errorf("build exec %+v", build.Run.Exec)
	}
	if len(build.Reports) != 1 || build.Reports[0] != (protocol.Report{Output: "log", Format: FormatBuildJSON}) {
		t.Errorf("build reports %+v", build.Reports)
	}
	if e := build.Run.Exec.Env; e["GOTOOLCHAIN"] != "local" || e["GOCACHEPROG"] != "${pack}/jk gocacheprog -dir /c" {
		t.Errorf("build env %v", e)
	}
	if build.Toolchain != tok || build.Target == nil || *build.Target != linuxAmd64 || build.Key.Version != KeyVersion || !slices.Equal(keyNames(build), []string{"tags", "goenv", "goroot", "source directories"}) {
		t.Errorf("build %+v", build)
	}
	// The host's executables: the build's own output directory (go build ./... links every main
	// package anyway; a separate link did it again).
	if len(build.Outputs) != 2 || !reflect.DeepEqual(build.Outputs[1], protocol.OutputDecl{Name: "bin", Path: "go/bin/linux-amd64", Kind: "dir"}) {
		t.Errorf("build outputs %+v", build.Outputs)
	}
	if actionByID(res, "planmod:go:link:cmd/app") != nil {
		t.Errorf("a host link beside the build: %v", ids(res))
	}

	// Links: one per target; the host's id has no platform suffix.
	for _, tt := range []struct {
		id, out string
		target  protocol.Platform
		cgo     string
	}{
		{"planmod:go:link:cmd/app:linux-arm64", "go/bin/linux-arm64/app", protocol.Platform{OS: "linux", Arch: "arm64"}, "0"},
		{"planmod:go:link:cmd/app:windows-amd64", "go/bin/windows-amd64/app.exe", protocol.Platform{OS: "windows", Arch: "amd64"}, "0"},
	} {
		a := actionByID(res, tt.id)
		if a == nil {
			t.Errorf("no %s in %v", tt.id, ids(res))
			continue
		}
		if a.Target == nil || *a.Target != tt.target || a.Outputs[0].Path != tt.out || a.Outputs[0].Name != "bin" {
			t.Errorf("%s: target %+v outputs %+v", tt.id, a.Target, a.Outputs)
		}
		if e := a.Run.Exec.Env; e["GOOS"] != tt.target.OS || e["GOARCH"] != tt.target.Arch || e["CGO_ENABLED"] != tt.cgo {
			t.Errorf("%s env %v", tt.id, e)
		}
		if !slices.Contains(a.Run.Exec.Argv, "${output:bin}") || a.Run.Exec.Argv[len(a.Run.Exec.Argv)-1] != "./cmd/app" {
			t.Errorf("%s argv %q", tt.id, a.Run.Exec.Argv)
		}
		if !slices.Equal(a.Deps, []string{"planmod:go:build"}) {
			t.Errorf("%s deps %v", tt.id, a.Deps)
		}
		// The app's closure: its own file, lib, and lib's internal dependency.
		if got := inputPaths(a, "source"); !slices.Equal(got, []string{"cmd/app/main.go", "internal/strs/strs.go", "lib/lib.go"}) {
			t.Errorf("%s sources %v", tt.id, got)
		}
	}
	if a := actionByID(res, "planmod:go:link:cmd/app:linux-arm64"); !slices.Contains(inputPaths(a, "env"), "GOARM64") {
		t.Errorf("arm64 link keys on %v", inputPaths(a, "env"))
	}

	test := actionByID(res, "planmod:go:test")
	if test == nil {
		t.Fatal("no test action")
	}
	if got := inputPaths(test, "test-source"); !slices.Equal(got, []string{"lib/lib_test.go", "lib/x_test.go"}) {
		t.Errorf("test sources %v", got)
	}
	// go test ./... builds every package, the main one too.
	if got := inputPaths(test, "source"); !slices.Equal(got, []string{"cmd/app/main.go", "internal/strs/strs.go", "lib/lib.go"}) {
		t.Errorf("test closure %v", got)
	}
	// A passed test step replays without go when its key holds: the key holds every file of the
	// tree (what the go command's test log could name), as one tree input, and the job's
	// environment.
	if got := inputPaths(test, "test-data"); len(got) != 0 {
		t.Errorf("test data %v (the tree is one input)", got)
	}
	if !slices.ContainsFunc(test.Inputs, func(in protocol.Input) bool { return in.Role == "tree" && in.Tree && in.Path == "." }) {
		t.Errorf("the tree is not keyed: %+v", test.Inputs)
	}
	if test.Cacheable != nil || test.Tests == nil || test.Tests.Results != "native" || len(test.Reports) != 1 || test.Reports[0] != (protocol.Report{Output: "report", Format: FormatTestJSON}) {
		t.Errorf("test reporting %+v cacheable %v", test.Tests, test.Cacheable)
	}
	if argv := test.Run.Exec.Argv; argv[len(argv)-1] != "./..." || !slices.Contains(argv, "-json") {
		t.Errorf("test argv %q", argv)
	}
	// [go] vet = true vets in the build, after it (not beside it compiling the same packages).
	vet := actionByID(res, "planmod:go:vet")
	if vet == nil {
		t.Fatalf("vet = true planned no vet: %v", ids(res))
	}
	if got := inputPaths(vet, "test-source"); len(got) != 2 {
		t.Errorf("vet test sources %v", got)
	}
	if !slices.Equal(vet.Deps, []string{"planmod:go:build"}) {
		t.Errorf("vet deps %v", vet.Deps)
	}
	// Links (the build's, which writes executables, too) and tests key the exact toolchain (a
	// patch release relinks); vet's findings may come from any install of the level (review C6).
	for _, a := range res.Actions {
		wantSoft := a.Kind == "go:vet"
		if a.ToolchainSoft != wantSoft {
			t.Errorf("%s: toolchainSoft %v, want %v", a.ID, a.ToolchainSoft, wantSoft)
		}
	}
}

func TestPlanTestSelection(t *testing.T) {
	req := &protocol.BuildRequest{Tests: &protocol.TestSelection{Cases: []string{"TestSub/a"}}, Packs: protocol.PackSections{"go": json.RawMessage(`{"race":true,"short":true}`)}}
	res, _ := planFixture(t, "test", req, "")
	a := actionByID(res, "planmod:go:test")
	if a == nil {
		t.Fatal(ids(res))
	}
	argv := strings.Join(a.Run.Exec.Argv, " ")
	if !strings.Contains(argv, "-race -short -run ^TestSub$/^a$ ./...") {
		t.Errorf("argv %s", argv)
	}
	var names []string
	for _, k := range a.Key.Material {
		names = append(names, k.Name)
	}
	if !slices.Equal(names, []string{"goenv", "race", "short", "run"}) {
		t.Errorf("key material %v", names)
	}
	// The selection carries its whole suite under the same request: every test, the flags kept.
	w := a.Tests.Whole
	if w == nil || w.ID != a.ID || w.Tests == nil || w.Tests.Whole != nil {
		t.Fatalf("the selection's whole suite: %+v", w)
	}
	if argv := strings.Join(w.Run.Exec.Argv, " "); strings.Contains(argv, "-run") || !strings.Contains(argv, "-race -short ./...") {
		t.Errorf("whole suite argv %s", argv)
	}
	if res, _ := planFixture(t, "test", nil, ""); actionByID(res, "planmod:go:test").Tests.Whole != nil {
		t.Error("a plain run carries a whole suite")
	}
	// A container selector that names another package plans no test for lib, and a narrowed test
	// run plans no module-wide build either (go test compiles what the selected packages need).
	res, _ = planFixture(t, "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"example.com/other"}}}, "")
	if got := ids(res); len(got) != 0 {
		t.Errorf("actions %v", got)
	}
	// A directory selector picks lib by its member-relative directory.
	res, _ = planFixture(t, "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"./lib/..."}}}, "")
	if got := ids(res); !slices.Equal(got, []string{"planmod:go:test"}) {
		t.Errorf("actions %v", got)
	}
	if argv := actionByID(res, "planmod:go:test").Run.Exec.Argv; argv[len(argv)-1] != "./lib" {
		t.Errorf("narrowed test argv %q", argv)
	}
	if w := actionByID(res, "planmod:go:test").Tests.Whole; w == nil || w.Run.Exec.Argv[len(w.Run.Exec.Argv)-1] != "./..." {
		t.Errorf("narrowed test's whole suite %+v", w)
	}
}

// A plan says which of the selection's containers name no test package of a member it planned
// tests for (PlanResult.UnmatchedTests), and none when it planned no tests.
func TestPlanUnmatchedTests(t *testing.T) {
	for _, c := range []struct {
		name, verb string
		req        protocol.BuildRequest
		want       []string
	}{
		{"another package", "test", protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"example.com/other"}}}, []string{"example.com/other"}},
		{"a directory with tests", "test", protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"./lib/..."}}}, nil},
		{"one of two", "test", protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"./lib/...", "./nope", "example.com/other"}}},
			[]string{"./nope", "example.com/other"}},
		{"cases alone", "test", protocol.BuildRequest{Tests: &protocol.TestSelection{Cases: []string{"TestNope"}}}, nil},
		{"a build that skips tests", "build", protocol.BuildRequest{SkipTests: true, Tests: &protocol.TestSelection{Containers: []string{"example.com/other"}}}, nil},
		{"a verb without tests", "compile", protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"example.com/other"}}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := c.req
			res, _ := planFixture(t, c.verb, &req, "")
			if !slices.Equal(res.UnmatchedTests, c.want) {
				t.Errorf("unmatched %v, want %v", res.UnmatchedTests, c.want)
			}
		})
	}
}

func TestRunPattern(t *testing.T) {
	tests := map[string]string{
		"TestA":           "^TestA$",
		"TestA/sub":       "^TestA$/^sub$",
		"TestA,TestB":     "^(TestA|TestB)$",
		"TestA/x,TestB/y": "^(TestA|TestB)$",
		"Test.Dots(1)":    `^Test\.Dots\(1\)$`,
	}
	for in, want := range tests {
		if got := runPattern(strings.Split(in, ",")); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestPlanUnboundToolchainAndReports(t *testing.T) {
	r, mod := newReplay(t)
	p := New(Options{Runner: r, Installs: fakeInstalls})
	res, err := p.plan(context.Background(), protocol.PlanParams{Verb: "build", Members: []protocol.PlanInput{{Member: "planmod", Dir: mod}}, Platform: linuxAmd64})
	if err != nil {
		t.Fatal(err)
	}
	test := actionByID(res, "planmod:go:test")
	if test == nil || test.Tests == nil || test.Tests.Results != "native" || len(test.Reports) != 1 || test.Reports[0].Format != FormatTestJSON ||
		test.Run.Exec.Argv[0] != "${toolchain}/bin/go" || test.Run.Exec.Stdout != "report" {
		t.Errorf("test action %+v", test)
	}
	if _, ok := test.Run.Exec.Env["GOCACHEPROG"]; ok {
		t.Errorf("GOCACHEPROG set without a CacheProg: %v", test.Run.Exec.Env)
	}
	if test.Toolchain != Token("1.27.3", linuxAmd64) {
		t.Errorf("unbound member planned with %s", test.Toolchain)
	}
}

func TestPlanNoToolchain(t *testing.T) {
	r, mod := newReplay(t)
	p := New(Options{Runner: r, Installs: func() []protocol.Install { return nil }})
	res, err := p.plan(context.Background(), protocol.PlanParams{Verb: "build", Members: []protocol.PlanInput{{Member: "planmod", Dir: mod}}, Platform: linuxAmd64})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 0 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != "go:toolchain" {
		t.Errorf("%+v", res)
	}
}

// A toolchain older than Floor is refused before go runs: an unbound member never takes an old
// install, and a bound one gets a diagnostic that names what the harness needs.
func TestPlanBelowFloor(t *testing.T) {
	old := protocol.Install{Home: "/sdk/go1.23.12", Toolchain: Token("1.23.12", linuxAmd64), Version: "1.23.12"}
	r, mod := newReplay(t)
	p := New(Options{Runner: r, Installs: func() []protocol.Install { return []protocol.Install{old} }})
	res, err := p.plan(context.Background(), protocol.PlanParams{Verb: "build", Members: []protocol.PlanInput{{Member: "planmod", Dir: mod}}, Platform: linuxAmd64})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 0 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != "go:toolchain" {
		t.Errorf("unbound with only an old install: %+v", res)
	}
	r, mod = newReplay(t)
	p = New(Options{Runner: r, Installs: fakeInstalls})
	res, err = p.plan(context.Background(), protocol.PlanParams{Verb: "build", Members: []protocol.PlanInput{{Member: "planmod", Dir: mod}}, Platform: linuxAmd64,
		Toolchains: []protocol.BoundToolchain{{Member: "planmod", Toolchain: old.Toolchain, Home: old.Home}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 0 || len(res.Diagnostics) != 1 || !strings.Contains(res.Diagnostics[0].Message, "needs Go 1.24 or newer") {
		t.Errorf("bound to Go 1.23.12: %+v", res)
	}
	if len(r.calls) != 0 {
		t.Errorf("go ran for a toolchain below the floor: %v", r.calls)
	}
}

// A real go list over a module made in a temporary directory: the plan the pack makes from the
// real go command matches the one from the recording.
func TestPlanRealGoList(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	dir := t.TempDir()
	copyTree(t, "testdata/planmod", filepath.Join(dir, "real", "m"))
	// The member is reached through a symbolic link, as every path under macOS's /var/tmp and
	// /tmp is (/private/var/tmp): go list must report the directories under the name it was given.
	mod := filepath.Join(dir, "m")
	if err := os.Symlink(filepath.Join(dir, "real", "m"), mod); err != nil {
		mod = filepath.Join(dir, "real", "m")
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	home := filepath.Dir(filepath.Dir(goBin))
	if r, err := filepath.EvalSymlinks(goBin); err == nil {
		home = filepath.Dir(filepath.Dir(r))
	}
	inst, ok := InspectHome(home)
	if !ok {
		t.Skipf("cannot identify %s", home)
	}
	p := New(Options{Installs: func() []protocol.Install { return []protocol.Install{inst} }})
	res, err := p.plan(context.Background(), protocol.PlanParams{Verb: "build", Members: []protocol.PlanInput{{Member: "m", Dir: mod}},
		Platform: protocol.Platform{OS: inst.Platform.OS, Arch: inst.Platform.Arch}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"m:go:build", "m:go:test"}
	if got := ids(res); !slices.Equal(got, want) {
		t.Fatalf("actions %v, want %v (diagnostics %+v)", got, want, res.Diagnostics)
	}
	if got := inputPaths(actionByID(res, "m:go:test"), "source"); !slices.Equal(got, []string{"cmd/app/main.go", "internal/strs/strs.go", "lib/lib.go"}) {
		t.Errorf("test closure %v", got)
	}
}

// GOOS and GOARCH of the caller's shell aim the build, as go build has it: the link is of that
// platform and named so, and a verb that would run what is built says why it cannot.
func TestPlanAimsAsGoBuildDoes(t *testing.T) {
	windows := map[string]string{"GOOS": "windows"}
	for _, c := range []struct {
		name, verb string
		job, goenv map[string]string
		req        string
		severity   protocol.Severity // of the diagnostic; "" for none
		says       []string
		links      string // the platform of the program's link, "" for no plan
	}{
		{name: "this machine's", verb: "build", links: "linux/amd64"},
		{name: "another system's, tests skipped", verb: "build", job: windows, goenv: windows, req: `{"skipTests":true}`, severity: protocol.SeverityNotice,
			says: []string{"built for windows/amd64, not this machine's linux/amd64: GOOS=windows in the environment"}, links: "windows/amd64"},
		{name: "another system's, with tests", verb: "build", job: windows, goenv: windows, severity: protocol.SeverityError,
			says: []string{"the tests cannot run on this machine (linux/amd64)", "GOOS=windows in the environment", `[go] targets = ["windows/amd64"]`, "jk build -S"}},
		{name: "jk test", verb: "test", job: windows, goenv: windows, severity: protocol.SeverityError, says: []string{"the tests cannot run"}},
		{name: "jk run", verb: "run", job: windows, goenv: windows, severity: protocol.SeverityError, says: []string{"the program cannot run", "has it built for windows/amd64"}},
		{name: "another architecture's tests may run", verb: "build", job: map[string]string{"GOARCH": "386"}, goenv: map[string]string{"GOARCH": "386"}, severity: protocol.SeverityNotice,
			says: []string{"built for linux/386", "GOARCH=386 in the environment"}, links: "linux/386"},
		{name: "go env -w", verb: "build", goenv: map[string]string{"GOARCH": "386", "GOENV": "/cfg/go/env"}, severity: protocol.SeverityNotice,
			says: []string{"GOARCH=386 in /cfg/go/env"}, links: "linux/386"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var req *protocol.BuildRequest
			if c.req != "" {
				req = new(protocol.BuildRequest)
				if err := json.Unmarshal([]byte(c.req), req); err != nil {
					t.Fatal(err)
				}
			}
			res, _ := planFixtureEnv(t, c.verb, req, "", c.job, c.goenv)
			var said []protocol.Diagnostic
			for _, d := range res.Diagnostics {
				if d.Code == codeTarget {
					said = append(said, d)
				}
			}
			if c.severity == "" && len(said) > 0 || c.severity != "" && (len(said) != 1 || said[0].Severity != c.severity) {
				t.Fatalf("diagnostics %+v, want one %q", res.Diagnostics, c.severity)
			}
			for _, w := range c.says {
				if !strings.Contains(said[0].Message, w) {
					t.Errorf("%q lacks %q", said[0].Message, w)
				}
			}
			if c.links == "" {
				if len(res.Actions) > 0 {
					t.Errorf("planned %v", ids(res))
				}
				return
			}
			goos, goarch, _ := strings.Cut(c.links, "/")
			links := 0
			for _, a := range res.Actions {
				if a.Kind != "go:link" {
					if a.Kind == "go:build" && c.links == "linux/amd64" { // it writes this machine's program itself
						links++
					}
					continue
				}
				links++
				if env := a.Run.Exec.Env; env["GOOS"] != goos || env["GOARCH"] != goarch {
					t.Errorf("%s links for %s/%s, want %s", a.ID, env["GOOS"], env["GOARCH"], c.links)
				}
			}
			if links == 0 {
				t.Errorf("no link in %v", ids(res))
			}
		})
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if fi.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMatchesDir(t *testing.T) {
	tests := []struct {
		rel  string
		sels []string
		want bool
	}{
		{"internal/cas", []string{"./internal/cas"}, true},
		{"internal/cas", []string{"./internal/cas/..."}, true},
		{"internal/cas/sub", []string{"./internal/cas/..."}, true},
		{"internal/castle", []string{"./internal/cas/..."}, false},
		{"internal/cas", []string{"internal/cas"}, false},
		{"lib", []string{"./internal/..."}, false},
	}
	for _, tt := range tests {
		if got := matchesDir(tt.rel, tt.sels); got != tt.want {
			t.Errorf("matchesDir(%q, %q) = %v, want %v", tt.rel, tt.sels, got, tt.want)
		}
	}
}

// The key holds the effective go environment, which go env -json resolves in the job's environment:
// a go env -w setting or a compiler found on PATH changes it as an exported variable does, the
// values reach the go process explicitly, and GOGCCFLAGS (a fresh temporary directory on every
// call) does not move it. go list runs in the job's environment (review C7, C3).
func TestPlanKeysTheEffectiveGoEnv(t *testing.T) {
	keyOf := func(res protocol.PlanResult, id string) (string, map[string]string) {
		t.Helper()
		a := actionByID(res, id)
		if a == nil {
			t.Fatalf("no %s in %v", id, ids(res))
		}
		for _, k := range a.Key.Material {
			if k.Name == "goenv" {
				return k.Digest, a.Run.Exec.Env
			}
		}
		t.Fatalf("%s keys no go env: %+v", id, a.Key.Material)
		return "", nil
	}
	const link = "planmod:go:build" // it links the host's executables
	base, _ := planFixtureEnv(t, "build", nil, "", nil, nil)
	again, _ := planFixtureEnv(t, "build", nil, "", nil, nil)
	cgo, _ := planFixtureEnv(t, "build", nil, "", nil, map[string]string{"CGO_ENABLED": "1", "CC": "/nonexistent/cc"})
	k0, _ := keyOf(base, link)
	k1, _ := keyOf(again, link)
	k2, env := keyOf(cgo, link)
	if k0 != k1 {
		t.Errorf("GOGCCFLAGS moved the key: %s, %s", k0, k1)
	}
	if k0 == k2 {
		t.Errorf("cgo on (a go env -w setting or a C compiler on PATH) kept the link key %s", k0)
	}
	if env["CGO_ENABLED"] != "1" || env["CC"] != "/nonexistent/cc" {
		t.Errorf("the link is not handed the effective values: %v", env)
	}
	if _, ok := env["GOGCCFLAGS"]; ok {
		t.Errorf("GOGCCFLAGS handed to the process: %v", env)
	}
	if a := actionByID(cgo, link); !slices.Contains(inputPaths(a, "env"), "CPATH") {
		t.Errorf("with cgo on, the C compiler's environment is not keyed: %v", inputPaths(a, "env"))
	}

	_, r := planFixtureEnv(t, "build", nil, "", map[string]string{"GOFLAGS": "-tags=foo", "PATH": "/usr/bin"}, nil)
	for i, args := range r.calls {
		if !slices.Contains(r.envs[i], "GOFLAGS=-tags=foo") {
			t.Errorf("go %v ran without the job's GOFLAGS: %v", args, r.envs[i])
		}
	}
}

// go test has the environment the user gives it, and not what jk works out for its key and its builds: a
// test sees no CGO_ENABLED, CC or GOARCH nobody set. What a project or the job asks of the run is there,
// and GOTOOLCHAIN only where go would leave the bound toolchain.
func TestGoTestHasTheUsersEnvironment(t *testing.T) {
	envFile := func(text string) map[string]string {
		f := filepath.Join(t.TempDir(), "env")
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"GOENV": f}
	}
	work := filepath.Join(t.TempDir(), "go.work")
	if err := os.WriteFile(work, []byte("go 1.99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, tables  string
		jobEnv, goenv map[string]string
		want          []string // beside GOCACHEPROG, which the fixture's pack asks for
	}{
		{"nothing set", "", nil, map[string]string{"CGO_ENABLED": "1", "CC": "/nonexistent/cc"}, nil},
		{"the user's own reach it from the job", "", map[string]string{"GOFLAGS": "-tags=x", "GOTOOLCHAIN": "auto"}, map[string]string{"GOFLAGS": "-tags=x"}, nil},
		{"[go] cgo", `{"go":{"cgo":false}}`, nil, nil, []string{"CGO_ENABLED=0"}},
		{"a toolchain named in the environment", "", map[string]string{"GOTOOLCHAIN": "go1.22.1+auto"}, nil, []string{"GOTOOLCHAIN=local"}},
		{"the one bound", "", map[string]string{"GOTOOLCHAIN": "go1.27.3"}, nil, nil},
		{"a toolchain named with go env -w", "", nil, envFile("GOFLAGS=-v\nGOTOOLCHAIN=go1.22.1\n"), []string{"GOTOOLCHAIN=local"}},
		{"local, whatever the files ask", "", nil, map[string]string{"GOWORK": work, "GOENV": envFile("GOTOOLCHAIN=local\n")["GOENV"]}, nil},
		{"a go.work that asks for a newer one", "", nil, map[string]string{"GOWORK": work}, []string{"GOTOOLCHAIN=local"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _ := planFixtureEnv(t, "test", nil, c.tables, c.jobEnv, c.goenv)
			a := actionByID(res, "planmod:go:test")
			if a == nil {
				t.Fatalf("no tests in %v", ids(res))
			}
			var got []string
			for _, kv := range environ(a.Run.Exec.Env) {
				if !strings.HasPrefix(kv, "GOCACHEPROG=") {
					got = append(got, kv)
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("go test is given %v, want %v", got, c.want)
			}
			if fresh := a.Tests.FreshEnv; len(fresh) != 1 || fresh[testwatch.FreshEnv] == "" {
				t.Errorf("a fresh run is asked for with %v", fresh)
			}
		})
	}
	// An env input's value is the job's and goes over the step's own: what jk sets, and the bound
	// toolchain's GOROOT, are none.
	job := map[string]string{"GOROOT": "/another/go", "CGO_ENABLED": "1", "GOTOOLCHAIN": "go1.22.1", "GOPROXY": "https://proxy.invalid", "A_TEST_READS": "x"}
	set, _ := planFixtureEnv(t, "test", nil, `{"go":{"cgo":false}}`, job, nil)
	var from []string
	for _, in := range actionByID(set, "planmod:go:test").Inputs {
		if _, ok := job[in.Env]; ok {
			from = append(from, in.Env)
		}
	}
	if want := []string{"A_TEST_READS", "GOPROXY"}; !slices.Equal(from, want) {
		t.Errorf("the job's own values given to go test: %v, want %v", from, want)
	}
	res, _ := planFixtureEnv(t, "test", nil, "", nil, map[string]string{"GOFLAGS": "-count=3"})
	if fresh := actionByID(res, "planmod:go:test").Tests.FreshEnv; len(fresh) != 0 {
		t.Errorf("the caller's -count in GOFLAGS is overridden: %v", fresh)
	}
}

// The host and a container that share a cache may each have a C compiler of their own under one
// path: what one built with cgo is not the other's result.
func TestAnotherCompilerUnderThePathIsAnotherKey(t *testing.T) {
	cc := filepath.Join(t.TempDir(), "cc")
	key := func(compiler string) string {
		if err := os.WriteFile(cc, []byte(compiler), 0o755); err != nil {
			t.Fatal(err)
		}
		res, _ := planFixtureEnv(t, "build", nil, "", nil, map[string]string{"CGO_ENABLED": "1", "CC": cc})
		a := actionByID(res, "planmod:go:build")
		if a == nil {
			t.Fatalf("no link in %v", ids(res))
		}
		for _, m := range a.Key.Material {
			if m.Name == "cc" {
				return *m.Value
			}
		}
		t.Fatalf("the C compiler is not keyed: %+v", a.Key.Material)
		return ""
	}
	if host, container := key("the host's"), key("the container's own"); host == container {
		t.Errorf("one key for two compilers: %s", host)
	}
}

// The key item that holds the effective go environment names the variables of the job's it took a
// value from: not a setting go env -w or a default gives, one that keys nothing, or an empty one.
func TestTheGoEnvItemNamesTheJobsVariables(t *testing.T) {
	res, _ := planFixtureEnv(t, "build", nil, "", map[string]string{"GOFLAGS": "-tags=foo", "CC": "/nonexistent/cc", "GOAMD64": "", "GOPROXY": "off", "PATH": "/usr/bin"},
		map[string]string{"GOFLAGS": "-tags=foo", "CGO_ENABLED": "1", "CC": "/nonexistent/cc"})
	a := actionByID(res, "planmod:go:build")
	if a == nil {
		t.Fatalf("no link in %v", ids(res))
	}
	for _, k := range a.Key.Material {
		if k.Name == "goenv" && !slices.Equal(k.Env, []string{"CC", "GOFLAGS"}) {
			t.Errorf("goenv names %v, want CC and GOFLAGS", k.Env)
		}
	}
}

// Files of a local replace outside the member are digested once while their stamps hold, and
// again when one moves (review P2).
func TestTreeDigestRemembersByStamp(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "r.go")
	if err := os.WriteFile(f, []byte("package r // 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := treeDigest(dir, []string{f})
	if err := os.WriteFile(f, []byte("package r // 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := treeDigest(dir, []string{f}); a == b {
		t.Fatal("an edit kept the digest")
	}
	if c, d := treeDigest(dir, []string{f}), treeDigest(dir, []string{f}); c != d {
		t.Fatal("an unchanged tree changed digest")
	}
}

// A plan lists test variants (go list -test) only when it runs tests or go vet: jk build -S lists
// as go build ./... loads, so a cold module cache does not fetch the modules only tests import
// (helm: 169 modules against 163, 1.8 s on a cold cache).
func TestPlanListsTestsOnlyWhenItTests(t *testing.T) {
	tests := []struct {
		verb  string
		req   *protocol.BuildRequest
		vet   string
		tests bool
	}{
		{"build", &protocol.BuildRequest{SkipTests: true}, "", false},
		{"build", nil, "", true},
		{"build", &protocol.BuildRequest{SkipTests: true}, `{"go":{"vet":true}}`, true},
		{"compile", nil, "", false},
		{"package", nil, "", false},
		{"run", nil, "", false},
		{"test", nil, "", true},
		{"check", nil, "", true},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s %+v %s", tt.verb, tt.req, tt.vet), func(t *testing.T) {
			_, r := planFixture(t, tt.verb, tt.req, tt.vet)
			if len(r.calls) != 2 || !slices.Equal(r.calls[1], golist.ListArgs(tt.tests)) {
				t.Errorf("go calls %v, want the list with tests=%v", r.calls, tt.tests)
			}
		})
	}
}

// With the real go command and no module source at all: a module only a test imports is never
// needed by a build's plan (offline, an empty module cache), and the test's plan says it is missing.
func TestPlanBuildNeedsNoTestOnlyModule(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	mod := filepath.Join(t.TempDir(), "m")
	files := map[string]string{
		"go.mod":          "module example.com/m\n\ngo 1.24\n\nrequire example.com/testonly v1.0.0\n",
		"lib/lib.go":      "package lib\n\nfunc F() int { return 1 }\n",
		"lib/lib_test.go": "package lib\n\nimport (\n\t\"testing\"\n\n\t\"example.com/testonly\"\n)\n\nfunc TestF(t *testing.T) { testonly.X() }\n",
	}
	for f, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(mod, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mod, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOMODCACHE", filepath.Join(t.TempDir(), "modcache"))
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	for _, tests := range []bool{false, true} {
		pkgs, err := golist.List(context.Background(), golist.ExecRunner{}, goBin, mod, golist.GoEnv(true), tests)
		if err != nil {
			t.Fatal(err)
		}
		missing := false
		for _, pk := range pkgs {
			if pk.Error != nil && strings.Contains(pk.Error.Err, "testonly") || strings.Contains(pk.ImportPath, "testonly") {
				missing = true
			}
		}
		if missing != tests {
			t.Errorf("tests=%v: the test-only module named %v", tests, missing)
		}
	}
}

// TestTestStepReplays: the test step may be kept and replayed by jk when its key holds. The key
// holds the job's whole environment (a test may read any variable, and go's test cache checks
// every one it read), a shell's session variables too, but PWD (go sets it for each test binary);
// and the tree; -count, go test's own "run them again", is never replayed, given to the step or in
// GOFLAGS.
func TestTestStepReplays(t *testing.T) {
	env := map[string]string{"HELM_DEBUG": "1", "PATH": "/usr/bin", "PWD": "/somewhere", "SHLVL": "3", "SSH_AUTH_SOCK": "/run/agent"}
	res, _ := planFixtureEnv(t, "test", nil, "", env, nil)
	a := actionByID(res, "planmod:go:test")
	if a == nil {
		t.Fatal("no test action")
	}
	if a.Cacheable != nil && !*a.Cacheable {
		t.Fatal("the test step is not replayable")
	}
	vars := inputPaths(a, "env")
	for _, n := range []string{"HELM_DEBUG", "PATH", "SHLVL", "SSH_AUTH_SOCK"} {
		if !slices.Contains(vars, n) {
			t.Errorf("%s not keyed: %v", n, vars)
		}
	}
	if slices.Contains(vars, "PWD") {
		t.Errorf("PWD keyed: %v", vars)
	}
	// The member's module root, where go checks what a test read, is keyed whole, as a tree input
	// digested when the step is about to run (internal/treekey; any file of it, one no package
	// compiles too: a test may read it).
	if !slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Role == "tree" && in.Tree && in.Path == "." && in.Base == "" }) {
		t.Fatalf("the module root is not keyed: %+v", a.Inputs)
	}
	res, _ = planFixture(t, "test", &protocol.BuildRequest{Packs: map[string]json.RawMessage{PackName: json.RawMessage(`{"testFlags":["-count=1"]}`)}}, "")
	if a := actionByID(res, "planmod:go:test"); a == nil || a.Cacheable == nil || *a.Cacheable {
		t.Errorf("-count=1 replays: %+v", a)
	}
	// GOFLAGS: go applies it to the go test it runs, so a -count there is the same "run them".
	for flags, replays := range map[string]bool{"-count=1": false, "-mod=mod -count=1": false, "-shuffle=on": false, "-mod=mod -modcacherw": true} {
		res, _ = planFixtureEnv(t, "test", nil, "", nil, map[string]string{"GOFLAGS": flags})
		a := actionByID(res, "planmod:go:test")
		if got := a != nil && (a.Cacheable == nil || *a.Cacheable); got != replays {
			t.Errorf("GOFLAGS=%s: replayable %v, want %v", flags, got, replays)
		}
	}
}

// TestTestStepRerun: jk test --rerun and -F plan the plain step, under its key and kept as its
// result; when jkd asks the tests to run (those, or a key gone red), the step's FreshEnv has jk
// gotest give go -count=1, so it does not answer them from its own test cache, and a -count of the
// caller's wins. The caller's own -count is go's "run them again" and is never kept.
func TestTestStepRerun(t *testing.T) {
	for _, c := range []struct {
		name string
		req  *protocol.BuildRequest
		kept bool
	}{
		{"plain", nil, true},
		{"--rerun", &protocol.BuildRequest{RerunTests: true}, true},
		{"-F", &protocol.BuildRequest{Force: true}, true},
		{"--rerun with its own -count", &protocol.BuildRequest{RerunTests: true, Packs: map[string]json.RawMessage{PackName: json.RawMessage(`{"testFlags":["-count=3"]}`)}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _ := planFixture(t, "test", c.req, "")
			a := actionByID(res, "planmod:go:test")
			if a == nil {
				t.Fatal("no test action")
			}
			if argv := a.Run.Exec.Argv; slices.Contains(argv, "-count=1") {
				t.Errorf("argv %q: -count=1 is jkd's to add", argv)
			}
			if a.Tests == nil || a.Tests.FreshEnv[testwatch.FreshEnv] == "" {
				t.Errorf("fresh env %+v: want %s", a.Tests, testwatch.FreshEnv)
			}
			if slices.ContainsFunc(a.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "count" }) {
				t.Errorf("count keyed: %+v", a.Key.Material)
			}
			if kept := a.Cacheable == nil || *a.Cacheable; kept != c.kept {
				t.Errorf("replayable %v, want %v", kept, c.kept)
			}
		})
	}
}

// TestTestStepWatch: the test step runs go test under jk gotest, which bounds a hung test from
// what the packages took before (${testTimes}); go test's own arguments are the caller's, with no
// -timeout added, so its cache keys a package's result as a plain run's. A -timeout the request
// or GOFLAGS gives is the caller's bound: jk gotest then cuts nothing, and only keeps the report
// portable.
func TestTestStepWatch(t *testing.T) {
	watch := []string{filepath.Join("${pack}", "jk"), "gotest", "-times", "${testTimes}"}
	unwatched := []string{filepath.Join("${pack}", "jk"), "gotest", "-unwatched"}
	for _, c := range []struct {
		name     string
		req      *protocol.BuildRequest
		goflags  string
		watched  bool
		timeouts int // in go test's argv
	}{
		{"jk's watch", nil, "", true, 0},
		{"the request's -timeout", &protocol.BuildRequest{Packs: map[string]json.RawMessage{PackName: json.RawMessage(`{"testFlags":["-timeout","30m"]}`)}}, "", false, 1},
		{"GOFLAGS' -test.timeout", nil, "-mod=mod -test.timeout=30m", false, 0},
		{"GOFLAGS without one", nil, "-mod=mod", true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var env map[string]string
			if c.goflags != "" {
				env = map[string]string{"GOFLAGS": c.goflags}
			}
			res, _ := planFixtureEnv(t, "test", c.req, "", nil, env)
			a := actionByID(res, "planmod:go:test")
			if a == nil {
				t.Fatal(ids(res))
			}
			argv := a.Run.Exec.Argv
			if got := slices.Equal(argv[:min(len(watch), len(argv))], watch); got != c.watched {
				t.Errorf("argv %q: watched %v, want %v", argv, got, c.watched)
			}
			if !c.watched && !slices.Equal(argv[:min(len(unwatched), len(argv))], unwatched) {
				t.Errorf("argv %q: want jk gotest without its watch", argv)
			}
			end := slices.Index(argv, "--")
			if end < 0 || !slices.Contains(argv[:end], "-goroot") || !slices.Contains(argv[:end], "-modcache") {
				t.Fatalf("argv %q", argv)
			}
			argv = argv[end+1:]
			if argv[0] != "${toolchain}/bin/go" || argv[1] != "test" || argv[2] != "-json" {
				t.Errorf("go test argv %q", argv)
			}
			timeouts := 0
			for _, s := range argv {
				if strings.Contains(s, "timeout") {
					timeouts++
				}
			}
			if timeouts != c.timeouts {
				t.Errorf("go test argv %q: %d -timeout flags, want %d (the caller's alone)", argv, timeouts, c.timeouts)
			}
			for _, k := range a.Key.Material {
				if strings.Contains(k.Name+fmt.Sprint(k.Value), "testTimes") {
					t.Errorf("the history is keyed: %+v", k)
				}
			}
		})
	}
	for f, want := range map[string]bool{"-timeout=5m": true, "-test.timeout=1s": true, "--timeout=1m": true, "-run=X": false, "-args": false} {
		if boundsTimeout([]string{f}) != want {
			t.Errorf("boundsTimeout(%s) != %v", f, want)
		}
	}
	if boundsTimeout([]string{"-args", "-timeout=1m"}) {
		t.Error("a -timeout after -args is the test's own argument")
	}
}

// TestTestFlagsCacheable: the flags whose runs jk may replay are the ones go answers "(cached)"
// for and whose effects a replay of the report gives back, and build flags; anything else (an
// unknown flag, an argument, -args) runs the tests through go.
func TestTestFlagsCacheable(t *testing.T) {
	for _, f := range [][]string{nil, {"-v"}, {"-run=X", "-timeout=5m"}, {"-run", "X", "-short"}, {"-short", "-failfast"},
		{"-cpu=1,2"}, {"-test.v=test2json"}, {"-race", "-tags", "a,b"}, {"-mod=mod", "-modcacherw", "-buildvcs=false"}, {"-skip", "TestY", "-v"}} {
		if !testFlagsCacheable(f) {
			t.Errorf("%v: not replayable", f)
		}
	}
	for _, f := range [][]string{{"-count=1"}, {"-test.count=2"}, {"-run", "X", "-count=1"}, {"-coverprofile=c.out"}, {"-coverpkg=./..."},
		{"-cover"}, {"-outputdir=/x"}, {"-bench=."}, {"-cpuprofile=p"}, {"-exec=xprog"}, {"-args", "-x"}, {"-shuffle=on"},
		{"-paniconexit0"}, {"./..."}, {"-v", "extra"}, {"--"}} {
		if testFlagsCacheable(f) {
			t.Errorf("%v: replayable", f)
		}
	}
}

// TestNotPassedWhole: a run is kept for jk's replay when every package passed, whether go ran its
// tests or answered them from its own cache, or has no test files; a failure, or a package whose
// end the stream does not show, keeps it out.
func TestNotPassedWhole(t *testing.T) {
	ev := func(action, pkg, out string) string {
		b, _ := json.Marshal(map[string]string{"Action": action, "Package": pkg, "Output": out})
		return string(b) + "\n"
	}
	cached := ev("start", "m/a", "") + ev("output", "m/a", "PASS\n") + ev("output", "m/a", "ok  \tm/a\t(cached)\n") + ev("pass", "m/a", "")
	noTests := ev("start", "m/b", "") + ev("output", "m/b", "?   \tm/b\t[no test files]\n") + ev("skip", "m/b", "")
	ran := ev("start", "m/c", "") + ev("output", "m/c", "ok  \tm/c\t0.002s\n") + ev("pass", "m/c", "")
	failed := ev("start", "m/d", "") + ev("output", "m/d", "FAIL\tm/d\t0.002s\n") + ev("fail", "m/d", "")
	cachedFilter := ev("start", "m/e", "") + ev("output", "m/e", "ok  \tm/e\t(cached) [no tests to run]\n") + ev("pass", "m/e", "")
	testFailed := ev("start", "m/g", "") + `{"Action":"fail","Package":"m/g","Test":"TestX"}` + "\n" + ev("fail", "m/g", "")
	for name, data := range map[string]string{
		"all cached": cached + noTests + cachedFilter + "go: downloading x\n",
		"go ran one": cached + ran,
		"go ran all": ran + noTests,
	} {
		if why := notPassedWhole([]byte(data)); why != "" {
			t.Errorf("%s: not kept: %q", name, why)
		}
	}
	for name, data := range map[string]string{
		"failed":      cached + failed,
		"test failed": ran + testFailed,
		"no end":      ev("start", "m/f", "") + ev("output", "m/f", "ok  \tm/f\t(cached)\n"),
	} {
		if notPassedWhole([]byte(data)) == "" {
			t.Errorf("%s: kept", name)
		}
	}
}
