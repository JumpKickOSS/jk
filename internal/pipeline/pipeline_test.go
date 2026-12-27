package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

func TestVersionOf(t *testing.T) {
	for in, want := range map[string]string{
		"1.27.3-linux-amd64": "1.27.3",
		"temurin-25.0.4":     "25.0.4",
		"nightly":            "nightly",
	} {
		if got := versionOf(in); got != want {
			t.Errorf("versionOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPriceModelMedian(t *testing.T) {
	pm := priceModel{walls: map[string][]int64{".\x00go:build": {300, 100, 200}}}
	n := &sched.Node{ID: ".:go:build"}
	if d, ok := pm.Price(n); ok {
		t.Errorf("a node without a planned action priced %v", d)
	}
	pm.walls[".:go:build"] = pm.walls[".\x00go:build"]
	if d, ok := pm.Price(n); !ok || d != 200*time.Millisecond {
		t.Errorf("price %v %v, want the median 200ms", d, ok)
	}
}

// writeFiles lays files out under root.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSelectMembers(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":           "name = \"ws\"\n[workspace]\nmembers = [\"lib\", \"app\", \"tools\"]\n[uses]\n",
		"lib/go.mod":        "module example.com/lib\n\ngo 1.25\n",
		"lib/inner/x.go":    "package inner\n",
		"app/go.mod":        "module example.com/app\n\ngo 1.25\n",
		"app/jk.toml":       "[uses]\nlib = \"library\"\n",
		"tools/go.mod":      "module example.com/tools\n\ngo 1.25\n",
		"tools/cmd/t/t.go":  "package main\n",
		"lib/inner/deep/.k": "",
	})
	claims, err := workspace.ClaimsFromDescriptors(nil, gopack.New(gopack.Options{}).Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
	if err != nil {
		t.Fatal(err)
	}
	at := func(rel string) workspace.Location {
		d := filepath.Join(root, filepath.FromSlash(rel))
		return workspace.Location{Start: d, Root: root, Member: w.MemberAt(d)}
	}
	tests := []struct {
		name     string
		loc      workspace.Location
		specs    []string
		want     []string
		restrict []string
		err      bool
	}{
		{"root: every member", at("."), nil, []string{"lib", "app", "tools"}, nil, false},
		{"in a member: it and what it uses", at("app"), nil, []string{"lib", "app"}, nil, false},
		{"selector", at("."), []string{"tools"}, []string{"tools"}, nil, false},
		{"selector adds dependencies", at("."), []string{"app"}, []string{"lib", "app"}, nil, false},
		{"a directory in a member", at("."), []string{"lib/inner"}, []string{"lib"}, []string{"./inner/..."}, false},
		{"a directory relative to the start", at("tools"), []string{"cmd/t"}, []string{"tools"}, []string{"./cmd/t/..."}, false},
		{"nothing matches", at("."), []string{"nope"}, nil, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			picked, restrict, err := selectMembers(w, tt.loc, tt.specs)
			if (err != nil) != tt.err {
				t.Fatalf("err %v", err)
			}
			if tt.err {
				return
			}
			got := w.Graph().Closure(picked)
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tt.want))
			if !slices.Equal(got, want) || !slices.Equal(restrict, tt.restrict) {
				t.Errorf("got %v %v, want %v %v", got, restrict, want, tt.restrict)
			}
		})
	}
}

