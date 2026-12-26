package mavenpack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/protocol"
)

// keyVersion is the producer version of every action key: bump it when an action's command or
// layout changes in a way its key material does not show.
const keyVersion = "maven-1"

// neverInput are what no Maven build reads as a source: every module's target (the build's own
// output), version control, IDE state, jk's own files and directories.
var neverInput = []string{
	"**/target/**", ".git/**", ".hg/**", ".svn/**", ".idea/**", ".vscode/**", ".jk/**", "**/node_modules/**",
	".claude/**", "**/.DS_Store", "jk-results.md", "AGENTS.md", "CLAUDE.md", ".mcp.json",
}

// problems are where Maven's compilers locate their errors: javac through the compiler plugin
// ("[ERROR] /abs/Foo.java:[12,5] cannot find symbol", the Groovy and Scala plugins alike) and
// kotlinc through the Kotlin plugin ("[ERROR] file:///abs/Foo.kt:12:5 message", "e: …").
var problems = []protocol.ProblemPattern{
	{Regexp: `^\[ERROR\] (?P<file>\S.*?\.(?:java|groovy|scala)):\[(?P<line>\d+),(?P<col>\d+)\] (?P<message>.+)$`, Code: "maven:compile"},
	{Regexp: `^\[ERROR\] (?:e: )?(?:file://)?(?P<file>\S.*?\.kts?):(?P<line>\d+):(?P<col>\d+):? (?P<message>.+)$`, Code: "maven:compile"},
}

// selection is what a test run asks Maven for: the -pl modules (with -am, the ones they need,
// built but their tests filtered out by -Dtest) and the -Dtest patterns.
type selection struct {
	modules  []string // reactor-relative module directories
	patterns []string // Surefire's -Dtest patterns
	applied  []string
	empty    string // why nothing is selected: no test class in the modules named
}

// plan answers plan/actions: per reactor, one invocation of Maven as one action.
func (p *Pack) plan(in protocol.PlanParams) (protocol.PlanResult, error) {
	var out protocol.PlanResult
	tokens := map[string]string{}
	for _, b := range in.Toolchains {
		if strings.HasPrefix(b.Toolchain, "toolchain:"+JDKKind+":") {
			tokens[b.Member] = b.Toolchain
		}
	}
	plat := in.Platform
	if plat.OS == "" {
		p.mu.Lock()
		plat = p.platform
		p.mu.Unlock()
	}
	for _, pi := range in.Members {
		m := p.member(in.Root, pi.Member)
		if m == nil {
			out.Diagnostics = append(out.Diagnostics, errDiag("", "member %s was not read", pi.Member))
			continue
		}
		a, diags, applied := memberAction(m, tokens[pi.Member], plat, in.Verb, in.Request, in.Env)
		out.Diagnostics = append(out.Diagnostics, diags...)
		if a != nil {
			out.Actions = append(out.Actions, *a)
			if a.Tests != nil {
				out.AppliedTests = applied
			}
		}
	}
	return out, nil
}

func errDiag(file, format string, args ...any) protocol.Diagnostic {
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: "maven:plan"}
	if file != "" {
		d.Location = &protocol.Location{File: file}
	}
	return d
}

