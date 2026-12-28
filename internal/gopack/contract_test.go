package gopack

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

// wire records every line written in each direction.
type wire struct {
	mu    sync.Mutex
	lines []wireLine
}

type wireLine struct {
	from protocol.Party
	raw  []byte
}

type tap struct {
	w    *wire
	from protocol.Party
	dst  io.Writer
	buf  []byte
	lock sync.Mutex
}

func (t *tap) Write(p []byte) (int, error) {
	t.lock.Lock()
	t.buf = append(t.buf, p...)
	for {
		i := slices.Index(t.buf, '\n')
		if i < 0 {
			break
		}
		line := append([]byte(nil), t.buf[:i]...)
		t.buf = t.buf[i+1:]
		t.w.mu.Lock()
		t.w.lines = append(t.w.lines, wireLine{from: t.from, raw: line})
		t.w.mu.Unlock()
	}
	t.lock.Unlock()
	return t.dst.Write(p)
}

// pipeRWC is one end of an in-memory connection.
type pipeRWC struct {
	io.Reader
	io.Writer
	closers []io.Closer
}

func (p *pipeRWC) Close() error {
	for _, c := range p.closers {
		c.Close()
	}
	return nil
}

// validateWire checks every recorded message: the envelope, the sender, and params and results
// against the method's schemas.
func validateWire(t *testing.T, w *wire) map[string]int {
	t.Helper()
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	pending := map[string]protocol.Method{} // request id -> method
	seen := map[string]int{}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.lines {
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(l.raw, &env); err != nil {
			t.Errorf("not JSON: %s", l.raw)
			continue
		}
		switch {
		case env.Method != "":
			m, ok := protocol.Lookup(protocol.ContractPack, env.Method)
			if !ok {
				t.Errorf("unknown pack method %s", env.Method)
				continue
			}
			if !m.SentBy(l.from) {
				t.Errorf("%s sent %s", l.from, env.Method)
			}
			ref := "envelope.schema.json#/$defs/Request"
			if env.ID == nil {
				ref = "envelope.schema.json#/$defs/Notification"
			}
			if err := v.ValidateJSON(ref, l.raw); err != nil {
				t.Errorf("%s envelope: %v", env.Method, err)
			}
			params := env.Params
			if params == nil {
				params = []byte("{}")
			}
			if err := v.ValidateJSON(m.Params, params); err != nil {
				t.Errorf("%s params: %v\n%s", env.Method, err, params)
			}
			if env.ID != nil {
				pending[string(env.ID)] = m
			}
			seen[env.Method]++
		default:
			if err := v.ValidateJSON("envelope.schema.json#/$defs/Response", l.raw); err != nil {
				t.Errorf("response envelope: %v\n%s", err, l.raw)
			}
			m, ok := pending[string(env.ID)]
			if !ok {
				t.Errorf("response to unknown id %s", env.ID)
				continue
			}
			delete(pending, string(env.ID))
			if env.Error != nil {
				t.Errorf("%s answered an error: %s", m.Name, env.Error)
				continue
			}
			if err := v.ValidateJSON(m.Result, env.Result); err != nil {
				t.Errorf("%s result: %v\n%.2000s", m.Name, err, env.Result)
			}
			seen[m.Name+" result"]++
		}
	}
	if len(pending) > 0 {
		t.Errorf("unanswered requests: %v", pending)
	}
	return seen
}

// connect starts the pack on an in-memory pipe and returns jkd's side of the connection.
func connect(t *testing.T, p *Pack) (*rpc.Conn, *wire, <-chan error) {
	t.Helper()
	w := &wire{}
	jkdToPackR, jkdToPackW := io.Pipe()
	packToJkdR, packToJkdW := io.Pipe()
	packEnd := &pipeRWC{Reader: jkdToPackR, Writer: &tap{w: w, from: protocol.PartyPack, dst: packToJkdW}, closers: []io.Closer{jkdToPackR, packToJkdW}}
	done := make(chan error, 1)
	go func() { done <- p.Serve(context.Background(), packEnd) }()
	jkd := rpc.NewConn(packToJkdR, &tap{w: w, from: protocol.PartyJkd, dst: jkdToPackW}, rpc.Options{Closer: multiCloser{packToJkdR, jkdToPackW}})
	t.Cleanup(func() { jkd.Close() })
	return jkd, w, done
}

