package pack

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/protocol"
)

func TestGlobFiles(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"src/a.txt", "src/b.go", "src/x/c.txt", "src/x/y/d.txt", "top.txt", "other/e.txt"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.txt", filepath.Join(root, "src", "link.txt")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		pattern string
		want    []string
		exclude []string
		skip    string
	}{
		{pattern: "src/*.txt", want: []string{"src/a.txt", "src/link.txt"}},
		{pattern: "**/*.txt", exclude: []string{"src/x/**"}, want: []string{"other/e.txt", "src/a.txt", "src/link.txt", "top.txt"}},
		{pattern: "**/*.txt", exclude: []string{"**/link.txt", "other"}, want: []string{"src/a.txt", "src/x/c.txt", "src/x/y/d.txt", "top.txt"}},
		{pattern: "**/*.txt", skip: "src/x", want: []string{"other/e.txt", "src/a.txt", "src/link.txt", "top.txt"}},
		{pattern: "src/**/*.txt", want: []string{"src/a.txt", "src/link.txt", "src/x/c.txt", "src/x/y/d.txt"}},
		{pattern: "**/*.txt", want: []string{"other/e.txt", "src/a.txt", "src/link.txt", "src/x/c.txt", "src/x/y/d.txt", "top.txt"}},
		{pattern: "src/x/**", want: []string{"src/x/c.txt", "src/x/y/d.txt"}},
		{pattern: "top.txt", want: []string{"top.txt"}},
		{pattern: "top.txt/**", want: []string{"top.txt"}}, // a file or a directory: a pack need not ask which
		{pattern: "absent/**"},
		{pattern: "missing/*.txt"},
		{pattern: "src/?.go", want: []string{"src/b.go"}},
	}
	for _, c := range cases {
		var skip map[string]bool
		if c.skip != "" {
			skip = map[string]bool{filepath.Join(root, filepath.FromSlash(c.skip)): true}
		}
		got, err := globFiles(root, c.pattern, c.exclude, skip)
		if err != nil {
			t.Fatalf("%s: %v", c.pattern, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %v, want %v", c.pattern, got, c.want)
		}
	}
}

func TestDigestPathTree(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, d := range []string{a, b} {
		_ = os.MkdirAll(filepath.Join(d, "x"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "x", "f"), []byte("1"), 0o644)
		_ = os.WriteFile(filepath.Join(d, "g"), []byte("2"), 0o644)
	}
	_ = os.MkdirAll(filepath.Join(b, "empty"), 0o755) // empty dirs are not content
	da, fa, _ := digestPath(a)
	db, _, _ := digestPath(b)
	if da != db || len(fa) != 2 {
		t.Fatalf("same trees digest differently: %s %s %v", da, db, fa)
	}
	_ = os.Rename(filepath.Join(b, "g"), filepath.Join(b, "h"))
	if dc, _, _ := digestPath(b); dc == da {
		t.Fatal("a rename does not change the tree digest")
	}
}

