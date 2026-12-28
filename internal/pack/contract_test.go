package pack

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// fakeTools resolves "toolchain:<kind>:<id>" to <root>/<kind>-<id> and activates it with its
// bin directory and <KIND>_HOME, as a kind's descriptor would.
type fakeTools struct{ root string }

func (f fakeTools) Resolve(_ context.Context, token string) (string, error) {
	parts := strings.SplitN(token, ":", 3)
	home := filepath.Join(f.root, parts[1]+"-"+parts[len(parts)-1])
	return home, os.MkdirAll(filepath.Join(home, "bin"), 0o755)
}

func (f fakeTools) Activation(_ context.Context, kind, home string) (protocol.EnvActivation, error) {
	return protocol.EnvActivation{Path: []string{filepath.Join(home, "bin")}, Set: map[string]string{strings.ToUpper(kind) + "_HOME": home}}, nil
}

// Review K3: an action's toolchain and its tools are activated in the environment of its exec
// (PATH entries in front, their variables), and handed to a worker as ExecuteParams.activate; a
// tool is keyed by its identity, so another one runs the action again.
func TestToolchainActivation(t *testing.T) {
	tools := fakeTools{root: t.TempDir()}
	var mu sync.Mutex
	var executes []string
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) {
		c.Toolchains = tools
		c.Tap = func(_ string, fromJkd bool, line []byte) {
			if fromJkd && bytes.Contains(line, []byte(`"worker/execute"`)) {
				mu.Lock()
				executes = append(executes, string(line))
				mu.Unlock()
			}
		}
	}))
	table := `{"envToolchain":"toolchain:node:22.1.0","envTools":["toolchain:jdk:25.0.1"],"envShown":["NODE_HOME","JDK_HOME","PATH"],"tools":["toolchain:node:22.1.0"]}`
	m := w.member("m", "toy", table, map[string]string{"src/a.txt": "pub a\n"})
	r := w.run(context.Background(), w.plan(m))
	if !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	got := w.out("m", "env.txt")
	node, jdk := filepath.Join(tools.root, "node-22.1.0"), filepath.Join(tools.root, "jdk-25.0.1")
	sep := string(os.PathListSeparator)
	for _, want := range []string{"NODE_HOME=" + node + "\n", "JDK_HOME=" + jdk + "\n",
		"PATH=" + filepath.Join(node, "bin") + sep + filepath.Join(jdk, "bin") + sep} {
		if !strings.Contains(got, want) {
			t.Errorf("the exec saw\n%s\nwant %q in it", got, want)
		}
	}
	mu.Lock()
	sawActivate := len(executes) > 0 && strings.Contains(executes[0], `"activate":{"path":["`+filepath.ToSlash(filepath.Join(tools.root, "toy-v1", "bin"))+`","`+filepath.ToSlash(filepath.Join(node, "bin"))+`"]`)
	mu.Unlock()
	if runtime.GOOS != "windows" && !sawActivate {
		t.Errorf("worker/execute carried no activation: %v", executes)
	}
	w.executed()

	// The same plan again: hits. Another tool identity: the env action runs again.
	if r := w.run(context.Background(), w.plan(m)); statuses(r)["m:toy:env"] != "cache-hit" {
		t.Fatalf("second run: %v", statuses(r))
	}
	m2 := w.member("m", "toy", strings.ReplaceAll(table, "jdk:25.0.1", "jdk:25.0.2"), nil)
	if r := w.run(context.Background(), w.plan(m2)); statuses(r)["m:toy:env"] != "succeeded" {
		t.Fatalf("another tool identity: %v", statuses(r))
	}
}

// hintedTools resolves a node or jdk token only from the job's environment: <KIND>_HOME there, as
// a kind's discovery reads a home variable of the client's that jkd's own environment lacks.
type hintedTools struct{ fakeTools }

