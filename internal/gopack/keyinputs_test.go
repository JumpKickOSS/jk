package gopack

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/protocol"
)

// realPack is a pack on the go command of this machine, and its install.
func realPack(t *testing.T) (*Pack, protocol.Install) {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	if r, err := filepath.EvalSymlinks(goBin); err == nil {
		goBin = r
	}
	inst, ok := InspectHome(filepath.Dir(filepath.Dir(goBin)))
	if !ok {
		t.Skipf("cannot identify %s", goBin)
	}
	t.Setenv("GOWORK", "")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	return New(Options{Installs: func() []protocol.Install { return []protocol.Install{inst} }}), inst
}

func writeAll(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for f, text := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// keyOf is what a's key holds as a string: its inputs with the content of the files they name now,
// its material and its toolchain. The module's own tree is left out: it would answer for every file
// in it.
func keyOf(t *testing.T, a *protocol.Action, dir string) string {
	t.Helper()
	b := *a
	b.Run, b.Tests = protocol.Run{}, nil
	b.Inputs = slices.Clone(a.Inputs)
	for i, in := range b.Inputs {
		if in.Path != "" && !in.Tree {
			b.Inputs[i].Digest = treekey.FileSum(filepath.Join(dir, filepath.FromSlash(in.Path)))
		}
	}
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestGoKeyInputs: what lies outside a member and decides what it is built from is in the keys of its
// build, link and tests, one row per kind of input: each edit is made alone, planned by the pack
// that planned before it (its caches warm), and must move exactly the steps named, by an input of the
// kind named. So is every other kind of input the pack writes: one with no row fails.
func TestGoKeyInputs(t *testing.T) {
	workspace := map[string]string{
		"go.work":         "go 1.25\n\nuse (\n\t./app\n\t./lib\n\t./other\n)\n",
		"app/go.mod":      "module ex/app\n\ngo 1.25\n",
		"app/main.go":     "package main\n\nimport \"ex/lib\"\n\nfunc main() { println(lib.F()) }\n",
		"app/x_test.go":   "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
		"lib/go.mod":      "module ex/lib\n\ngo 1.21\n",
		"lib/lib.go":      "package lib\n\nfunc F() int { return 1 }\n",
		"other/go.mod":    "module ex/other\n\ngo 1.25\n",
		"other/o.go":      "package other\n",
		"stranger/go.mod": "module ex/stranger\n\ngo 1.25\n",
	}
	replaced := map[string]string{
		"app/go.mod":    "module ex/app\n\ngo 1.25\n\nrequire ex/lib v0.0.0\n\nreplace ex/lib => ../lib\n",
		"app/main.go":   workspace["app/main.go"],
		"app/x_test.go": workspace["app/x_test.go"],
		"lib/go.mod":    workspace["lib/go.mod"],
		"lib/lib.go":    workspace["lib/lib.go"],
	}
	vendored := map[string]string{
		"app/go.mod":                "module ex/app\n\ngo 1.25\n\nrequire ex/lib v1.0.0\n",
		"app/main.go":               workspace["app/main.go"],
		"app/x_test.go":             workspace["app/x_test.go"],
		"app/vendor/modules.txt":    "# ex/lib v1.0.0\n## explicit; go 1.21\nex/lib\n",
		"app/vendor/ex/lib/lib.go":  workspace["lib/lib.go"],
		"app/vendor/ex/lib/LICENSE": "one\n",
	}
	vendoredWork := map[string]string{
		"go.work":              "go 1.25\n\nuse ./app\n",
		"app/go.mod":           vendored["app/go.mod"],
		"app/main.go":          workspace["app/main.go"],
		"app/x_test.go":        workspace["app/x_test.go"],
		"vendor/modules.txt":   "## workspace\n# ex/lib v1.0.0\n## explicit; go 1.21\nex/lib\n",
		"vendor/ex/lib/lib.go": workspace["lib/lib.go"],
	}
	modfile := maps.Clone(replaced)
	modfile["app/go.mod"] = "module ex/app\n\ngo 1.25\n"
	modfile["alt/alt.mod"] = replaced["app/go.mod"]
	overlay := maps.Clone(replaced)
	overlay["overlay.json"] = `{"Replace": {"added.go": "../over/added.txt", "main.go": "../over/main.txt"}}`
	overlay["over/added.txt"] = "package main\n\nconst added = 1\n"
	overlay["over/main.txt"] = "package main\n\nfunc main() { println(added) }\n"
	overlaid := map[string]string{"GOFLAGS": "-overlay=../overlay.json"}
	embedded := maps.Clone(replaced)
	embedded["app/hi.txt"] = "one"
	embedded["app/main.go"] = "package main\n\nimport (\n\t_ \"embed\"\n\n\t\"ex/lib\"\n)\n\n//go:embed hi.txt\nvar hi string\n\nfunc main() { println(hi, lib.F()) }\n"
	summed := maps.Clone(replaced)
	summed["app/go.sum"] = ""
	kinds := packtest.ReadKeyKinds(t, ".")
	whole := true
	all := []string{"go:build", "go:link", "go:test"}
	compiled := []string{"go:build", "go:link"} // the tests' key holds the module's tree instead
	for _, c := range []struct {
		name  string
		tree  map[string]string
		edit  map[string]string
		gone  string
		moves []string
		goenv map[string]string
		kind  string // the kind of input that moves, "" when none does
	}{
		{name: "a source", kind: "source file", tree: replaced, edit: map[string]string{"app/main.go": workspace["app/main.go"] + "\n"}, moves: all},
		{name: "a test's source", kind: "test-source file", tree: replaced, edit: map[string]string{"app/x_test.go": workspace["app/x_test.go"] + "\n"}, moves: []string{"go:test"}},
		{name: "an embedded file", kind: "embed file", tree: embedded, edit: map[string]string{"app/hi.txt": "two"}, moves: all},
		{name: "a file only a test may read", kind: "tree tree", tree: replaced, edit: map[string]string{"app/testdata/x.txt": "two"}},
		{name: "go.mod", kind: "module file", tree: replaced, edit: map[string]string{"app/go.mod": replaced["app/go.mod"] + "\n"}, moves: all},
		{name: "go.sum", kind: "lock file", tree: summed, edit: map[string]string{"app/go.sum": "\n"}, moves: all},
		{name: "go.work's godebug", kind: "module digest modules:*", tree: workspace, edit: map[string]string{"go.work": workspace["go.work"] + "\ngodebug panicnil=1\n"}, moves: all},
		{name: "go.work.sum made", kind: "module digest modules:*", tree: workspace, edit: map[string]string{"go.work.sum": "example.com/x v1.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"}, moves: all},
		{name: "go.work removed", kind: "module digest modules:*", tree: map[string]string{"go.work": workspace["go.work"], "app/go.mod": workspace["app/go.mod"], "lib/go.mod": workspace["lib/go.mod"],
			"lib/lib.go": workspace["lib/lib.go"], "other/go.mod": workspace["other/go.mod"], "app/main.go": "package main\n\nfunc main() {}\n", "app/x_test.go": workspace["app/x_test.go"]}, gone: "go.work", moves: all},
		{name: "a sibling's go line", kind: "module digest modules:*", tree: workspace, edit: map[string]string{"lib/go.mod": "module ex/lib\n\ngo 1.22\n"}, moves: all},
		{name: "the go.mod of a sibling not imported", kind: "module digest modules:*", tree: workspace, edit: map[string]string{"other/go.mod": "module ex/other\n\ngo 1.24\n"}, moves: all},
		{name: "a sibling's source", kind: "source digest replace:*", tree: workspace, edit: map[string]string{"lib/lib.go": "package lib\n\nfunc F() int { return 2 }\n"}, moves: all},
		{name: "a module go.work does not use", tree: workspace, edit: map[string]string{"stranger/go.mod": "module ex/stranger\n\ngo 1.24\n"}},
		{name: "a replaced module's go line", kind: "module digest modules:*", tree: replaced, edit: map[string]string{"lib/go.mod": "module ex/lib\n\ngo 1.22\n"}, moves: all},
		{name: "default.pgo made", kind: "pgo file", tree: replaced, edit: map[string]string{"app/default.pgo": ""}, moves: compiled},
		{name: "default.pgo under -pgo=off", tree: replaced, edit: map[string]string{"app/default.pgo": ""}, goenv: map[string]string{"GOFLAGS": "-pgo=off"}},
		{name: "a profile GOFLAGS names", kind: "pgo digest profile", tree: replaced, edit: map[string]string{"cpu.pgo": "x"}, goenv: map[string]string{"GOFLAGS": "-pgo=../cpu.pgo"}, moves: all},
		{name: "a vendored file", kind: "source digest vendor:*", tree: vendored, edit: map[string]string{"app/vendor/ex/lib/lib.go": "package lib\n\nfunc F() int { return 2 }\n"}, moves: all},
		{name: "vendor/modules.txt", kind: "module digest modules:*", tree: vendored, edit: map[string]string{"app/vendor/modules.txt": strings.Replace(vendored["app/vendor/modules.txt"], "go 1.21", "go 1.22", 1)}, moves: all},
		{name: "a vendored file no package has", tree: vendored, edit: map[string]string{"app/vendor/ex/lib/LICENSE": "two\n"}},
		{name: "a file go work vendored", kind: "source digest vendor:*", tree: vendoredWork, edit: map[string]string{"vendor/ex/lib/lib.go": "package lib\n\nfunc F() int { return 2 }\n"}, moves: all},
		{name: "the file -modfile names", kind: "module digest modules:*", tree: modfile, edit: map[string]string{"alt/alt.mod": strings.Replace(replaced["app/go.mod"], "go 1.25", "go 1.24", 1)}, goenv: map[string]string{"GOFLAGS": "-modfile=../alt/alt.mod"}, moves: all},
		{name: "a module -modfile replaces", kind: "module digest modules:*", tree: modfile, edit: map[string]string{"lib/go.mod": "module ex/lib\n\ngo 1.22\n"}, goenv: map[string]string{"GOFLAGS": "-modfile=../alt/alt.mod"}, moves: all},
		{name: "a file an overlay adds", kind: "overlay digest overlay", tree: overlay, edit: map[string]string{"over/added.txt": "package main\n\nconst added = 2\n"}, goenv: overlaid, moves: all},
		{name: "a file an overlay puts over one", kind: "overlay digest overlay", tree: overlay, edit: map[string]string{"over/main.txt": "package main\n\nfunc main() { println(added, 1) }\n"}, goenv: overlaid, moves: all},
		{name: "what an overlay hides", tree: overlay, edit: map[string]string{"app/main.go": "package main\n"}, goenv: overlaid},
		{name: "the overlay", kind: "overlay digest overlay", tree: overlay, edit: map[string]string{"overlay.json": strings.Replace(overlay["overlay.json"], "}}", `, "main_x.go": ""}}`, 1)}, goenv: overlaid, moves: all},
	} {
		whole = t.Run(c.name, func(t *testing.T) {
			p, inst := realPack(t)
			root := t.TempDir()
			dir := filepath.Join(root, "app")
			writeAll(t, root, c.tree)
			plan := func() (keys map[string]string, items packtest.Items) {
				t.Helper()
				keys, items = map[string]string{}, packtest.Items{}
				for _, verb := range []string{"build", "run"} { // jk run plans the link alone
					res, err := p.plan(context.Background(), protocol.PlanParams{Root: root, Verb: verb, Env: c.goenv,
						Members: []protocol.PlanInput{{Member: "app", Dir: dir}}, Platform: *inst.Platform})
					if err != nil {
						t.Fatal(err)
					}
					if len(res.Diagnostics) > 0 {
						t.Fatalf("%s: %+v", verb, res.Diagnostics)
					}
					for i := range res.Actions {
						keys[res.Actions[i].Kind] = keyOf(t, &res.Actions[i], dir)
					}
					items.Merge(verb, packtest.Keyed{Root: root, Dir: dir, Env: c.goenv}.KeyItems(t, res.Actions...))
				}
				return keys, items
			}
			before, had := plan()
			if got := slices.Sorted(maps.Keys(before)); !slices.Equal(got, all) {
				t.Fatalf("planned %v, want %v", got, all)
			}
			if again, _ := plan(); !maps.Equal(again, before) {
				t.Fatal("the keys moved with nothing changed")
			}
			writeAll(t, root, c.edit)
			if c.gone != "" {
				if err := os.Remove(filepath.Join(root, c.gone)); err != nil {
					t.Fatal(err)
				}
			}
			after, has := plan()
			for _, k := range all {
				if moved := before[k] != after[k]; moved != slices.Contains(c.moves, k) {
					t.Errorf("%s: key moved %v, want %v\n%s", k, moved, !moved, after[k])
				}
			}
			if c.kind != "" {
				kinds.Moved(t, had, has, c.kind)
			}
		}) && whole
	}

	// What the job, its environment and the member's table decide.
	type job struct {
		tables     string
		req        *protocol.BuildRequest
		env, goenv map[string]string
		toolchain  string
	}
	section := func(text string) *protocol.BuildRequest {
		return &protocol.BuildRequest{Packs: map[string]json.RawMessage{"go": json.RawMessage(text)}}
	}
	compiler := func(text string) map[string]string {
		dir := t.TempDir()
		name := "gcc"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		writeAll(t, dir, map[string]string{name: text})
		if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"PATH": dir}
	}
	cgo := map[string]string{"CGO_ENABLED": "1"}
	const arm = `{"go":{"targets":["linux/arm64"]}}`
	files := t.TempDir()
	writeAll(t, files, map[string]string{"none": "", "level": "GOARM64=v9.0\n"})
	unset, level := filepath.Join(files, "none"), filepath.Join(files, "level")
	for _, c := range []struct {
		name, kind    string
		before, after job
	}{
		{"a build tag", "key tags", job{}, job{tables: `{"go":{"tags":["x"]}}`}},
		{"trimpath", "key trimpath", job{}, job{tables: `{"go":{"trimpath":true}}`}},
		{"the GOROOT", "key goroot", job{}, job{goenv: map[string]string{"GOROOT": "/elsewhere/go"}}},
		{"the module cache", "key modcache", job{goenv: map[string]string{"GOMODCACHE": filepath.FromSlash("/mod")}}, job{goenv: map[string]string{"GOMODCACHE": filepath.FromSlash("/mod/ex")}}},
		{"cgo", "key cgo", job{tables: `{"go":{"cgo":false}}`}, job{tables: `{"go":{"cgo":true}}`}},
		{"a target", "target", job{}, job{tables: `{"go":{"targets":["linux/arm64"]}}`}},
		{"the go environment", "key goenv", job{}, job{goenv: map[string]string{"GOEXPERIMENT": "x"}}},
		{"the C compiler", "key cc", job{env: compiler("1"), goenv: cgo}, job{env: compiler("two"), goenv: cgo}},
		{"the architecture level", "env variable", job{}, job{env: map[string]string{"GOAMD64": "v3"}}},
		{"the level of another target by go env -w", "key architecture level", job{tables: arm, goenv: map[string]string{"GOENV": unset}}, job{tables: arm, goenv: map[string]string{"GOENV": level}}},
		{"a C flag", "env variable", job{goenv: cgo}, job{goenv: cgo, env: map[string]string{"CPATH": "/x"}}},
		{"the toolchain", "toolchain", job{}, job{toolchain: Token("1.27.4", linuxAmd64)}},
		{"-race", "key race", job{}, job{req: section(`{"race":true}`)}},
		{"-short", "key short", job{}, job{req: section(`{"short":true}`)}},
		{"a test flag", "key testFlags", job{}, job{req: section(`{"testFlags":["-count=1"]}`)}},
		{"the cases selected", "key run", job{}, job{req: &protocol.BuildRequest{Tests: &protocol.TestSelection{Cases: []string{"TestA"}}}}},
		{"coverage", "key coverage", job{}, job{req: &protocol.BuildRequest{Tests: &protocol.TestSelection{Coverage: true}}}},
	} {
		whole = t.Run(c.name, func(t *testing.T) {
			items := func(j job) packtest.Items {
				t.Helper()
				r, mod := newReplay(t)
				// The program uses a module of the module cache.
				uses := bytes.Replace(r.data, []byte("\"example.com/plan/lib\"\n"), []byte("\"example.com/plan/lib\",\n\"ex/dep\"\n"), 1)
				if bytes.Equal(uses, r.data) {
					t.Fatal("the fixture's program has no dependencies")
				}
				dep, err := json.Marshal(golist.Package{ImportPath: "ex/dep", Name: "dep", Dir: filepath.FromSlash("/mod/ex/dep@v1.0.0"), DepOnly: true,
					Module: &golist.Module{Path: "ex/dep", Version: "v1.0.0", Dir: filepath.FromSlash("/mod/ex/dep@v1.0.0")}})
				if err != nil {
					t.Fatal(err)
				}
				r.data = append(uses, dep...)
				out := packtest.Items{}
				for _, verb := range []string{"build", "run", "test"} {
					res := planJob(t, r, mod, verb, j.req, j.tables, j.env, j.goenv, cmp.Or(j.toolchain, Token("1.27.3", linuxAmd64)))
					out.Merge(verb, packtest.Keyed{Root: filepath.Dir(mod), Dir: mod, Env: j.env}.KeyItems(t, res.Actions...))
				}
				return out
			}
			kinds.Moved(t, items(c.before), items(c.after), c.kind)
		}) && whole
	}
	whole = t.Run("where the checkout is", func(t *testing.T) {
		p, inst := realPack(t)
		items := func() packtest.Items {
			t.Helper()
			root := t.TempDir()
			dir := filepath.Join(root, "app")
			writeAll(t, root, replaced)
			res, err := p.plan(context.Background(), protocol.PlanParams{Root: root, Verb: "run",
				Members: []protocol.PlanInput{{Member: "app", Dir: dir}}, Platform: *inst.Platform})
			if err != nil || len(res.Diagnostics) > 0 {
				t.Fatalf("%v %+v", err, res.Diagnostics)
			}
			return packtest.Keyed{Root: root, Dir: dir}.KeyItems(t, res.Actions...)
		}
		kinds.Moved(t, items(), items(), "key source directories")
	}) && whole
	kinds.Cover(t, "app output") // an image's layer reads the linked program: jkd's step (internal/pipeline TestImage…)
	if whole {
		kinds.Done(t)
	}
}

// TestGoWorkAboveTheMember: an edit of the go.work above the member, one made there and one removed are
// planned from at once, by a pack whose go env and go list answers are warm.
func TestGoWorkAboveTheMember(t *testing.T) {
	p, inst := realPack(t)
	root := t.TempDir()
	dir := filepath.Join(root, "deep", "app")
	writeAll(t, root, map[string]string{
		"deep/app/go.mod":  "module ex/app\n\ngo 1.25\n\nrequire ex/lib v0.0.0\n\nreplace ex/lib => ../../lib0\n",
		"deep/app/main.go": "package main\n\nimport \"ex/lib\"\n\nfunc main() { println(lib.F()) }\n",
		"lib0/go.mod":      "module ex/lib\n\ngo 1.25\n",
		"lib0/zero.go":     "package lib\n\nfunc F() int { return 0 }\n",
		"lib1/go.mod":      "module ex/lib\n\ngo 1.25\n",
		"lib1/one.go":      "package lib\n\nfunc F() int { return 1 }\n",
		"lib2/go.mod":      "module ex/lib\n\ngo 1.25\n",
		"lib2/two.go":      "package lib\n\nfunc F() int { return 2 }\n",
	})
	uses := func() string {
		t.Helper()
		if _, err := p.plan(context.Background(), protocol.PlanParams{Root: root, Verb: "build", Members: []protocol.PlanInput{{Member: "app", Dir: dir}}, Platform: *inst.Platform}); err != nil {
			t.Fatal(err)
		}
		// The last list answer names the module the program is compiled with.
		ge, err := p.goenvs.resolve(context.Background(), p.opts.Runner, goExe(inst.Home), dir, append(environ(nil), "GOTOOLCHAIN=local"))
		if err != nil {
			t.Fatal(err)
		}
		pkgs, err := p.lists.list(context.Background(), p.opts.Runner, goExe(inst.Home), dir, ge.listKey+"\x00GOTOOLCHAIN=local", []string{"GOTOOLCHAIN=local"}, moduleFiles(dir, ge), true)
		if err != nil {
			t.Fatal(err)
		}
		for _, pk := range pkgs {
			if pk.ImportPath == "ex/lib" {
				return strings.Join(pk.GoFiles, ",")
			}
		}
		return ""
	}
	work := func(lib string) map[string]string {
		return map[string]string{"go.work": "go 1.25\n\nuse (\n\t./deep/app\n\t./" + lib + "\n)\n"}
	}
	if got := uses(); got != "zero.go" {
		t.Fatalf("no go.work: lib is %q", got)
	}
	writeAll(t, root, work("lib1"))
	if got := uses(); got != "one.go" {
		t.Errorf("go.work made: lib is %q, want one.go", got)
	}
	writeAll(t, root, work("lib2"))
	if got := uses(); got != "two.go" {
		t.Errorf("go.work edited: lib is %q, want two.go", got)
	}
	if err := os.Remove(filepath.Join(root, "go.work")); err != nil {
		t.Fatal(err)
	}
	if got := uses(); got != "zero.go" {
		t.Errorf("go.work removed: lib is %q, want zero.go", got)
	}
}

// TestVCSStamp: a build that writes executables leaves the version control stamp out, so a replayed
// one names no other commit; a GOFLAGS that asks for the stamp gets it, and that step is never
// replayed.
func TestVCSStamp(t *testing.T) {
	for flags, stamped := range map[string]bool{"": false, "-buildvcs=false": false, "-buildvcs=true": true, "-buildvcs": true, "-mod=mod -buildvcs=auto": true} {
		for verb, kind := range map[string]string{"build": "go:build", "run": "go:link"} {
			res, _ := planFixtureEnv(t, verb, nil, "", nil, map[string]string{"GOFLAGS": flags})
			i := slices.IndexFunc(res.Actions, func(a protocol.Action) bool { return a.Kind == kind })
			if i < 0 {
				t.Fatalf("no %s: %v", kind, ids(res))
			}
			a := res.Actions[i]
			if got := !slices.Contains(a.Run.Exec.Argv, "-buildvcs=false"); got != stamped {
				t.Errorf("GOFLAGS=%q: %s stamps %v, want %v (%v)", flags, kind, got, stamped, a.Run.Exec.Argv)
			}
			if got := a.Cacheable != nil && !*a.Cacheable; got != stamped {
				t.Errorf("GOFLAGS=%q: %s kept out of the cache %v, want %v", flags, kind, got, stamped)
			}
		}
	}
}

// TestTestKeyLeavesOutJksOwn: how the one jk command answers, its remote cache and jk's own secrets
// are not in a Go test step's key; the variables that name the person's places are, since a test may
// read them.
func TestTestKeyLeavesOutJksOwn(t *testing.T) {
	env := map[string]string{"JK_AGENT": "1", "JK_CACHE_REMOTE": "http://cache", "JK_CACHE_REMOTE_WRITE": "1", "JK_REPO_CENTRAL_TOKEN": "x",
		"HOME": "/h", "JK_HOME": "/h/.jk", "CI": "true"}
	res, _ := planFixtureEnv(t, "test", nil, "", env, nil)
	vars := inputPaths(actionByID(res, "planmod:go:test"), "env")
	for _, n := range []string{"JK_AGENT", "JK_CACHE_REMOTE", "JK_CACHE_REMOTE_WRITE", "JK_REPO_CENTRAL_TOKEN"} {
		if slices.Contains(vars, n) {
			t.Errorf("%s is keyed: %v", n, vars)
		}
	}
	for _, n := range []string{"HOME", "JK_HOME", "CI"} {
		if !slices.Contains(vars, n) {
			t.Errorf("%s is not keyed: %v", n, vars)
		}
	}
}

// TestExecutablesAreKeyedOnTheirPaths: a step that keeps an executable replays in another checkout only
// when the executable does not name the first. What the go command links in two checkouts is read:
// without -trimpath it names the sources' directory, with it only where a #cgo line writes it in. The compile log and the tests' results hold
// no path of the kind and always replay.
func TestExecutablesAreKeyedOnTheirPaths(t *testing.T) {
	plain := map[string]string{
		"app/go.mod":    "module ex/app\n\ngo 1.25\n",
		"app/main.go":   "package main\n\nimport \"runtime\"\n\nfunc main() { _, f, _, _ := runtime.Caller(0); print(f) }\n",
		"app/x_test.go": "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
	}
	rpath := maps.Clone(plain)
	rpath["app/main.go"] = "package main\n\n// #cgo LDFLAGS: -L${SRCDIR}/lib -Wl,-rpath,${SRCDIR}/lib\n// int g(void);\nimport \"C\"\n\nfunc main() { print(C.g()) }\n"
	rpath["app/g.c"] = "int g(void) { return 7; }\n"
	searched := maps.Clone(rpath)
	searched["app/main.go"] = strings.Replace(rpath["app/main.go"], " -Wl,-rpath,${SRCDIR}/lib", "", 1)
	const trim, off = `{"go":{"trimpath":true}}`, `{"go":{"cgo":false}}`
	for _, c := range []struct {
		name, tables string
		tree         map[string]string
		env          map[string]string
		cc, shared   bool
	}{
		{name: "as written", tree: plain, tables: off},
		{name: "no symbols", tree: plain, tables: off, env: map[string]string{"GOFLAGS": "-ldflags=-s -ldflags=-w"}},
		{name: "trimpath", tree: plain, tables: trim, shared: true},
		{name: "GOFLAGS=-trimpath", tree: plain, tables: off, env: map[string]string{"GOFLAGS": "-trimpath"}, shared: true},
		{name: "GOFLAGS=-trimpath=false", tree: plain, tables: off, env: map[string]string{"GOFLAGS": "-trimpath=false"}},
		{name: "trimpath and a directory to search", tree: searched, tables: trim, cc: true, shared: true},
		{name: "trimpath and a run path", tree: rpath, tables: trim, cc: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.cc {
				if _, err := exec.LookPath("gcc"); err != nil || runtime.GOOS != "linux" {
					t.Skip("needs gcc on Linux")
				}
			}
			p, inst := realPack(t)
			env := maps.Clone(c.env)
			if env == nil {
				env = map[string]string{}
			}
			for _, n := range []string{"PATH", "HOME", "USERPROFILE", "LOCALAPPDATA", "SystemRoot", "GOCACHE", "GOENV"} {
				if v := os.Getenv(n); v != "" {
					env[n] = v
				}
			}
			type made struct {
				key             string
				kept, namesHere bool
			}
			make := func(verb, root string) map[string]made {
				t.Helper()
				dir := filepath.Join(root, "app")
				if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: root, Member: "app", Dir: dir, Tables: json.RawMessage(c.tables)}); err != nil {
					t.Fatal(err)
				}
				res, err := p.plan(context.Background(), protocol.PlanParams{Root: root, Verb: verb, Env: env,
					Members: []protocol.PlanInput{{Member: "app", Dir: dir}}, Platform: *inst.Platform})
				if err != nil || len(res.Diagnostics) > 0 {
					t.Fatalf("%v %+v", err, res.Diagnostics)
				}
				out := map[string]made{}
				for _, a := range res.Actions {
					m := made{key: keyOf(t, &a, dir)}
					if i := slices.IndexFunc(a.Outputs, func(o protocol.OutputDecl) bool { return o.Name == "bin" }); i >= 0 {
						to := map[string]string{"log": filepath.Join(t.TempDir(), "log"), "bin": filepath.Join(t.TempDir(), "bin")}
						if code, text := runExec(t, a, inst.Home, dir, to); code != 0 {
							t.Fatalf("%s: %s", a.ID, text)
						}
						if a.Outputs[i].Kind == "dir" {
							to["bin"] = filepath.Join(to["bin"], exeName("app"))
						}
						text, err := os.ReadFile(to["bin"])
						if err != nil {
							t.Fatal(err)
						}
						// Past the links and short names a temporary directory's path may have.
						here := filepath.Join(filepath.Base(filepath.Dir(root)), filepath.Base(root), "app")
						m.kept, m.namesHere = true, bytes.Contains(text, []byte(here)) || bytes.Contains(text, []byte(filepath.ToSlash(here)))
					}
					out[a.Kind] = m
				}
				return out
			}
			one, two := t.TempDir(), t.TempDir()
			writeAll(t, one, c.tree)
			writeAll(t, two, c.tree)
			for _, verb := range []string{"build", "run", "compile", "test"} {
				a, b := make(verb, one), make(verb, two)
				for kind := range a {
					names := a[kind].namesHere && b[kind].namesHere
					if want := a[kind].kept && !c.shared; names != want {
						t.Errorf("jk %s, %s: the executable names its checkout: %v, want %v", verb, kind, names, want)
					}
					if same := a[kind].key == b[kind].key; same == names {
						t.Errorf("jk %s, %s: one key %v, want %v\n%s\n%s", verb, kind, same, !names, a[kind].key, b[kind].key)
					}
				}
			}
		})
	}
}