// memberAction is the reactor's one action for the verb: mvn package for build and test (the
// tests are the package phase's own, so jk build after jk test is the same pass), mvn
// package -DskipTests for a build without tests, mvn compile for compile, and mvn test with
// Surefire's -Dtest (and -pl -am for a module) for a selection.
func memberAction(m *member, tok string, plat protocol.Platform, verb string, req *protocol.BuildRequest, env map[string]string) (*protocol.Action, []protocol.Diagnostic, []string) {
	pom := filepath.Join(m.dir, "pom.xml")
	fail := func(format string, args ...any) (*protocol.Action, []protocol.Diagnostic, []string) {
		return nil, []protocol.Diagnostic{errDiag(pom, format, args...)}, nil
	}
	if f := m.reactor.android(); f != "" {
		return fail("%s: an Android build (%s) is refused: jk does not build Android projects", m.label, f)
	}
	switch verb {
	case "build", "test", "compile", "":
	case "run":
		return fail("%s: jk run does not start a Maven project's program yet (run it with Maven, or jk import for JumpKick Java)", m.label)
	default:
		return fail("%s: jk %s is not available for a Maven project built with Maven (jk build, jk test and jk compile are; jk import moves it to JumpKick Java)", m.label, verb)
	}
	if tok == "" {
		return fail("%s: no JDK is bound to the reactor (request %q)", m.label, m.request)
	}
	tool, ok := mavenTool.Find(m.dir, env, plat)
	if !ok {
		return fail("%s: no Maven: no mvnw in %s, no mvn on PATH, in MAVEN_HOME or under SDKMAN, mise, asdf or Homebrew; install Maven or add the Maven wrapper", m.label, m.dir)
	}

	tests := verb == "test" || ((verb == "build" || verb == "") && (req == nil || !req.SkipTests))
	phase := "package"
	if verb == "compile" {
		phase, tests = "compile", false
	}
	var sel *selection
	if tests && req != nil && req.Tests != nil {
		var diag *protocol.Diagnostic
		sel, diag = selectTests(m, req.Tests)
		if diag != nil {
			return nil, []protocol.Diagnostic{*diag}, nil
		}
		if sel != nil {
			phase = "test"
		}
	}
	if sel != nil && sel.empty != "" {
		return nil, []protocol.Diagnostic{{Severity: protocol.SeverityWarning, Code: "maven:select", Message: m.label + ": " + sel.empty}}, sel.applied
	}

	args := []string{"-B", "--no-transfer-progress", "--fail-at-end"}
	if !tests && phase != "compile" {
		args = append(args, "-DskipTests")
	}
	if sel != nil {
		if len(sel.modules) > 0 {
			args = append(args, "-pl", strings.Join(sel.modules, ","), "-am")
		}
		// Surefire 2.x reads failIfNoTests, 3.x surefire.failIfNoSpecifiedTests: a module of
		// -am holds none of the selected tests.
		args = append(args, "-Dtest="+strings.Join(sel.patterns, ","), "-Dsurefire.failIfNoSpecifiedTests=false", "-DfailIfNoTests=false")
	}
	args = append(args, phase)
	argv := append(tool.Argv(), args...)
	if m.offline {
		// Not keyed: an offline run builds what an online one does, or fails.
		argv = append(argv[:len(tool.Argv())], append([]string{"-o"}, args...)...)
	}

	// The step's name is what it runs: package (with its tests), package-no-tests, compile, or test
	// (a selection), so a step's history (its time, its flakiness) is one command's.
	kind, label, stage, name := KindBuild, "mvn "+phase, "compile", phase
	switch {
	case tests:
		kind, stage = KindTest, "test"
	case phase == "package":
		name = "package-no-tests"
	}
	a := &protocol.Action{
		ID: m.id + ":maven:" + name, Member: m.id, Kind: kind, Label: label, Stage: stage,
		Toolchain: tok,
		Inputs:    []protocol.Input{{Role: "source", Glob: "**", Exclude: neverInput}},
		Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
			value("command", strings.Join(args, " ")), value("maven", tool.Identity()), value("platform", plat.OS+"/"+plat.Arch)}},
		Run:  protocol.Run{Exec: &protocol.Exec{Argv: argv, Problems: problems}},
		Cost: &protocol.Cost{Locks: []string{PackName + ":reactor:" + filepath.Clean(m.dir)}},
	}
	// Maven's home is the person's HOME, as settingsFiles reads it, not the account's its JVM would
	// find. Not keyed: the settings under it are. A MAVEN_OPTS of the caller's stands as it is, and
	// mvn splits the variable at white space, so a home with some cannot be named in it.
	if home := jvmtool.MovedHome(env, plat); home != "" && !strings.ContainsAny(home, " \t") {
		a.Run.Exec.Env = map[string]string{"MAVEN_OPTS": "-Duser.home=" + home}
	}
	for _, e := range []string{"MAVEN_OPTS", "MAVEN_ARGS"} {
		a.Inputs = append(a.Inputs, protocol.Input{Role: "env", Env: e})
	}
	// Settings outside the tree that change what Maven resolves or how: keyed by content.
	for _, f := range settingsFiles(tool, env, plat) {
		item := value(f.name, f.digest)
		item.Personal = strings.HasPrefix(f.name, "user-") && f.digest != "absent" // it may hold a login
		a.Key.Material = append(a.Key.Material, item)
	}
	// What runs, for the agent channels (info: a person sees it under -v).
	what := "Maven " + tool.Version + " (" + tool.Exe + ")"
	if tool.Wrapper {
		what = "the Maven wrapper (" + tool.Exe + ")"
	}
	diags := []protocol.Diagnostic{{Severity: protocol.SeverityInfo, Code: "maven:tool",
		Message: fmt.Sprintf("%s: %s with %s on %s", m.label, label, what, strings.TrimPrefix(tok, "toolchain:"))}}
	if why := m.reactor.uncacheable(); why != "" {
		no := false
		a.Cacheable = &no
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "maven:uncacheable",
			Message: fmt.Sprintf("%s: each build runs Maven: %s, and its copy in the local repository can change under the same inputs", m.label, why)})
	}
	for _, mod := range m.reactor.Modules {
		if mod.POM.Packaging == "pom" {
			continue
		}
		base := strings.TrimPrefix(path.Join(mod.Dir, "target"), "./")
		key := strings.ReplaceAll(mod.Dir, "/", ".")
		if mod.Dir == "." {
			key = "root"
		}
		out := func(n, rel, kind, store string) protocol.OutputDecl {
			return protocol.OutputDecl{Name: n + "-" + key, Path: path.Join(base, rel), Kind: kind, Base: protocol.BaseMember, Store: store, Optional: true}
		}
		// Maven's own output, kept by digest: a hit needs it on disk as the pass left it (a
		// deleted target runs Maven again), and Maven updates it in place, incrementally.
		a.Outputs = append(a.Outputs, out("classes", "classes", "dir", protocol.StoreDigest))
		if phase != "compile" {
			a.Outputs = append(a.Outputs, out("test-classes", "test-classes", "dir", protocol.StoreDigest))
		}
		if phase == "package" {
			if f := m.reactor.artifactFile(mod); f != "" {
				a.Outputs = append(a.Outputs, out("artifact", f, "file", protocol.StoreDigest))
			}
		}
		if tests {
			// The reports are kept and cleared before each run, so no report of an earlier run
			// (a deleted test, another selection) is read as this one's.
			o := out("reports", "surefire-reports", "dir", protocol.StoreFiles)
			a.Outputs = append(a.Outputs, o)
			a.Reports = append(a.Reports, protocol.Report{Output: o.Name, Format: ReportSurefire})
		}
	}
	if tests {
		a.Tests = &protocol.TestReporting{Results: "native"}
	}
	var applied []string
	if sel != nil {
		applied = sel.applied
	}
	return a, diags, applied
}