func (h hintedTools) Resolve(ctx context.Context, token string) (string, error) {
	kind := strings.SplitN(token, ":", 3)[1]
	if kind != "node" && kind != "jdk" {
		return h.fakeTools.Resolve(ctx, token)
	}
	if home := JobEnvOf(ctx)[strings.ToUpper(kind)+"_HOME"]; home != "" {
		return home, nil
	}
	return "", errors.New(token + " is not bound to an install")
}

// An action's toolchains resolve with the job's environment on the context, as its worker pool's
// do (ticket JK-R6VBD): an install the client's environment alone names, the one a pack host was
// started on, serves the exec the host planned on it.
func TestActionToolchainResolvesWithTheJobsEnvironment(t *testing.T) {
	root := t.TempDir()
	node, jdk := filepath.Join(root, "node"), filepath.Join(root, "jdk")
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Toolchains = hintedTools{fakeTools{root: root}} }))
	m := w.member("m", "toy", `{"envToolchain":"toolchain:node:22.1.0","envTools":["toolchain:jdk:25.0.1"],"envShown":["NODE_HOME","JDK_HOME"]}`,
		map[string]string{"src/a.txt": "pub a\n"})
	for _, c := range []struct {
		name string
		env  []string
		ok   bool
	}{
		{"no job environment", nil, false},
		{"the client's homes", []string{"NODE_HOME=" + node, "JDK_HOME=" + jdk, "GORACE=" + os.Getenv("GORACE")}, true},
	} {
		r, err := w.m.Run(context.Background(), w.s, "job", w.plan(m), RunOptions{Sink: w, Env: c.env}, nil, sched.KeepGoing)
		if err != nil {
			t.Fatal(err)
		}
		if r.Success != c.ok {
			t.Fatalf("%s: %v", c.name, statuses(r))
		}
	}
	if got := w.out("m", "env.txt"); !strings.Contains(got, "NODE_HOME="+node+"\n") || !strings.Contains(got, "JDK_HOME="+jdk+"\n") {
		t.Errorf("the exec saw\n%s", got)
	}
}

// Review K7: a host answering another contract version, or none, is refused at describe, naming
// both.
func TestContractVersionIsChecked(t *testing.T) {
	for _, c := range []struct{ v, err string }{
		{protocol.ContractVersion, ""}, {"", "names no contract version; this jkd speaks " + protocol.ContractVersion},
		{"pack/1", "speaks contract pack/1; this jkd speaks " + protocol.ContractVersion}, {"pack/4.1", "speaks contract pack/4.1"}, {"v1", "speaks contract v1"},
	} {
		err := CheckContract(c.v)
		if (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("CheckContract(%q) = %v, want %q", c.v, err, c.err)
		}
	}
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_CONTRACT=pack/1"))
	m := w.member("m", "toy", `{}`, map[string]string{"src/a.txt": "a\n"})
	_, err := w.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: []Member{m}})
	if err == nil || !strings.Contains(err.Error(), "pack/1") {
		t.Fatalf("a pack/1 host: %v", err)
	}
}