type multiCloser []io.Closer

func (m multiCloser) Close() error {
	for _, c := range m {
		c.Close()
	}
	return nil
}

func call[R any](t *testing.T, c *rpc.Conn, method string, params any) R {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := rpc.CallResult[R](ctx, c, method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return r
}

// TestContract drives the pack as jkd would (describe, toolchain, member/read, plan/actions,
// then running the planned exec actions, test/collect, graph/extract, shutdown) against the real
// go command over a module made in a temporary directory, and validates every message on the
// wire against the protocol schemas.
func TestContract(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	if r, err := filepath.EvalSymlinks(goBin); err == nil {
		goBin = r
	}
	ws := t.TempDir()
	mod := filepath.Join(ws, "svc")
	copyTree(t, "testdata/planmod", mod)
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")

	index := loadIndex(t)
	p := New(Options{Version: "9.9.9", Index: index})
	jkd, w, done := connect(t, p)
	host := protocol.Platform{OS: runtimeOS(), Arch: runtimeArch()}

	desc := call[protocol.Descriptor](t, jkd, "pack/describe", protocol.DescribeParams{Contract: protocol.ContractVersion, JkdVersion: "9.9.9", MemoryBudgetBytes: 1 << 30, Platform: host})
	if desc.Pack != "go" || desc.Depth != protocol.DepthIntercept || desc.Toolchains[0].Kind != "go" || !slices.Contains(desc.Methods, "graph/extract") {
		t.Errorf("descriptor %+v", desc)
	}

	disc := call[protocol.DiscoverResult](t, jkd, "toolchain/discover", protocol.DiscoverParams{Kind: "go", Platform: host})
	if !slices.Contains(disc.EnvVars, "GOROOT") {
		t.Errorf("discover %+v", disc)
	}
	home := filepath.Dir(filepath.Dir(goBin))
	insp := call[protocol.InspectResult](t, jkd, "toolchain/inspect", protocol.InspectParams{Kind: "go", Homes: []string{home, ws}})
	if len(insp.Installs) != 1 {
		t.Fatalf("inspect %+v", insp)
	}
	inst := insp.Installs[0]

	mr := call[protocol.MemberReadResult](t, jkd, "member/read", protocol.MemberReadParams{Root: ws, Member: "svc", Dir: mod,
		Tables: json.RawMessage(`{"go":{"targets":["linux/arm64"],"vet":true}}`), NativeFiles: []string{"go.mod"}})
	if mr.Name != "example.com/plan" || len(mr.Toolchains) != 1 || mr.Toolchains[0].Request != ">=1.25" || mr.Toolchains[0].Level != "1.25" {
		t.Errorf("member/read %+v", mr)
	}

	sel := call[protocol.SelectResult](t, jkd, "toolchain/select", protocol.SelectParams{Kind: "go", Request: mr.Toolchains[0].Request, Installed: insp.Installs, Platform: host})
	if sel.Toolchain != inst.Toolchain || sel.Home != home {
		t.Errorf("select %+v", sel)
	}
	dl := call[protocol.SelectResult](t, jkd, "toolchain/select", protocol.SelectParams{Kind: "go", Request: "=1.25.0", Platform: protocol.Platform{OS: "linux", Arch: "arm64"}})
	if dl.Download == nil || !strings.HasSuffix(dl.Download.URL, "go1.25.0.linux-arm64.tar.gz") {
		t.Errorf("download select %+v", dl)
	}

	res := call[protocol.ResolveResult](t, jkd, "deps/resolve", protocol.ResolveParams{Root: ws, Mode: "frozen", Members: []string{"svc"}})
	if len(res.Packages) != 0 {
		t.Errorf("resolve of a module without requirements: %+v", res)
	}

	plan := call[protocol.PlanResult](t, jkd, "plan/actions", protocol.PlanParams{Root: ws, Verb: "build", Members: []protocol.PlanInput{{Member: "svc", Dir: mod}},
		Request:    &protocol.BuildRequest{Packs: protocol.PackSections{"go": json.RawMessage(`{"short":true}`)}},
		Toolchains: []protocol.BoundToolchain{{Member: "svc", Toolchain: sel.Toolchain, Home: sel.Home}}, Platform: host})
	if len(plan.Diagnostics) > 0 {
		t.Errorf("plan diagnostics %+v", plan.Diagnostics)
	}
	// The build links the host's executable itself; a link for the other target.
	wantIDs := []string{"svc:go:build", "svc:go:vet", "svc:go:link:cmd/app:linux-arm64", "svc:go:test"}
	if host.OS == "linux" && host.Arch == "arm64" {
		wantIDs = []string{"svc:go:build", "svc:go:vet", "svc:go:link:cmd/app", "svc:go:test"}
	}
	if got := ids(plan); !slices.Equal(got, wantIDs) {
		t.Fatalf("plan %v, want %v", got, wantIDs)
	}

	// Run every action as jkd would: substitute, run in the member, check the outputs.
	outDir := filepath.Join(ws, ".jk", "out", "svc")
	reports := map[string]string{}
	for _, a := range plan.Actions {
		if a.ID == "svc:go:link:cmd/app:linux-arm64" {
			continue // running it would compile the standard library for arm64: the go command's test
		}
		outputs := map[string]string{}
		for _, o := range a.Outputs {
			outputs[o.Name] = filepath.Join(outDir, filepath.FromSlash(o.Path))
		}
		code, combined := runExec(t, a, sel.Home, mod, outputs)
		wantCode := 0
		if code != wantCode {
			t.Errorf("%s exited %d:\n%s", a.ID, code, combined)
		}
		for name, path := range outputs {
			if fi, err := os.Stat(path); err != nil || (a.Kind == "go:link" && fi.Size() == 0) {
				t.Errorf("%s: output %s missing: %v", a.ID, name, err)
			}
			reports[a.ID+"/"+name] = path
		}
		if bin := outputs["bin"]; a.Kind == "go:build" && bin != "" {
			exe := "app"
			if host.OS == "windows" {
				exe += ".exe"
			}
			if fi, err := os.Stat(filepath.Join(bin, exe)); err != nil || fi.Size() == 0 {
				t.Errorf("the build wrote no %s into %s: %v", exe, bin, err)
			}
		}
	}

	coll := call[protocol.CollectResult](t, jkd, "test/collect", protocol.CollectParams{Root: ws, Action: "svc:go:test", Member: "svc", Format: FormatTestJSON, Reports: []string{reports["svc:go:test/report"]}})
	var names []string
	for _, c := range coll.Cases {
		names = append(names, strings.Join(c.Test.Container[1:], "/")+"|"+c.Test.Case+"|"+string(c.Outcome))
	}
	slices.Sort(names)
	wantCases := []string{"TestSub|a|passed", "TestSub|b|skipped", "|TestExternal|passed", "|TestGreet|passed"}
	slices.Sort(wantCases)
	if !slices.Equal(names, wantCases) {
		t.Errorf("collected cases %v, want %v", names, wantCases)
	}
	vet := call[protocol.CollectResult](t, jkd, "test/collect", protocol.CollectParams{Root: ws, Action: "svc:go:vet", Member: "svc", Format: FormatVetJSON, Reports: []string{reports["svc:go:vet/report"]}})
	if len(vet.Diagnostics) != 0 {
		t.Errorf("vet of a clean module: %+v", vet.Diagnostics)
	}

	ex := call[struct {
		Fragments []json.RawMessage `json:"fragments"`
	}](t, jkd, "graph/extract", protocol.ExtractParams{Root: ws, Tier: "exact", Member: "svc", Files: []string{"svc/lib/lib.go", "svc/cmd/app/main.go"}})
	// Two fragments of facts for the files named, and one of no facts for the files their
	// packages compile that the request did not name (the tests).
	if len(ex.Fragments) != 3 {
		t.Errorf("graph/extract fragments %d", len(ex.Fragments))
	}
	for _, raw := range ex.Fragments {
		var f struct {
			Unit  string `json:"unit"`
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
			Decls []json.RawMessage `json:"decls"`
			Refs  []json.RawMessage `json:"refs"`
		}
		_ = json.Unmarshal(raw, &f)
		if f.Unit == "go:unasked" {
			var got []string
			for _, file := range f.Files {
				got = append(got, file.Path)
			}
			if want := []string{"svc/lib/lib_test.go", "svc/lib/x_test.go"}; !slices.Equal(got, want) || len(f.Decls)+len(f.Refs) > 0 {
				t.Errorf("the unasked fragment covers %v with %d facts, want %v and none", got, len(f.Decls)+len(f.Refs), want)
			}
			continue
		}
		for _, file := range f.Files {
			if file.Path != "svc/lib/lib.go" && file.Path != "svc/cmd/app/main.go" {
				t.Errorf("fragment %s covers %s, which the request did not name", f.Unit, file.Path)
			}
		}
	}

	// A package no main imports is compiled by the build that writes the executables, as by
	// go build ./... (go build -o <dir>/ compiled only the mains' closure: a broken one passed).
	if err := os.MkdirAll(filepath.Join(mod, "orphan"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(mod, "orphan", "orphan.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package orphan\n\nfunc F() int { return \"not an int\" }\n")
	plan = call[protocol.PlanResult](t, jkd, "plan/actions", protocol.PlanParams{Root: ws, Verb: "build", Members: []protocol.PlanInput{{Member: "svc", Dir: mod}},
		Request:    &protocol.BuildRequest{SkipTests: true},
		Toolchains: []protocol.BoundToolchain{{Member: "svc", Toolchain: sel.Toolchain, Home: sel.Home}}, Platform: host})
	build := actionByID(plan, "svc:go:build")
	if build == nil || build.Run.Exec.Env["GOBIN"] != "${output:bin}" {
		t.Fatalf("build with executables: %+v", build)
	}
	outputs := map[string]string{}
	for _, o := range build.Outputs {
		outputs[o.Name] = filepath.Join(outDir, "orphan", filepath.FromSlash(o.Path))
	}
	if code, combined := runExec(t, *build, sel.Home, mod, outputs); code == 0 || !strings.Contains(combined, "orphan") {
		t.Errorf("the build passed a package no main imports that does not compile (exit %d):\n%s", code, combined)
	}

	call[protocol.PackShutdownResult](t, jkd, "pack/shutdown", protocol.PackShutdownParams{})
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("Serve did not return after pack/shutdown")
	}

	seen := validateWire(t, w)
	for _, m := range []string{"pack/describe", "toolchain/discover", "toolchain/inspect", "toolchain/select", "member/read", "deps/resolve", "plan/actions", "test/collect", "graph/extract", "pack/shutdown"} {
		if seen[m] == 0 || seen[m+" result"] == 0 {
			t.Errorf("%s not exchanged (%v)", m, seen)
		}
	}
}

// runExec runs an exec action the way jkd does: ${toolchain} and ${output:<name>} substituted in
// argv and env values, the env added to the process environment, the member as the directory,
// and the streams the exec captures written to their outputs.
func runExec(t *testing.T, a protocol.Action, toolchainHome, memberDir string, outputs map[string]string) (int, string) {
	t.Helper()
	subst := func(s string) string {
		s = strings.ReplaceAll(s, "${toolchain}", filepath.ToSlash(toolchainHome))
		for name, p := range outputs {
			s = strings.ReplaceAll(s, "${output:"+name+"}", p)
		}
		return s
	}
	var argv []string
	for _, x := range a.Run.Exec.Argv {
		argv = append(argv, subst(x))
	}
	for _, p := range outputs {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = memberDir
	cmd.Env = os.Environ()
	for k, v := range a.Run.Exec.Env {
		cmd.Env = append(cmd.Env, k+"="+subst(v))
	}
	out, err := cmd.CombinedOutput()
	if e := a.Run.Exec; e.Stdout != "" || e.Stderr != "" {
		name := e.Stdout
		if name == "" {
			name = e.Stderr
		}
		if werr := os.WriteFile(outputs[name], out, 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	}
	if err != nil {
		t.Fatalf("%s: %v", a.ID, err)
	}
	return 0, string(out)
}

// TestContractErrors: requests the pack refuses are answered with contract errors, not crashes.
func TestContractErrors(t *testing.T) {
	p := New(Options{Installs: func() []protocol.Install { return nil }})
	jkd, _, _ := connect(t, p)
	ctx := context.Background()
	var out json.RawMessage
	err := jkd.Call(ctx, "toolchain/discover", protocol.DiscoverParams{Kind: "jdk", Platform: linuxAmd64}, &out)
	if !rpc.IsCode(err, rpc.CodeInvalidParams) {
		t.Errorf("wrong kind: %v", err)
	}
	err = jkd.Call(ctx, "graph/extract", protocol.ExtractParams{Tier: "syntactic", Files: []string{"a.go"}}, &out)
	if !rpc.IsCode(err, rpc.CodeUnsupported) {
		t.Errorf("syntactic tier: %v", err)
	}
	err = jkd.Call(ctx, "member/read", protocol.MemberReadParams{Member: "x", Dir: t.TempDir()}, &out)
	if !rpc.IsCode(err, rpc.CodeRequestFailed) {
		t.Errorf("member without go.mod: %v", err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\n"), 0o644)
	read := call[protocol.MemberReadResult](t, jkd, "member/read", protocol.MemberReadParams{Member: "x", Dir: dir, Tables: json.RawMessage(`{"go":{"nope":1}}`)})
	if len(read.Diagnostics) != 1 || read.Diagnostics[0].ManifestKey != "go.nope" {
		t.Errorf("unknown [go] key: %+v", read.Diagnostics)
	}
	err = jkd.Call(ctx, "test/collect", protocol.CollectParams{Action: "a", Member: "x", Format: "junit-xml", Reports: []string{filepath.Join(dir, "go.mod")}}, &out)
	if !rpc.IsCode(err, rpc.CodeInvalidParams) {
		t.Errorf("unknown format: %v", err)
	}
}

// A replace of a module below that is a member names it as one the member depends on; one no go.work
// uses is no member, so nothing is depended on (opentelemetry-go: every jk build failed).
func TestReplacedMembers(t *testing.T) {
	ws := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module m\n\ngo 1.26\n\nreplace m/trace => ./trace\n\nreplace m/log v1.0.0 => ./log\n\nreplace m/far => ../far\n\nreplace m/remote => example.com/r v1.0.0\n")
	p := New(Options{})
	for _, c := range []struct{ siblings, want []string }{
		{nil, nil},
		{[]string{".", "trace"}, []string{"trace"}},
		{[]string{".", "trace", "log"}, []string{"trace", "log"}},
	} {
		in := protocol.MemberReadParams{Root: ws, Member: ".", Dir: ws}
		for _, m := range c.siblings {
			in.Workspace = append(in.Workspace, protocol.WorkspaceMember{Member: m, Dir: filepath.Join(ws, m)})
		}
		r, err := p.memberRead(context.Background(), in)
		if err != nil || !slices.Equal(r.DependsOn, c.want) {
			t.Errorf("members %q: depends on %q, want %q (%v)", c.siblings, r.DependsOn, c.want, err)
		}
	}
}

func TestGoWorkMember(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "api"), 0o755)
	os.WriteFile(filepath.Join(ws, "go.work"), []byte("go 1.26\n\nuse (\n\t./api\n\t../outside\n)\n"), 0o644)
	p := New(Options{})
	ctx := context.Background()
	p.describe(ctx, protocol.DescribeParams{})
	r, err := p.memberRead(ctx, protocol.MemberReadParams{Root: ws, Member: ".", Dir: ws,
		Workspace: []protocol.WorkspaceMember{{Member: ".", Dir: ws}, {Member: "api", Dir: filepath.Join(ws, "api")}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.DependsOn, []string{"api"}) || !strings.Contains(string(r.Section), `"work":true`) {
		t.Errorf("%+v %s", r, r.Section)
	}
}

func runtimeOS() string   { return runtime.GOOS }
func runtimeArch() string { return runtime.GOARCH }