// What uses a member is found through a loop, and past an id no member has.
func TestMemberUses(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":        "name = \"ws\"\n[workspace]\nmembers = [\"lib\", \"kit\", \"app\", \"top\", \"other\"]\n",
		"lib/go.mod":     "module example.com/lib\n\ngo 1.25\n",
		"kit/go.mod":     "module example.com/kit\n\ngo 1.25\n",
		"app/go.mod":     "module example.com/app\n\ngo 1.25\n",
		"top/go.mod":     "module example.com/top\n\ngo 1.25\n",
		"top/jk.toml":    "[uses]\napp = \"library\"\n",
		"other/go.mod":   "module example.com/other\n\ngo 1.25\n",
		"other/other.go": "package other\n",
	})
	claims, err := workspace.ClaimsFromDescriptors(nil, gopack.New(gopack.Options{}).Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
	if err != nil {
		t.Fatal(err)
	}
	uses := usesOf(w, map[string][]string{"lib": {"kit"}, "kit": {"lib"}, "app": {"@gone", "lib"}, "gone": {"lib"}})
	if got := uses.users("lib"); !slices.Equal(got, []string{"kit", "app", "top"}) {
		t.Errorf("lib is used by %v", got)
	}
	if got := uses.closure("top"); !slices.Equal(got, []string{"top", "app", "lib", "kit"}) {
		t.Errorf("top uses %v", got)
	}

	// Members are together where one uses both (top: app and kit), and apart only once every pack has
	// said what its member uses.
	reported := map[string][]string{"lib": {"kit"}, "kit": nil, "app": {"lib"}, "top": nil}
	if apartIn(w, reported) != nil {
		t.Error("apart is told while what other uses is not known")
	}
	reported["other"] = nil
	apart := apartIn(w, reported)
	for _, c := range []struct {
		a, b string
		want bool
	}{{"kit", "app", false}, {"top", "lib", false}, {"other", "other", false}, {"other", "lib", true}, {"top", "other", true}} {
		if apart(c.a, c.b) != c.want || apart(c.b, c.a) != c.want {
			t.Errorf("%s and %s apart: %v, want %v", c.a, c.b, !c.want, c.want)
		}
	}
}

// The lock job after an edit resolves the member edited and every member that uses it, and where the
// lock was whole every member of the pack.
func TestRelockMembers(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":      "name = \"ws\"\n[workspace]\nmembers = [\".\", \"lib\", \"app\", \"tools\"]\n",
		"go.mod":       "module example.com/ws\n\ngo 1.25\n",
		"lib/go.mod":   "module example.com/lib\n\ngo 1.25\n",
		"app/go.mod":   "module example.com/app\n\ngo 1.25\n",
		"app/jk.toml":  "[uses]\nlib = \"library\"\n",
		"tools/go.mod": "module example.com/tools\n\ngo 1.25\n",
	})
	claims, err := workspace.ClaimsFromDescriptors(nil, gopack.New(gopack.Options{}).Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		edited string
		whole  bool // the lock was, before the edit
		want   []string
	}{
		{"tools", false, []string{"tools"}},
		{"app", false, []string{"app"}},
		{"lib", false, []string{"lib", "app"}}, // app's lock holds what lib brings it
		{"lib", true, []string{"lib", "app", ".", "tools"}},
	} {
		if got := relockMembers(w, usesOf(w, nil).users(c.edited), c.edited, c.whole); !slices.Equal(got, c.want) {
			t.Errorf("%s edited: %v, want %v", c.edited, got, c.want)
		}
	}
}