// Review K1, K4, K8: what a pack's depth lets its actions do, and the new fields' shapes.
func TestValidateDepthAndBases(t *testing.T) {
	desc := func(depth string) protocol.Descriptor {
		return protocol.Descriptor{Pack: "p", Depth: depth, StepKinds: []protocol.StepKindDecl{{Kind: "p:x"}}}
	}
	act := func(f func(a *protocol.Action)) protocol.Action {
		a := protocol.Action{ID: "a", Member: "m", Kind: "p:x", Key: protocol.KeyMaterial{Version: "1"},
			Run: protocol.Run{Exec: &protocol.Exec{Argv: []string{"tool"}}}}
		f(&a)
		return a
	}
	inTree := func(a *protocol.Action) {
		a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseWorkspace}}
	}
	cases := []struct {
		name  string
		depth string
		a     protocol.Action
		want  string // "" valid
	}{
		{"own may not write the tree", protocol.DepthOwn, act(inTree), "depth own may not"},
		{"delegate may", protocol.DepthDelegate, act(inTree), ""},
		{"intercept may", protocol.DepthIntercept, act(inTree), ""},
		{"observe keeps digests only", protocol.DepthObserve, act(inTree), "observe keeps only digests"},
		{"observe with digest", protocol.DepthObserve, act(func(a *protocol.Action) {
			inTree(a)
			a.Outputs[0].Store = protocol.StoreDigest
		}), ""},
		{"a report cannot be digest", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "r.jsonl", Kind: "file", Store: protocol.StoreDigest}}
			a.Reports = []protocol.Report{{Output: "r", Format: protocol.ReportJSONL}}
		}), "cannot be digest"},
		{"marked", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "node_modules/.package-lock.json"},
				{Name: "nm2", Path: "packages/a/node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "node_modules/.package-lock.json"}}
		}), ""},
		{"chatter that is no pattern", protocol.DepthDelegate, act(func(a *protocol.Action) { a.Run.Exec.Chatter = []string{"("} }), "chatter pattern"},
		{"marked without a marker", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked}}
		}), "store marked needs a marker"},
		{"a marker outside every marked output", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "package-lock.json"}}
		}), "store marked needs a marker"},
		{"a marker under another base", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseWorkspace, Store: protocol.StoreMarked, Marker: "web/node_modules/.m"},
				{Name: "w", Path: "web/node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "web/node_modules/.m"}}
		}), "store marked needs a marker"},
		{"marked file", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "x", Kind: "file", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "x/m"}}
		}), "kind dir, base member or workspace"},
		{"marked under the output directory", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "nm", Kind: "dir", Store: protocol.StoreMarked, Marker: "nm/m"}}
		}), "kind dir, base member or workspace"},
		{"observe keeps no marked tree", protocol.DepthObserve, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "node_modules/m"}}
		}), "observe keeps only digests"},
		{"a marker of store files", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Marker: "node_modules/m"}}
		}), "a marker is store marked's or store digest's"},
		{"a digest tree judged by its marker", protocol.DepthObserve, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: "node_modules/.modules.yaml"},
				{Name: "nm2", Path: "packages/a/node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: "node_modules/.modules.yaml"}}
		}), ""},
		{"a digest file with a marker", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules/.modules.yaml", Kind: "file", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: "node_modules/.modules.yaml"}}
		}), "judged by a marker is a directory"},
		{"a digest tree whose marker is outside it", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: "pnpm-lock.yaml"}}
		}), "judged by a marker is a directory"},
		{"a digest marker inside a marked tree only", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "node_modules/m"},
				{Name: "w", Path: "w/node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: "node_modules/m"}}
		}), "judged by a marker is a directory"},
		{"a report cannot be marked", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "r", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "r/m"}}
			a.Reports = []protocol.Report{{Output: "r", Format: protocol.ReportJSONL}}
		}), "cannot be marked"},
		{"a kept report", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "build/reports", Kind: "dir", Base: protocol.BaseMember}}
			a.Reports = []protocol.Report{{Output: "r", Format: "junit", Kept: &protocol.KeptReport{Current: `^> Task :test UP-TO-DATE$`}}}
		}), ""},
		{"a kept report on a worker action", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Run = protocol.Run{Worker: &protocol.WorkerRun{Pool: "p", Spec: []byte(`{}`)}}
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "r", Kind: "dir"}}
			a.Reports = []protocol.Report{{Output: "r", Format: "junit", Kept: &protocol.KeptReport{}}}
		}), "kept needs an exec action"},
		{"a kept graph report", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "r.jsonl", Kind: "file"}}
			a.Reports = []protocol.Report{{Output: "r", Format: protocol.ReportGraph, Kept: &protocol.KeptReport{}}}
		}), "kept apart"},
		{"a kept report cannot be marked", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "r", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "r/m"}}
			a.Reports = []protocol.Report{{Output: "r", Format: "junit", Kept: &protocol.KeptReport{}}}
		}), "cannot be marked"},
		{"a kept report's bad pattern", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "r", Path: "r", Kind: "dir"}}
			a.Reports = []protocol.Report{{Output: "r", Format: "junit", Kept: &protocol.KeptReport{Current: `(`}}}
		}), "kept current pattern"},
		{"an out path may not start with @", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "o", Path: "@member/x", Kind: "file"}}
		}), `may not start with "@"`},
		{"unknown base and store", protocol.DepthDelegate, act(func(a *protocol.Action) {
			a.Outputs = []protocol.OutputDecl{{Name: "o", Path: "x", Kind: "file", Base: "home", Store: "zip"}}
		}), `base "home"`},
		{"workspace inputs", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Inputs = []protocol.Input{{Role: "lock", Path: "pnpm-lock.yaml", Base: protocol.BaseWorkspace},
				{Role: "src", Glob: "**/*.ts", Base: protocol.BaseWorkspace, Exclude: []string{"node_modules/**", "**/*.d.ts"}}}
		}), ""},
		{"exclude without a glob", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Inputs = []protocol.Input{{Role: "lock", Path: "x", Exclude: []string{"y"}}}
		}), "exclude goes with glob"},
		{"base on an env input", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Inputs = []protocol.Input{{Role: "e", Env: "X", Base: protocol.BaseWorkspace}}
		}), "base goes with path or glob"},
		{"an escaping exclude", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Inputs = []protocol.Input{{Role: "s", Glob: "*.ts", Exclude: []string{"../x"}}}
		}), "exclude"},
		{"two toolchains of one kind", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Toolchain, a.Tools = "toolchain:node:22", []string{"toolchain:node:20"}
		}), "already names a toolchain of kind node"},
		{"a bad tool", protocol.DepthOwn, act(func(a *protocol.Action) { a.Tools = []string{"node"} }), "tool"},
		{"platform substitutions", protocol.DepthOwn, act(func(a *protocol.Action) {
			a.Run.Exec.Argv = []string{"${pack}/bin/tool${exe}", "--os=${os}", "--arch=${arch}", "--path=a${pathListSep}b"}
		}), ""},
	}
	for _, c := range cases {
		probs := ValidateActions(desc(c.depth), []string{"m"}, nil, []protocol.Action{c.a})
		got := strings.Join(probs, "; ")
		if (c.want == "") != (len(probs) == 0) || (c.want != "" && !strings.Contains(got, c.want)) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Review K1: two in-tree outputs of a plan may not overlap, whichever members declare them, nor
// may one lie in jkd's output directory.
func TestTreeOutputsOverlap(t *testing.T) {
	root := "/ws"
	if runtime.GOOS == "windows" {
		root = `C:\ws`
	}
	pa := func(id, member string, base, path string) *PlannedAction {
		return &PlannedAction{Action: protocol.Action{ID: id, Member: member, Outputs: []protocol.OutputDecl{{Name: "o", Path: path, Kind: "dir", Base: base}}},
			Root: root, Dir: filepath.Join(root, member), OutDir: filepath.Join(root, "target", member)}
	}
	_, probs := checkTreeOutputs(map[string]*PlannedAction{
		"a": pa("a", ".", protocol.BaseWorkspace, "node_modules"),
		"b": pa("b", "web", protocol.BaseWorkspace, "node_modules/.cache"),
		"c": pa("c", "web", protocol.BaseMember, "dist"),
		"d": pa("d", "app", protocol.BaseWorkspace, "target/app/x"),
	}, filepath.Join(root, "target"))
	got := strings.Join(probs, "\n")
	if len(probs) != 2 || !strings.Contains(got, "a/o") || !strings.Contains(got, "b/o") || !strings.Contains(got, "jkd's output directory") {
		t.Errorf("problems:\n%s", got)
	}
}

// A kept report under a marked tree is refused as any two in-tree outputs where one lies under
// the other: the tree's restore would lay down, and its marker judge, a report jkd settles apart.
func TestKeptReportUnderAMarkedTree(t *testing.T) {
	root := "/ws"
	if runtime.GOOS == "windows" {
		root = `C:\ws`
	}
	pa := &PlannedAction{Action: protocol.Action{ID: "web:install", Member: "web",
		Outputs: []protocol.OutputDecl{
			{Name: "nm", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: "node_modules/.package-lock.json"},
			{Name: "r", Path: "node_modules/.reports", Kind: "dir", Base: protocol.BaseMember}},
		Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{"npm"}}},
		Reports: []protocol.Report{{Output: "r", Format: "junit", Kept: &protocol.KeptReport{}}}},
		Root: root, Dir: filepath.Join(root, "web"), OutDir: filepath.Join(root, "target", "web")}
	_, probs := checkTreeOutputs(map[string]*PlannedAction{pa.ID: pa}, filepath.Join(root, "target"))
	if got := strings.Join(probs, "\n"); len(probs) != 1 || !strings.Contains(got, "web:install/r") || !strings.Contains(got, "web:install/nm") {
		t.Errorf("a kept report under a marked tree: %q", got)
	}
}