// A file's digest is remembered under its size and mtime: an edit that moves either is seen, and a
// file written within the racy window is hashed again next time rather than trusted.
func TestSumFileRemembersByStamp(t *testing.T) {
	f := filepath.Join(t.TempDir(), "f")
	old := time.Now().Add(-time.Hour)
	// A write is racy until its change time (which Chtimes cannot set back) is older than the
	// window: a short window lets the test step past it.
	defer filesum.SetRacyWindow(50 * time.Millisecond)()
	write := func(body string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
		if at.Before(time.Now().Add(-time.Minute)) {
			time.Sleep(2 * filesum.RacyWindow())
		}
	}
	sum := func() string {
		t.Helper()
		d, _, err := digestPath(f)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	write("one", old)
	d1 := sum()
	if _, ok := filesum.Load(f); !ok {
		t.Fatal("an old file's digest is not remembered")
	}
	write("two", old.Add(time.Second)) // same size, new mtime
	if d2 := sum(); d2 == d1 {
		t.Fatal("an edit that moved the mtime kept the old digest")
	}
	// Fresh: racy. A digest is kept when the hash ends (or a settle pass runs) more than the window
	// after the file's last write, so "just now" means the check came within the window of the
	// write. On a loaded Windows host the write, stat and hash took 115 ms, past the 50 ms window,
	// and the digest was rightly kept (JK-77EQ7). The window is a second here, and an attempt
	// counts only when the check came within it of the write: then the stamp was racy at every
	// moment the memo could have kept it, and a remembered digest is a fault.
	defer filesum.SetRacyWindow(time.Second)()
	for attempt := 1; ; attempt++ {
		at := time.Now()
		write("three", at)
		d3 := sum()
		_, ok := filesum.Load(f)
		if time.Since(at) > filesum.RacyWindow() {
			if attempt == 5 {
				t.Fatalf("five writes and hashes each took longer than the %v window", filesum.RacyWindow())
			}
			continue
		}
		if ok {
			t.Fatal("a file written just now was remembered")
		}
		if d3 == d1 {
			t.Fatal("a size change kept the old digest")
		}
		break
	}
}

func TestReadDescriptor(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"good", `{"pack":"java","host":{"argv":["${toolchain}/bin/java","-Xmx${memoryMiB}m","-jar","${pack}/host.jar"],"toolchain":"jdk","memory":{"defaultBytes":536870912},"idleMs":1000}}`, ""},
		{"unknown field", `{"pack":"java","host":{"argv":["x"]},"extra":1}`, "unknown field"},
		{"bad name", `{"pack":"Java","host":{"argv":["x"]}}`, "lower-case"},
		{"no argv", `{"pack":"java","host":{}}`, "argv"},
		{"bad substitution", `{"pack":"java","host":{"argv":["${home}/x"]}}`, "${home}"},
		{"toolchain kind missing", `{"pack":"java","host":{"argv":["${toolchain}/x"]}}`, "host.toolchain"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "java")
			_ = os.MkdirAll(dir, 0o755)
			p := filepath.Join(dir, DescriptorFile)
			_ = os.WriteFile(p, []byte(c.body), 0o644)
			d, err := ReadDescriptor(p)
			if c.want == "" {
				if err != nil || d.Dir != dir || d.Host.Memory.DefaultBytes != 536870912 {
					t.Fatalf("%+v %v", d, err)
				}
				found, err := Find([]string{filepath.Dir(dir)}, "")
				if err != nil || len(found.Packs) != 1 || found.Packs[0].Pack != "java" {
					t.Fatalf("Find: %+v %v", found, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

// Which pack stands where several have one name, and what is said of the ones that do not load.
func TestFind(t *testing.T) {
	const good = `{"pack":"txt","host":{"argv":["x"]}}`
	speaking := func(contract string) string {
		return `{"contract":"` + contract + `","pack":"txt","version":"1","depth":"own","resolution":"none"}`
	}
	for _, c := range []struct {
		name  string
		files map[string]string // below the root: dev, local-packs, packs
		load  string            // the directory txt is loaded from
		why   []string          // else what is said
	}{
		{"the person's own", map[string]string{"local-packs/txt/pack.json": good}, "local-packs/txt", nil},
		{"named on purpose, before every other", map[string]string{"dev/txt/pack.json": good, "local-packs/txt/pack.json": good, "packs/txt/pack.json": good}, "dev/txt", nil},
		{"the release's own twice", map[string]string{"beside/txt/pack.json": good, "packs/txt/pack.json": good}, "beside/txt", nil},
		{"a person's and the release's", map[string]string{"local-packs/txt/pack.json": good, "packs/txt/pack.json": good}, "",
			[]string{"local-packs/txt and ", "packs/txt are all named txt", "none of them is loaded", "give yours another name"}},
		{"two of a person's", map[string]string{"local-packs/a/pack.json": good, "local-packs/b/pack.json": good}, "", []string{"local-packs/a and ", "local-packs/b are all named txt"}},
		{"of an older contract", map[string]string{"local-packs/txt/pack.json": `{"pack":"txt","describe":"d.json","host":{"argv":["x"]},"gone":1}`, "local-packs/txt/d.json": speaking("pack/3")}, "",
			[]string{"the txt pack in ", "local-packs/txt is not loaded", "speaks contract pack/3; this jkd speaks " + protocol.ContractVersion, "its author must rebuild it for " + protocol.ContractVersion}},
		{"of a newer contract", map[string]string{"local-packs/txt/pack.json": `{"pack":"txt","describe":"d.json","host":{"argv":["x"]}}`, "local-packs/txt/d.json": speaking("pack/99")}, "",
			[]string{"speaks contract pack/99", "it needs a newer jk (`jk self update`)"}},
		{"not read, though a later one could be", map[string]string{"dev/txt/pack.json": "{", "packs/txt/pack.json": good}, "", []string{"the txt pack in ", "dev/txt is not loaded: "}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for f, text := range c.files {
				f = filepath.Join(root, filepath.FromSlash(f))
				if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(text), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
			var dirs []string
			for _, d := range []string{"dev", LocalDir, "beside", "packs"} {
				dirs = append(dirs, filepath.Join(root, d))
			}
			found, err := Find(dirs, filepath.Join(root, LocalDir))
			if err != nil || len(found.Packs)+len(found.Refused) != 1 {
				t.Fatalf("%+v, %v", found, err)
			}
			if c.load != "" {
				if len(found.Packs) != 1 || found.Packs[0].Dir != filepath.Join(root, filepath.FromSlash(c.load)) {
					t.Errorf("%+v, want it from %s", found, c.load)
				}
				return
			}
			if len(found.Refused) != 1 || found.Refused[0].Pack != "txt" {
				t.Fatalf("%+v", found)
			}
			for _, w := range c.why {
				if !strings.Contains(filepath.ToSlash(found.Refused[0].Why), w) {
					t.Errorf("%q lacks %q", found.Refused[0].Why, w)
				}
			}
		})
	}
}

func TestLaunchSubstitutions(t *testing.T) {
	v := launchVals{pack: "/packs/java", toolchain: "/jdks/25", memoryBytes: 768 << 20, tmp: "/home/state/tmp/jkd-1"}
	got := v.argv([]string{"${toolchain}/bin/java", "-Dtmp=${tmp}", "-Xmx${memoryMiB}m", "-Dbudget=${memoryBytes}", "${pack}/host.jar", "${other}"})
	want := []string{"/jdks/25/bin/java", "-Dtmp=/home/state/tmp/jkd-1", "-Xmx768m", "-Dbudget=805306368", "/packs/java/host.jar", "${other}"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv %v", got)
	}
	env := v.environ([]string{"PATH=/bin", "JK_MEMORY_BUDGET_BYTES=1", "K=old"}, map[string]string{"K": "${memoryMiB}"})
	want = []string{"PATH=/bin", "K=768", protocol.MemoryBudgetEnv + "=805306368"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("env %v", env)
	}
}

// host.argsEnv: the named variable of jkd's environment adds its words to the host's launch before
// argsBefore (a diagnostic switch); unset or blank, the launch is the descriptor's.
func TestHostArgsEnv(t *testing.T) {
	argv := []string{"java", "-Xlog:disable", "-cp", "lib/*", "Main"}
	if got := withExtraArgs(argv, "  -XX:NativeMemoryTracking=summary   -Xlog:gc*:file=g.log ", "-cp"); !reflect.DeepEqual(got,
		[]string{"java", "-Xlog:disable", "-XX:NativeMemoryTracking=summary", "-Xlog:gc*:file=g.log", "-cp", "lib/*", "Main"}) {
		t.Errorf("before -cp: %v", got)
	}
	if got := withExtraArgs(argv, "-v", "--absent"); !reflect.DeepEqual(got, append(append([]string{}, argv...), "-v")) {
		t.Errorf("no anchor: %v", got)
	}
	if got := withExtraArgs(argv, " \t", "-cp"); !reflect.DeepEqual(got, argv) {
		t.Errorf("blank: %v", got)
	}
	if got := envLookup([]string{"A=1", "JK_X=a b", "JK_X=c"}, "JK_X"); got != "c" {
		t.Errorf("envLookup = %q", got)
	}
	var d Descriptor
	if err := json.Unmarshal([]byte(`{"pack":"java","host":{"argv":["x"],"argsEnv":"JK_PACK_HOST_JVM_ARGS","argsBefore":"-cp"}}`), &d); err != nil ||
		d.Host.ArgsEnv != "JK_PACK_HOST_JVM_ARGS" || d.Host.ArgsBefore != "-cp" {
		t.Errorf("descriptor: %+v %v", d.Host, err)
	}
}

func TestValidateDescriptor(t *testing.T) {
	good := protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "go", Depth: "intercept", Resolution: "lock-adapter",
		StepKinds: []protocol.StepKindDecl{{Kind: "go:build"}},
		Workers: []protocol.WorkerLaunch{{Pool: "p", Argv: []string{"x"}, Reuse: "warm", Concurrency: 1, Memory: protocol.MemorySpec{DefaultBytes: 1}},
			{Pool: "w", Argv: []string{"x"}, Reuse: "warm", Concurrency: 1, Memory: protocol.MemorySpec{DefaultBytes: 1}, Scope: protocol.ScopeWorkspace}}}
	if err := validateDescriptor("go", good); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.Pack, bad.Depth, bad.Resolution = "java", "deep", "maybe"
	bad.Workers = []protocol.WorkerLaunch{{Pool: "p", Reuse: "often", Argv: []string{"${x}"}},
		{Pool: "q", Argv: []string{"x"}, Reuse: "warm", Concurrency: 1, Memory: protocol.MemorySpec{DefaultBytes: 1}, Scope: "job"},
		{Pool: "r", Argv: []string{"x"}, Reuse: "warm", Concurrency: 1, Memory: protocol.MemorySpec{DefaultBytes: 1}, Scope: protocol.ScopeWorkspace, ServedBy: "host"}}
	err := validateDescriptor("go", bad)
	for _, s := range []string{`pack "java"`, "depth", "resolution", "reuse", "concurrency", "${x}", `pool q: scope "job"`, `pool r: scope "workspace"`} {
		if err == nil || !strings.Contains(err.Error(), s) {
			t.Errorf("error %v lacks %q", err, s)
		}
	}
}

// A describe file beside pack.json is the host's pack/describe answer, read before any host runs.
func TestReadDescriptorDescribeFile(t *testing.T) {
	good := `{"contract":"pack/4","pack":"java","version":"1","depth":"own","resolution":"own","manifest":{"toolchain":"jdk"}}`
	cases := []struct{ name, pack, describe, want string }{
		{"good", `{"pack":"java","describe":"describe.json","host":{"argv":["${toolchain}/bin/java"],"toolchain":"jdk","toolchainRequest":"25","memory":{"defaultBytes":1}}}`, good, ""},
		{"missing file", `{"pack":"java","describe":"nope.json","host":{"argv":["x"],"memory":{"defaultBytes":1}}}`, good, "nope.json"},
		{"other pack", `{"pack":"java","describe":"describe.json","host":{"argv":["x"],"memory":{"defaultBytes":1}}}`, strings.Replace(good, `"java","version"`, `"kotlin","version"`, 1), "kotlin"},
		{"bad depth", `{"pack":"java","describe":"describe.json","host":{"argv":["x"],"memory":{"defaultBytes":1}}}`, strings.Replace(good, `"own","resolution"`, `"deep","resolution"`, 1), "depth"},
		{"escaping path", `{"pack":"java","describe":"../d.json","host":{"argv":["x"],"memory":{"defaultBytes":1}}}`, good, "inside"},
		{"request without kind", `{"pack":"java","host":{"argv":["x"],"toolchainRequest":"25","memory":{"defaultBytes":1}}}`, good, "toolchainRequest"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "java")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "describe.json"), []byte(c.describe), 0o644)
			p := filepath.Join(dir, DescriptorFile)
			_ = os.WriteFile(p, []byte(c.pack), 0o644)
			d, err := ReadDescriptor(p)
			if c.want == "" {
				if err != nil || d.Static == nil || d.Static.Pack != "java" || d.Host.ToolchainRequest != "25" {
					t.Fatalf("%+v %v", d, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

type fakeHostResolver struct{}

func (fakeHostResolver) Resolve(_ context.Context, token string) (string, error) {
	return "/resolve/" + token, nil
}

func (fakeHostResolver) ResolveHost(_ context.Context, kind, request string) (string, error) {
	return "/host/" + kind + "/" + request, nil
}

func (fakeHostResolver) HoldsHost(context.Context, string, string, string) bool { return true }

// A worker runs on the action's toolchain of its kind, unless its pool names the level the worker
// itself needs: then on an install satisfying that, as a pack host does.
func TestWorkerToolchain(t *testing.T) {
	m := &Manager{cfg: Config{Toolchains: fakeHostResolver{}}, memo: newPlanMemo()}
	cases := []struct {
		name, request, action, want string
	}{
		{"action's toolchain", "", "toolchain:jdk:temurin-17.0.9", "/resolve/toolchain:jdk:temurin-17.0.9"},
		{"another kind's toolchain", "", "toolchain:go:1.25.0", "/resolve/jdk"},
		{"the pool's own level", "25", "toolchain:jdk:temurin-17.0.9", "/host/jdk/25"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := m.workerToolchain(context.Background(), &protocol.WorkerLaunch{Pool: "javac", Toolchain: "jdk", ToolchainRequest: c.request}, c.action)
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

// A host process is called what its descriptor names it (jk status, jkd's log), else "pack host <pack>".
func TestHostProcessName(t *testing.T) {
	named := &Host{name: "java", disk: &Descriptor{Host: HostLaunch{Name: "jk-java"}}}
	if got := named.label(); got != "jk-java (pack java)" {
		t.Errorf("label %q", got)
	}
	if got := named.Status().Name; got != "jk-java" {
		t.Errorf("status name %q", got)
	}
	plain := &Host{name: "node", disk: &Descriptor{}}
	if got := plain.label(); got != "pack host node" || plain.Status().Name != "" {
		t.Errorf("unnamed: %q %q", got, plain.Status().Name)
	}
}

// TestGlobsSkipTheOutputRoot: jkd's output directory (every member's outputs, the actions' state,
// the results file the journal rewrites after every run) is walked by no input glob, so an action
// of a member at the workspace root whose input is "**" is not keyed on the last run's report (a
// lint step of spring-petclinic ran on every jk test).
func TestGlobsSkipTheOutputRoot(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member(".", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
	p := w.plan(lib)
	root := filepath.Join(w.root, "ws")
	results := filepath.Join(root, "target", "jk-results.md")
	if err := os.MkdirAll(filepath.Dir(results), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(results, []byte("build 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	for id, pa := range p.Actions {
		rels, err := globFiles(root, "**", nil, pa.skip)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rels {
			if strings.HasPrefix(r, "target/") {
				t.Errorf("%s: a ** glob of the workspace root matched %s", id, r)
			}
		}
		if !slices.Contains(rels, "src/a.txt") {
			t.Errorf("%s: the glob lost the sources: %v", id, rels)
		}
	}
}

// A directory input that is itself a link, and the directory a glob starts in, are read through the
// link, under the names the input gives: an edit behind it moves the key. A link inside is not
// followed.
func TestLinkedInputDirectoryIsFollowed(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(real, "sub", "a.x")
	if err := os.WriteFile(src, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink("real", link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if err := os.Symlink("sub", filepath.Join(real, "inner")); err != nil {
		t.Fatal(err)
	}
	digest := func(p string) string {
		t.Helper()
		d, _, err := digestPath(p)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	tree := func(p string) string {
		t.Helper()
		d, err := treekey.Digest(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if digest(link) != digest(real) || tree(link) != tree(real) {
		t.Error("the tree behind the link digests as another than the tree itself")
	}
	if _, files, err := digestPath(link); err != nil || !slices.Equal(files, []string{filepath.Join(link, "sub", "a.x")}) {
		t.Errorf("files %v %v, want them under the link's name", files, err)
	}
	for pattern, want := range map[string][]string{"linked/**/*.x": {"linked/sub/a.x"}, "linked/**": {"linked/inner", "linked/sub/a.x"}} {
		if got, err := globFiles(root, pattern, nil, nil); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v %v, want %v", pattern, got, err, want)
		}
	}
	if got, err := globFiles(link, "**/*.x", nil, nil); err != nil || !slices.Equal(got, []string{"sub/a.x"}) {
		t.Errorf("a linked root: %v %v", got, err)
	}
	d, k := digest(link), tree(link)
	if err := os.WriteFile(src, []byte("22"), 0o644); err != nil {
		t.Fatal(err)
	}
	if digest(link) == d || tree(link) == k {
		t.Error("an edit behind the link did not move the digest")
	}
}

// A glob enters no directory its pattern cannot match below, and misses none it can.
func TestReaches(t *testing.T) {
	for _, c := range []struct {
		pattern, dir string
		want         bool
	}{
		{"*.json", "src", false}, {"**", "src/a", true}, {"**/*.x", "src/a", true}, {"a/*/c.x", "a/b", true},
		{"a/*/c.x", "a/b/c", false}, {"a/*/c.x", "b", false}, {"a/**/c.x", "a/b/c", true}, {"a/**", "b", false},
	} {
		if got := reaches(strings.Split(c.pattern, "/"), strings.Split(c.dir, "/")); got != c.want {
			t.Errorf("reaches(%s, %s) = %v", c.pattern, c.dir, got)
		}
	}
}