func TestOutcomeExitCodes(t *testing.T) {
	steps := map[string]stepRef{"a:test": {test: true}, "a:build": {}}
	tests := []struct {
		name      string
		res       sched.Result
		testFails map[string]int
		sourceErr map[string]bool
		ran, hits int
		cancelled bool
		want      protocol.JobOutcome
	}{
		{"succeeded", sched.Result{Success: true}, nil, nil, 1, 1, false, protocol.JobOutcome{Status: protocol.JobSucceeded}},
		{"all cached", sched.Result{Success: true}, nil, nil, 0, 2, false, protocol.JobOutcome{Status: protocol.JobSucceeded, Noop: "up to date"}},
		{"tests failed", sched.Result{Failed: []string{"a:test"}}, map[string]int{"a:test": 2}, nil, 1, 0, false,
			protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitTestsFailed}},
		{"test step failed without failing tests", sched.Result{Failed: []string{"a:test"}}, nil, nil, 1, 0, false,
			protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitFailed}},
		{"build failed", sched.Result{Failed: []string{"a:build", "a:test"}}, map[string]int{"a:test": 1}, nil, 1, 0, false,
			protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitFailed}},
		// go test ./... compiles every package: a compile error it reports is a failed build,
		// whatever tests failed beside it.
		{"the test step reported a compile error", sched.Result{Failed: []string{"a:test"}}, map[string]int{"a:test": 1}, map[string]bool{"a:test": true}, 1, 0, false,
			protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitFailed}},
		{"cancelled", sched.Result{Cancelled: true}, nil, nil, 0, 0, true, protocol.JobOutcome{Status: protocol.JobCancelled}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &run{steps: steps, testFails: tt.testFails, sourceErrs: tt.sourceErr, ran: tt.ran, hits: tt.hits}
			if r.testFails == nil {
				r.testFails = map[string]int{}
			}
			ctx := context.Background()
			if tt.cancelled {
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			if got := r.outcome(ctx, &tt.res); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("outcome %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestConfigFailureLocatesWorkspaceErrors(t *testing.T) {
	var got []protocol.JobEvent
	o := configFailure(func(e protocol.JobEvent) { got = append(got, e) },
		&workspace.Error{Pos: workspace.Pos{File: "/w/jk.toml", Line: 3, Col: 1}, Msg: "unknown key"})
	if o.ExitCode != protocol.ExitConfig || o.Status != protocol.JobFailed || len(got) != 1 {
		t.Fatalf("%+v %v", o, got)
	}
	d := got[0].(*protocol.DiagnosticEvent).Diagnostic
	if d.Location == nil || d.Location.File != "/w/jk.toml" || d.Location.Line != 3 || d.Message != "unknown key" {
		t.Errorf("diagnostic %+v", d)
	}
	o = configFailure(func(protocol.JobEvent) {}, errors.New("plain"))
	if o.ExitCode != protocol.ExitConfig {
		t.Errorf("plain error %+v", o)
	}
}

// The pipeline opens its stores under the home, takes the packs it is given and finds no
// workspace where there is none.
func TestNewAndNoWorkspace(t *testing.T) {
	home := t.TempDir()
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	if !slices.Equal(p.Packs(), []string{"built"}) {
		t.Errorf("packs %v", p.Packs())
	}
	for _, d := range []string{"cache/cas", "cache/actions", "toolchains", "journal"} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(d))); err != nil {
			t.Errorf("%s: %v", d, err)
		}
	}
	t.Setenv("JK_CEILING_DIRECTORIES", filepath.Dir(home))
	if _, _, err := p.workspace(home); err == nil {
		t.Error("a directory in no workspace was loaded")
	}
	var st protocol.StatusResult
	p.Status(&st)
	if st.Memory.BudgetBytes <= 0 || st.Workers == nil {
		t.Errorf("status %+v", st)
	}
}

// A directory a pack recognises without a jk.toml gets its outputs under jkd's home; once a
// jk.toml appears there (jk import), the next open plans under <root>/target with a new manager
// (ticket JK-PVSP0: the first builds after an import wrote under the home's out/).
func TestOutputRootFollowsTheManifest(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	// The pipeline names a workspace by its real path (macOS's temporary directory is under /var).
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JK_CEILING_DIRECTORIES", filepath.Dir(root))
	marked := fakeInProcess("marked")
	marked.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "marked.build", Role: "marker"}}
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{marked}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	writeFiles(t, root, map[string]string{"marked.build": "x\n"})
	e, _, err := p.workspace(root)
	if err != nil {
		t.Fatal(err)
	}
	_, before := e.current()
	if got := before.OutputRoot(); !strings.HasPrefix(got, home) {
		t.Fatalf("without a jk.toml the outputs go under the home, got %s", got)
	}
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"imported\"\n"})
	e, _, err = p.workspace(root)
	if err != nil {
		t.Fatal(err)
	}
	_, after := e.current()
	if want := filepath.Join(root, "target"); after.OutputRoot() != want {
		t.Fatalf("after the jk.toml appeared the outputs go under %s, want %s", after.OutputRoot(), want)
	}
	if after == before {
		t.Error("the manager chosen before the jk.toml was kept")
	}
	e, _, _ = p.workspace(root)
	if _, again := e.current(); again != after {
		t.Error("an unchanged root replaced its manager again")
	}
}