// Review K5: a glob match that is a link is keyed by its target and, for a link to a file, by
// what it reads: an edit through the link moves the token.
func TestEntryDigestOfLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(target, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink("real.txt", link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere", filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}
	tok1, d1, err := entryDigest(link)
	if err != nil || !strings.HasPrefix(tok1, "link:real.txt@") || d1 == "" {
		t.Fatalf("link token %q digest %q: %v", tok1, d1, err)
	}
	defer filesum.SetRacyWindow(0)()
	if err := os.WriteFile(target, []byte("two!"), 0o644); err != nil {
		t.Fatal(err)
	}
	if tok2, _, _ := entryDigest(link); tok2 == tok1 {
		t.Error("an edit through the link kept its token")
	}
	if tok, d, err := entryDigest(filepath.Join(dir, "dangling")); err != nil || tok != "link:nowhere" || d != "" {
		t.Errorf("dangling link: %q %q %v", tok, d, err)
	}
	// A tree with links digests them as lines, so retargeting a link moves the tree's digest.
	d0, _, links, err := digestTree(dir)
	if err != nil || len(links) != 2 {
		t.Fatalf("digestTree: %v links %v", err, links)
	}
	_ = os.Remove(link)
	_ = os.Symlink("dangling", link)
	if d, _, _, _ := digestTree(dir); d == d0 {
		t.Error("retargeting a link kept the tree's digest")
	}
}

// Review K5: packTree and unpackTree round-trip files, executable bits and links, and an archive
// with an entry under a link or outside its root is refused.
func TestPackedTrees(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links")
	}
	src := filepath.Join(t.TempDir(), "t")
	for rel, body := range map[string]string{"a/x.js": "x", "a/bin/run": "#!/bin/sh\n", "b.txt": "b"} {
		p := filepath.Join(src, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chmod(filepath.Join(src, "a", "bin", "run"), 0o755)
	_ = os.Symlink("a", filepath.Join(src, "link"))
	var buf bytes.Buffer
	if err := packTree(src, &buf, false); err != nil {
		t.Fatal(err)
	}
	var again bytes.Buffer
	if err := packTree(src, &again, false); err != nil || !bytes.Equal(buf.Bytes(), again.Bytes()) {
		t.Fatal("packing twice gave different bytes")
	}
	dst := filepath.Join(t.TempDir(), "t")
	if err := unpackTree(bytes.NewReader(buf.Bytes()), dst); err != nil {
		t.Fatal(err)
	}
	d1, _, _, _ := digestTree(src)
	d2, _, _, _ := digestTree(dst)
	if d1 != d2 {
		t.Error("the unpacked tree digests differently")
	}
	if fi, err := os.Stat(filepath.Join(dst, "a", "bin", "run")); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("executable bit lost: %v %v", fi, err)
	}
	for _, bad := range [][]tar.Header{
		{{Name: "../x", Typeflag: tar.TypeReg}},
		{{Name: "/etc/x", Typeflag: tar.TypeReg}},
		{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}, {Name: "l/passwd", Typeflag: tar.TypeReg}},
	} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, h := range bad {
			h := h
			_ = tw.WriteHeader(&h)
		}
		_ = tw.Close()
		if err := unpackTree(&b, filepath.Join(t.TempDir(), "x")); err == nil {
			t.Errorf("unpacked %v", bad)
		}
	}
}