// selectTests turns jk test's selection into Maven's flags. Containers are module directories
// (-pl <module> -am, with the module's test classes as -Dtest so the modules -am adds run none),
// test source files (their class), or Surefire patterns as they are (a class, a qualified class,
// a package with .**); cases become <class>#<case>. Suites and tags are not Maven's: refused.
func selectTests(m *member, t *protocol.TestSelection) (*selection, *protocol.Diagnostic) {
	if len(t.Suites) > 0 || len(t.IncludeTags) > 0 || len(t.ExcludeTags) > 0 || t.Guard {
		d := protocol.Diagnostic{Severity: protocol.SeverityError, Code: "maven:select",
			Message: m.label + ": suites, tags and the guard are not selections a Maven build takes; select classes or modules (jk test -S <class|module>)"}
		return nil, &d
	}
	if len(t.Containers) == 0 && len(t.Cases) == 0 {
		if t.AllSuites {
			return &selection{applied: []string{protocol.TestSelectionAllSuites}}, nil
		}
		return nil, nil
	}
	s := &selection{}
	var classes []string
	expanded := map[string]bool{} // the modules whose test classes are among them
	for _, c := range t.Containers {
		c = strings.TrimSuffix(filepath.ToSlash(c), "/")
		if mod, ok := moduleNamed(m.reactor, c); ok {
			if expanded[mod.Dir] {
				continue
			}
			expanded[mod.Dir] = true
			s.modules = appendNew(s.modules, mod.Dir)
			found, err := testClasses(m.reactor, mod)
			if err != nil {
				return nil, &protocol.Diagnostic{Severity: protocol.SeverityError, Code: "maven:select",
					Message: fmt.Sprintf("%s: which test classes module %s holds is not known: %v; make it readable, or select classes (jk test -S <class>)", m.label, mod.Dir, err)}
			}
			if len(found) == 0 {
				s.empty = fmt.Sprintf("module %s holds no test class Surefire runs", mod.Dir)
			}
			classes = append(classes, found...)
			continue
		}
		if strings.HasSuffix(c, ".java") {
			if mod, class, ok := sourceClass(m.reactor, c); ok {
				s.modules = appendNew(s.modules, mod.Dir)
				classes = append(classes, class)
				continue
			}
		}
		classes = append(classes, c)
	}
	if len(classes) > 0 {
		s.empty = ""
	}
	cases := strings.Join(t.Cases, "+")
	switch {
	case len(classes) == 0 && cases != "":
		s.patterns = []string{"*#" + cases}
	case cases != "":
		for _, c := range classes {
			s.patterns = append(s.patterns, c+"#"+cases)
		}
	default:
		s.patterns = classes
	}
	if len(t.Containers) > 0 {
		s.applied = append(s.applied, protocol.TestSelectionContainers)
	}
	if len(t.Cases) > 0 {
		s.applied = append(s.applied, protocol.TestSelectionCases)
	}
	if t.AllSuites {
		s.applied = append(s.applied, protocol.TestSelectionAllSuites)
	}
	if s.modules != nil && s.modules[0] == "." {
		s.modules = nil // the root's module is the whole reactor
	}
	return s, nil
}