// Close waits for what the pipeline runs off a call's path and writes under the home: a manager
// retired while a job held its workspace is shut down (its plan cache written, the workspace's
// lock file taken) before Close returns, and nothing is started after. Before, the retirement ran
// on after Close, and a starved test's home was not empty when its cleanup removed it.
func TestCloseWaitsForBackgroundWork(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JK_CEILING_DIRECTORIES", filepath.Dir(root))
	marked := fakeInProcess("marked")
	marked.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "marked.build", Role: "marker"}}
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{marked}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"marked.build": "x\n"})
	e, _, err := p.workspace(root)
	if err != nil {
		t.Fatal(err)
	}
	_, old := e.current()
	// A job holds the workspace: the import's replacement of its manager retires the old one,
	// which is shut down once the job ends.
	if err := e.run.Lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if imp, err := p.managerForImport(protocol.ImportParams{Dir: root}, filepath.Join(root, "marked.build")); err != nil || imp == old {
		t.Fatalf("the import kept the manager (%v)", err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond) // the job ends while Close runs
		e.run.Unlock()
	}()
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	err = old.RegisterInProcess(pack.InProcess{Pack: "marked", Host: serveNothing{}.Serve})
	if !errors.Is(err, pack.ErrShutDown) {
		t.Errorf("Close returned before the retired manager was shut down (register: %v)", err)
	}
	for _, c := range []struct {
		name  string
		start func(f func()) bool
	}{
		{"background work", p.goBackground},
	} {
		ran := make(chan struct{}, 1)
		if c.start(func() { ran <- struct{}{} }) {
			t.Errorf("%s started after Close", c.name)
		}
		select {
		case <-ran:
			t.Errorf("%s ran after Close", c.name)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// An import that writes the jk.toml of the directory it reads runs on a manager planning under the
// tree the workspace will have, so the first build after it keeps that manager and its pack hosts
// (the import's warm JVM) instead of replacing them (JK-T5W0C: every first build after jk import
// restarted the Java pack host and resolved on a cold JVM). A dry run, or an import whose jk.toml
// did not appear, leaves the outputs under the home.
func TestImportRunsOnTheBuildsManager(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JK_CEILING_DIRECTORIES", filepath.Dir(root))
	marked := fakeInProcess("marked")
	marked.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "marked.build", Role: "marker"}}
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{marked}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	writeFiles(t, root, map[string]string{"marked.build": "x\n"})
	source := filepath.Join(root, "marked.build")

	dry, err := p.managerForImport(protocol.ImportParams{Dir: root, DryRun: true}, source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dry.OutputRoot(), home) {
		t.Fatalf("a dry run moved the outputs to %s", dry.OutputRoot())
	}
	imp, err := p.managerForImport(protocol.ImportParams{Dir: root}, source)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "target"); imp.OutputRoot() != want {
		t.Fatalf("the import plans under %s, want %s", imp.OutputRoot(), want)
	}
	if again, _ := p.managerForImport(protocol.ImportParams{Dir: root}, source); again != imp {
		t.Error("a second import replaced the manager again")
	}
	// The import wrote no jk.toml (it failed): what follows it moves the workspace back.
	p.settleOutputRoot(imp)
	e, _, err := p.workspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, m := e.current(); m == imp || !strings.HasPrefix(m.OutputRoot(), home) {
		t.Fatalf("without a jk.toml the next job plans under %s on the import's manager", m.OutputRoot())
	}
	imp, err = p.managerForImport(protocol.ImportParams{Dir: root}, source)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"imported\"\n"})
	p.settleOutputRoot(imp) // the import wrote its jk.toml: nothing to settle
	e, _, err = p.workspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, build := e.current(); build != imp {
		t.Error("the build after the import replaced the import's manager (its pack hosts restart)")
	}
	// An import that writes its manifest elsewhere (--out) does not move the tree.
	writeFiles(t, filepath.Join(root, "other"), map[string]string{"marked.build": "x\n"})
	other := filepath.Join(root, "other")
	if err := os.Remove(filepath.Join(root, "jk.toml")); err != nil {
		t.Fatal(err)
	}
	m, err := p.managerForImport(protocol.ImportParams{Dir: other, Out: filepath.Join(home, "x.toml")}, filepath.Join(other, "marked.build"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(m.OutputRoot(), filepath.Join("other", "target")) {
		t.Errorf("an import writing elsewhere moved the outputs to %s", m.OutputRoot())
	}
}

// TestImportBesideSeveralBuildTools: a directory holding two tools' build files is one `jk build`
// refuses when both wrappers are there or neither (the person chooses with a jk.toml); jk import
// is how that jk.toml is written, so it is never stopped by that rule. A file named is imported
// whatever else is there; with no file named the import reads the file of the tool the wrapper
// rule picks, and where it picks none the refusal is the import's own, naming the choices.
func TestImportBesideSeveralBuildTools(t *testing.T) {
	home, base := t.TempDir(), t.TempDir()
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JK_CEILING_DIRECTORIES", base)
	importer := fakeInProcess("importer")
	importer.Descriptor.Methods = []string{"project/import"}
	importer.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "pom.xml", Role: "import"}, {Pattern: "build.gradle*", Role: "import"}, {Pattern: "settings.gradle*", Role: "import"}}
	maven := fakeInProcess("maven")
	maven.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "pom.xml", Role: "build"}, {Pattern: "mvnw", Role: "wrapper"}, {Pattern: "mvnw.cmd", Role: "wrapper"}}
	gradle := fakeInProcess("gradle")
	gradle.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "settings.gradle*", Role: "build"}, {Pattern: "build.gradle*", Role: "build"}, {Pattern: "gradlew", Role: "wrapper"}, {Pattern: "gradlew.bat", Role: "wrapper"}}
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{importer, maven, gradle}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	both := []string{"pom.xml", "build.gradle", "settings.gradle"}
	cases := []struct {
		name    string
		files   []string
		source  string   // the file named on the command line, or ""
		want    string   // the file imported, or "" for a refusal
		refusal []string // what the refusal says
	}{
		{"both wrappers, pom named", append(both, "mvnw", "gradlew"), "pom.xml", "pom.xml", nil},
		{"both wrappers, gradle build named", append(both, "mvnw", "gradlew"), "build.gradle", "build.gradle", nil},
		{"both wrappers, settings named", append(both, "mvnw", "gradlew"), "settings.gradle", "settings.gradle", nil},
		{"neither wrapper, pom named", both, "pom.xml", "pom.xml", nil},
		{"both wrappers, no file", append(both, "mvnw", "gradlew"), "", "",
			[]string{"each with its wrapper", "jk import pom.xml", "jk import build.gradle", "pom.xml (maven)", "build.gradle (gradle)"}},
		{"neither wrapper, no file", both, "", "",
			[]string{"no wrapper of any", "jk import pom.xml", "jk import build.gradle"}},
		{"kotlin script, no file", []string{"pom.xml", "build.gradle.kts", "settings.gradle.kts"}, "", "",
			[]string{"jk import pom.xml", "jk import build.gradle.kts"}},
		{"maven wrapper alone, no file", append(both, "mvnw"), "", "pom.xml", nil},
		{"gradle wrapper alone, no file", append(both, "gradlew"), "", "build.gradle", nil},
		{"gradle wrapper alone, pom named", append(both, "gradlew"), "pom.xml", "pom.xml", nil},
		{"one tool, no wrapper, no file", []string{"pom.xml"}, "", "pom.xml", nil},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(base, fmt.Sprint(i))
			files := map[string]string{}
			for _, f := range c.files {
				files[f] = "x\n"
			}
			writeFiles(t, dir, files)
			in := protocol.ImportParams{Dir: dir}
			if c.source != "" {
				in.Source = filepath.Join(dir, c.source)
			}
			_, source, err := p.importer(in)
			if c.want == "" {
				if err == nil {
					t.Fatalf("imported %s; want a refusal", source)
				}
				for _, w := range c.refusal {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("refusal %q lacks %q", err, w)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			if want := filepath.Join(dir, c.want); source != want {
				t.Fatalf("imports %s, want %s", source, want)
			}
			// The import gets the pack manager it runs on: the directory's tools do not stop it.
			if _, err := p.managerForImport(in, source); err != nil {
				t.Fatalf("no manager for the import: %v", err)
			}
		})
	}
	// jk build in a directory of both tools and both wrappers is still refused.
	if _, _, err := p.workspace(filepath.Join(base, "0")); err == nil || !strings.Contains(err.Error(), "each with its wrapper") {
		t.Errorf("the build's rule changed: %v", err)
	}
}