// Review K7: a jk:jsonl report is read as it is written (complete lines only), and its last line
// without a newline counts once the writer is done. A line that is no record is said once.
func TestReportTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "r.jsonl")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var mu sync.Mutex
	var got []string
	badLines := 0
	pa := &PlannedAction{Action: protocol.Action{Reports: []protocol.Report{{Output: "r", Format: protocol.ReportJSONL}}}}
	tail := tailReports(pa, map[string]OutputInfo{"r": {Path: p, Kind: "file"}}, func(ev protocol.WorkerEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case ev.Case != nil:
			got = append(got, ev.Case.Test.Case)
		case ev.Diagnostic != nil && ev.Diagnostic.Code == "core:report-line":
			badLines++
		case ev.Diagnostic != nil:
			got = append(got, ev.Diagnostic.Message)
		}
	})
	n := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	_, _ = f.WriteString(`{"type":"test-case","result":{"test":{"container":["c"],"case":"one"},"outcome":"passed"}}` + "\n")
	_, _ = f.WriteString(`not json` + "\n" + `{"type":"future-kind","x":1}` + "\n")
	_, _ = f.WriteString(`{"type":"diagnostic","diagnostic":{"severity":"warning","message":"half`)
	waitUntil(t, "live case from the report", func() bool { return n() >= 1 })
	if n() != 1 {
		t.Fatalf("live: %v", got)
	}
	time.Sleep(250 * time.Millisecond)
	if n() != 1 {
		t.Fatalf("a partial line was read: %v", got)
	}
	_, _ = f.WriteString(` written"}}`)
	tail.finish()
	if strings.Join(got, ",") != "one,half written" || badLines != 1 || !tail.followed(p) {
		t.Errorf("after finish: %v, %d warnings of a bad line, want 1", got, badLines)
	}
}