func appendNew(xs []string, x string) []string {
	if slices.Contains(xs, x) {
		return xs
	}
	return append(xs, x)
}

// moduleNamed is the module whose directory (relative to the reactor, or as its artifactId) is c.
func moduleNamed(r *Reactor, c string) (Module, bool) {
	c = path.Clean(c)
	for _, mod := range r.Modules {
		if mod.Dir == c && (c != "." || len(r.Modules) == 1) {
			return mod, true
		}
	}
	return Module{}, false
}

// sourceClass is the module and class of a test source file named by its path in the reactor.
func sourceClass(r *Reactor, file string) (Module, string, bool) {
	file = path.Clean(file)
	var best *Module
	for i, mod := range r.Modules {
		prefix := mod.Dir + "/"
		if mod.Dir == "." {
			prefix = ""
		}
		if strings.HasPrefix(file, prefix) && (best == nil || len(mod.Dir) > len(best.Dir)) {
			best = &r.Modules[i]
		}
	}
	if best == nil {
		return Module{}, "", false
	}
	rel := strings.TrimPrefix(file, best.Dir+"/")
	_, after, ok := strings.Cut(rel, "src/test/java/")
	if !ok {
		return Module{}, "", false
	}
	return *best, strings.ReplaceAll(strings.TrimSuffix(after, ".java"), "/", "."), true
}

// testClasses are the classes of a module's test sources that Surefire's default includes run
// (Test*, *Test, *Tests, *TestCase), qualified, sorted. A module without test sources has none;
// a directory of them that cannot be read is an error, since it may hold more.
func testClasses(r *Reactor, mod Module) ([]string, error) {
	root := filepath.Join(r.Root, filepath.FromSlash(mod.Dir), "src", "test", "java")
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".java") {
			return nil
		}
		base := strings.TrimSuffix(d.Name(), ".java")
		if !strings.HasPrefix(base, "Test") && !strings.HasSuffix(base, "Test") && !strings.HasSuffix(base, "Tests") && !strings.HasSuffix(base, "TestCase") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, strings.ReplaceAll(strings.TrimSuffix(filepath.ToSlash(rel), ".java"), "/", "."))
		return nil
	})
	sort.Strings(out)
	return out, err
}

// settingsFile is a file outside the reactor whose content changes a build: the user's and the
// installed Maven's settings, and the user's toolchains.
type settingsFile struct{ name, digest string }

func settingsFiles(t jvmtool.Tool, env map[string]string, plat protocol.Platform) []settingsFile {
	var files [][2]string
	if home := jvmtool.UserHome(env, plat); home != "" {
		files = append(files, [2]string{"user-settings", filepath.Join(home, ".m2", "settings.xml")}, [2]string{"user-toolchains", filepath.Join(home, ".m2", "toolchains.xml")})
	}
	if t.Home != "" {
		files = append(files, [2]string{"global-settings", filepath.Join(t.Home, "conf", "settings.xml")})
	}
	var out []settingsFile
	for _, f := range files {
		out = append(out, settingsFile{name: f[0], digest: jvmtool.Digest(f[1])})
	}
	return out
}

func value(name, v string) protocol.KeyItem { return protocol.KeyItem{Name: name, Value: &v} }

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("mavenpack: %v", err))
	}
	return b
}