// A workspace reached through a link and by its own path is one workspace: one entry, one
// manager, one root, the real one (ticket JK-JM8HX: on macOS, whose temporary directory is under
// the /var link, a build through one spelling recorded facts a refactor asked under the other did
// not find).
func TestWorkspaceThroughALinkIsTheSameWorkspace(t *testing.T) {
	home, base := t.TempDir(), t.TempDir()
	real := filepath.Join(base, "real")
	link := filepath.Join(base, "link")
	writeFiles(t, real, map[string]string{"jk.toml": "name = \"linked\"\n", "sub/x.txt": "x\n"})
	osfiletest.DirLink(t, real, link)
	t.Setenv("JK_CEILING_DIRECTORIES", base)
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	byLink, locLink, err := p.workspace(filepath.Join(link, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	byReal, locReal, err := p.workspace(real)
	if err != nil {
		t.Fatal(err)
	}
	if byLink != byReal {
		t.Error("the link and the real path opened two workspaces")
	}
	want, err := osfile.EvalLinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if locLink.Root != want || locReal.Root != want {
		t.Errorf("roots %q and %q, want the real path %q", locLink.Root, locReal.Root, want)
	}
	if locLink.Start != filepath.Join(want, "sub") {
		t.Errorf("start %q, want it under the real root", locLink.Start)
	}
	_, m1 := byLink.current()
	_, m2 := byReal.current()
	if m1 != m2 {
		t.Error("two managers (two pack hosts) for one workspace")
	}
}

// An install of a kind drops the binder's memos of that kind, so a soft request a newer line
// served binds again to the install that now fits it (ticket JK-SXAGQ); other kinds keep theirs.
func TestToolchainInstallForgetsTheKindsBindings(t *testing.T) {
	p, err := New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	key := func(kind string) string { return strings.Join([]string{"java", kind, "17", "false", "", ""}, "\x00") }
	p.bindings[key("jdk")] = protocol.BoundToolchain{Toolchain: "toolchain:jdk:temurin-25", Home: t.TempDir()}
	p.bindings[key("node")] = protocol.BoundToolchain{Toolchain: "toolchain:node:22", Home: t.TempDir()}
	p.unbound[key("jdk")] = 1
	p.forgetBindings("jdk")
	if _, ok := p.bindings[key("jdk")]; ok {
		t.Error("the jdk binding was kept")
	}
	if _, ok := p.unbound[key("jdk")]; ok {
		t.Error("the jdk request stays unbound")
	}
	if _, ok := p.bindings[key("node")]; !ok {
		t.Error("another kind's binding was dropped")
	}
}

// A build keeps going past a failure unless asked to fail fast: independent members' failures
// all reach one verdict (an agent fixed them one build each when the first failure stopped the
// rest).
func TestSchedModeKeepsGoingByDefault(t *testing.T) {
	cases := []struct {
		name string
		req  protocol.BuildRequest
		want sched.Mode
	}{
		{"default", protocol.BuildRequest{}, sched.KeepGoing},
		{"a test run", protocol.BuildRequest{TestOnly: true, Tests: &protocol.TestSelection{Failures: "report"}}, sched.KeepGoing},
		{"asked to fail fast", protocol.BuildRequest{FailFast: true}, sched.FailFast},
	}
	for _, c := range cases {
		if got := schedMode(c.req); got != c.want {
			t.Errorf("%s: mode %v, want %v", c.name, got, c.want)
		}
	}
}

// The outcome names the check stage's steps that passed (the steps checked is called for, run or
// from the cache) by their kinds' labels, else the kind's name, once each and sorted; a step of
// another stage is not named.
func TestOutcomeNamesTheChecksThatRan(t *testing.T) {
	p := &Pipeline{descs: []protocol.Descriptor{{StepKinds: []protocol.StepKindDecl{
		{Kind: "x:types", Label: "type-check", Stage: "check"}, {Kind: "y:vet", Label: "vet", Stage: "check"},
		{Kind: "y:lint", Label: "lint", Stage: "check"}, {Kind: "y:build", Label: "build", Stage: "compile"},
	}}}}
	r := &run{p: p, testFails: map[string]int{}}
	for _, ref := range []stepRef{
		{member: "a", kind: "y:vet", stage: "check"}, {member: "b", kind: "x:types", stage: "check"},
		{member: "c", kind: "y:vet", stage: "check"}, {member: "a", kind: "y:build", stage: "compile"},
		{member: "a", kind: "z:fmt", stage: "check"},
	} {
		r.checked(ref)
	}
	got := r.outcome(context.Background(), &sched.Result{Success: true})
	if want := []string{"fmt", "type-check", "vet"}; !reflect.DeepEqual(got.Checks, want) {
		t.Errorf("checks %v, want %v", got.Checks, want)
	}
}

// CheckSteps is the check kinds a workspace's full check plans that a build may skip: the Go
// pack's vet for a workspace of it, unless every member of it turns vet off ([go] vet = false, in
// its jk.toml or its root's); never a kind not declared so, or one not of stage check.
func TestCheckSteps(t *testing.T) {
	gomod := "module example.com/m\n\ngo 1.25\n"
	goDesc := gopack.New(gopack.Options{}).Descriptor()
	for _, tc := range []struct {
		name  string
		files map[string]string
		descs []protocol.Descriptor
		want  map[string]string
	}{
		{"a Go project: vet", map[string]string{"go.mod": gomod}, []protocol.Descriptor{goDesc}, map[string]string{"go:vet": "vet"}},
		{"vet = true: vet", map[string]string{"go.mod": gomod, "jk.toml": "[go]\nvet = true\n"}, []protocol.Descriptor{goDesc}, map[string]string{"go:vet": "vet"}},
		{"vet = false: none", map[string]string{"go.mod": gomod, "jk.toml": "[go]\nvet = false\n"}, []protocol.Descriptor{goDesc}, map[string]string{}},
		{"vet = false at the root, a member inherits it: none",
			map[string]string{"jk.toml": "[workspace]\nmembers = [\"a\"]\n[go]\nvet = false\n", "a/go.mod": gomod}, []protocol.Descriptor{goDesc}, map[string]string{}},
		{"one member of two turns it off: vet, the other plans it",
			map[string]string{"jk.toml": "[workspace]\nmembers = [\"a\", \"b\"]\n", "a/go.mod": gomod, "a/jk.toml": "[go]\nvet = false\n", "b/go.mod": "module example.com/b\n\ngo 1.25\n"},
			[]protocol.Descriptor{goDesc}, map[string]string{"go:vet": "vet"}},
		{"a kind not declared so: none", map[string]string{"go.mod": gomod},
			[]protocol.Descriptor{{Pack: goDesc.Pack, StepKinds: []protocol.StepKindDecl{{Kind: "go:vet", Label: "vet", Stage: "check"}}}}, map[string]string{}},
		{"declared so but not of stage check: none", map[string]string{"go.mod": gomod},
			[]protocol.Descriptor{{Pack: goDesc.Pack, StepKinds: []protocol.StepKindDecl{{Kind: "go:fmt", Stage: "compile", CheckDefault: true}}}}, map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, tc.files)
			claims, err := workspace.ClaimsFromDescriptors(nil, goDesc)
			if err != nil {
				t.Fatal(err)
			}
			w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
			if err != nil {
				t.Fatal(err)
			}
			p := &Pipeline{descs: tc.descs}
			if got := checkSteps(tc.descs, w, p.kindLabel); !maps.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