// Review K8: launch substitutions know the platform, and pack.json overrides argv and env per
// platform.
func TestPlatformTemplating(t *testing.T) {
	win := launchVals{pack: `C:\packs\acme`, platform: protocol.Platform{OS: "windows", Arch: "amd64"}}
	lin := launchVals{pack: "/packs/acme", platform: protocol.Platform{OS: "linux", Arch: "arm64"}}
	if got := win.expand("${pack}/bin/node${exe} ${os}-${arch} a${pathListSep}b"); got != `C:\packs\acme/bin/node.exe windows-amd64 a;b` {
		t.Errorf("windows: %q", got)
	}
	if got := lin.expand("${pack}/bin/node${exe} ${os}-${arch} a${pathListSep}b"); got != "/packs/acme/bin/node linux-arm64 a:b" {
		t.Errorf("linux: %q", got)
	}
	h := HostLaunch{Argv: []string{"run"}, Env: map[string]string{"A": "1", "B": "2"}, Platforms: map[string]LaunchOverride{
		"windows":       {Argv: []string{"run.cmd"}, Env: map[string]string{"B": "w"}},
		"windows-arm64": {Env: map[string]string{"C": "arm"}},
	}}
	if got := h.For(protocol.Platform{OS: "windows", Arch: "amd64"}); got.Argv[0] != "run.cmd" || got.Env["A"] != "1" || got.Env["B"] != "w" {
		t.Errorf("windows: %+v", got)
	}
	if got := h.For(protocol.Platform{OS: "windows", Arch: "arm64"}); got.Argv[0] != "run" || got.Env["C"] != "arm" || got.Env["B"] != "2" {
		t.Errorf("windows-arm64: %+v", got)
	}
	if got := h.For(protocol.Platform{OS: "linux", Arch: "amd64"}); got.Argv[0] != "run" || len(got.Env) != 2 {
		t.Errorf("linux: %+v", got)
	}
	d := Descriptor{Pack: "acme", Host: HostLaunch{Argv: []string{"x"}, Platforms: map[string]LaunchOverride{"Windows!": {}}}}
	if err := d.Validate(); err == nil {
		t.Error("a bad platform key was accepted")
	}
}

// Review K9 (worker/report): what a worker reports of its memory reaches daemon/status; the
// toy worker answers worker/trim with its resident set.
func TestWorkerRSSFromReports(t *testing.T) {
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.TrimAfter = 50 * time.Millisecond }))
	m := w.member("m", "toy", `{}`, map[string]string{"src/a.txt": "a\n"})
	if r := w.run(context.Background(), w.plan(m)); !r.Success {
		t.Fatal(statuses(r))
	}
	waitUntil(t, "worker resident set from its trim answer", func() bool { return w.m.WorkerRSS() != 0 })
	if got := w.m.WorkerRSS(); got != 1<<20 {
		t.Errorf("WorkerRSS = %d, want the toy worker's 1 MiB", got)
	}
}

// A worker that says it keeps nothing warm (WorkerReport.Retire, here in its trim answer) is
// ended while idle, not after its idle-out; one that does not stays.
func TestWorkerRetiresWhenItKeepsNothing(t *testing.T) {
	for _, retire := range []bool{false, true} {
		env := []string{}
		if retire {
			env = append(env, "JK_TOY_RETIRE=1")
		}
		// The idle trim's answer is what asks to retire: the test waits for it, then for a few
		// reap passes (20 ms each), not for a fixed time.
		var mu sync.Mutex
		trims := map[string]bool{} // peer and request id of each worker/trim sent
		var answered atomic.Bool
		w := newWS(t, []string{"toy"}, withEnv(env...), withConfig(func(c *Config) {
			c.TrimAfter = 50 * time.Millisecond
			c.WorkerLinger = time.Hour
			c.Tap = func(peer string, fromJkd bool, line []byte) {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Result json.RawMessage `json:"result"`
				}
				if json.Unmarshal(line, &msg) != nil || msg.ID == nil {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				switch key := peer + " " + string(msg.ID); {
				case fromJkd && msg.Method == "worker/trim":
					trims[key] = true
				case !fromJkd && msg.Result != nil && trims[key]:
					answered.Store(true)
				}
			}
		}))
		m := w.member("m", "toy", `{}`, map[string]string{"src/a.txt": "a\n"})
		if r := w.run(context.Background(), w.plan(m)); !r.Success {
			t.Fatal(statuses(r))
		}
		waitUntil(t, "answer to an idle trim", answered.Load)
		gone := func() bool { idle, busy := w.m.Workers(); return idle+busy == 0 }
		if retire {
			// The retiring worker ends on a reap pass after the answer; its idle-out is an hour.
			waitUntil(t, "end of the worker that said it keeps nothing", gone)
		} else {
			// One that stays is still there five reap passes after the answer.
			for settle := time.Now().Add(100 * time.Millisecond); time.Now().Before(settle) && !gone(); {
				time.Sleep(5 * time.Millisecond)
			}
		}
		idle, busy := w.m.Workers()
		if gone := idle+busy == 0; gone != retire {
			t.Errorf("retire %v: %d idle and %d busy workers five reap passes after its idle trim's answer", retire, idle, busy)
		}
	}
}
