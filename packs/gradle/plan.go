package gradlepack

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/protocol"
)

// keyVersion is the producer version of every action key: bump it when an action's command or
// layout changes in a way its key material does not show.
const keyVersion = "gradle-1"

// gradleTool is where Gradle is found: the build's gradlew (gradlew.bat on Windows), else gradle
// on PATH, GRADLE_HOME, SDKMAN, mise, asdf, Homebrew, then the distributions' places. An
// install's version is read from its lib/gradle-launcher-*.jar.
var gradleTool = jvmtool.Spec{
	Name: "gradle", Exe: "gradle", Wrapper: "gradlew", WinExt: ".bat",
	HomeVars:   []string{"GRADLE_HOME"},
	VersionJar: regexp.MustCompile(`^gradle-launcher-(\d[^/]*)\.jar$`),
	Distro:     []string{"/usr/share/gradle", "/opt/gradle"},
}

// neverInput are what no Gradle build reads as a source, besides each project's build directory:
// Gradle's own state (.gradle, Kotlin's .kotlin), version control, IDE state, jk's own files and
// directories.
var neverInput = []string{
	"**/.gradle/**", "**/.kotlin/**", ".git/**", ".hg/**", ".svn/**", ".idea/**", ".vscode/**", ".jk/**", "**/node_modules/**",
	".claude/**", "**/.DS_Store", "jk-results.md", "AGENTS.md", "CLAUDE.md", ".mcp.json",
}

// problems are where the compilers Gradle runs locate their errors: javac ("/abs/Foo.java:12:
// error: cannot find symbol"), kotlinc ("e: file:///abs/Foo.kt:12:5 message") and groovyc
// ("/abs/Foo.groovy: 12: message").
var problems = []protocol.ProblemPattern{
	{Regexp: `^(?P<file>\S.*?\.java):(?P<line>\d+): error: (?P<message>.+)$`, Code: "gradle:compile"},
	{Regexp: `^e: (?:file://)?(?P<file>\S.*?\.kts?):(?P<line>\d+):(?P<col>\d+):? (?P<message>.+)$`, Code: "gradle:compile"},
	{Regexp: `^(?P<file>\S.*?\.groovy): (?P<line>\d+): (?P<message>.+)$`, Code: "gradle:compile"},
}

// testRoots are the source roots of a project's tests, as Gradle's JVM plugins lay them out.
var testRoots = []string{"src/test/java", "src/test/kotlin", "src/test/groovy", "src/test/scala"}

// plan answers plan/actions: per build, one invocation of Gradle as one action.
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
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: "gradle:plan"}
	if file != "" {
		d.Location = &protocol.Location{File: file}
	}
	return d
}

// selection is what a test run asks Gradle for: test tasks, each with its --tests filters.
type selection struct {
	tasks   []testTask
	applied []string
}

// testTask is one test task of the command line: ":core:test" (or "test", every project's) and
// the --tests filters that follow it.
type testTask struct {
	project string // Gradle's project path; "" for every project's test task
	filters []string
}

// memberAction is the build's one action for the verb: gradle build for build and test (the
// tests are the build's own, so jk build after jk test is the same pass), gradle build -x test
// for a build without tests, gradle classes for compile, and gradle :<project>:test --tests … for
// a selection.
func memberAction(m *member, tok string, plat protocol.Platform, verb string, req *protocol.BuildRequest, env map[string]string) (*protocol.Action, []protocol.Diagnostic, []string) {
	b := m.build
	script := filepath.Join(b.Root, firstNonEmpty(b.Settings, firstFile(b.Dir, buildNames)))
	fail := func(file, format string, args ...any) (*protocol.Action, []protocol.Diagnostic, []string) {
		return nil, []protocol.Diagnostic{errDiag(file, format, args...)}, nil
	}
	if f, plugin := b.android(); f != "" {
		return fail(filepath.Join(b.Root, filepath.FromSlash(f)), "%s: an Android build (%s applies %s) is refused: jk does not build Android projects; build it with Gradle or Android Studio", m.label, f, plugin)
	}
	switch verb {
	case "build", "test", "compile", "":
	case "run":
		return fail(script, "%s: jk run does not start a Gradle project's program yet (run it with Gradle, or jk import for JumpKick Java)", m.label)
	default:
		return fail(script, "%s: jk %s is not available for a Gradle project built with Gradle (jk build, jk test and jk compile are; jk import moves it to JumpKick Java)", m.label, verb)
	}
	scanOK := env[ScanEnv] == "1"
	if f, plugin := b.buildScan(); f != "" && !scanOK {
		return fail(filepath.Join(b.Root, filepath.FromSlash(f)), "%s: %s applies %s, which can publish a build scan of this build to a server; jk does not start a build that could publish one. Set %s=1 to let the build publish as it is configured, or build with Gradle itself", m.label, f, plugin, ScanEnv)
	}
	if tok == "" {
		return fail(script, "%s: no JDK is bound to the build (request %q)", m.label, m.request)
	}
	tool, ok := gradleTool.Find(b.Root, env, plat)
	if !ok {
		return fail(script, "%s: no Gradle: no gradlew in %s, no gradle on PATH, in GRADLE_HOME or under SDKMAN, mise, asdf or Homebrew; install Gradle or add the Gradle wrapper (gradle wrapper)", m.label, b.Root)
	}

	tests := verb == "test" || ((verb == "build" || verb == "") && (req == nil || !req.SkipTests))
	tasks, name := []string{"build"}, "build"
	switch {
	case verb == "compile":
		tasks, name, tests = []string{"classes"}, "classes", false
	case !tests:
		tasks, name = []string{"build", "-x", "test"}, "build-no-tests"
	}
	var sel *selection
	if tests && req != nil && req.Tests != nil {
		var diag *protocol.Diagnostic
		sel, diag = selectTests(m, req.Tests)
		if diag != nil {
			return nil, []protocol.Diagnostic{*diag}, nil
		}
		if sel != nil && len(sel.tasks) > 0 {
			tasks, name = nil, "test"
			for _, t := range sel.tasks {
				task := "test"
				if t.project != "" {
					task = strings.TrimSuffix(t.project, ":") + ":test"
				}
				tasks = append(tasks, task)
				for _, f := range t.filters {
					tasks = append(tasks, "--tests", f)
				}
			}
		}
	}

	args := []string{"--console=plain"}
	if !scanOK {
		args = append(args, "--no-scan")
	}
	args = append(append(args, "--continue"), tasks...)
	argv := append(tool.Argv(), args...)
	if m.offline {
		// Not keyed: an offline run builds what an online one does, or fails.
		argv = append(argv[:len(tool.Argv())], append([]string{"--offline"}, args...)...)
	}
	if home := jvmtool.MovedHome(env, plat); home != "" {
		// The build's home is the person's HOME, not the account's its JVM would find (mavenLocal()
		// reads and writes it; GRADLE_OPTS does not reach the build). Not keyed: the settings under
		// it are.
		argv = slices.Insert(argv, len(tool.Argv()), "-Duser.home="+home)
	}

	kind, label, stage := KindBuild, "gradle "+strings.Join(tasks, " "), "compile"
	if tests {
		kind, stage = KindTest, "test"
	}
	if name == "test" {
		label = "gradle test"
	}
	exclude := slices.Clone(neverInput)
	for _, pr := range b.Projects {
		exclude = append(exclude, strings.TrimPrefix(path.Join(pr.Dir, "build"), "./")+"/**")
	}
	a := &protocol.Action{
		ID: m.id + ":gradle:" + name, Member: m.id, Kind: kind, Label: label, Stage: stage,
		Toolchain: tok,
		Inputs:    append([]protocol.Input{{Role: "source", Glob: "**", Exclude: exclude}}, envInputs(env)...),
		Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
			value("command", strings.Join(args, " ")), value("gradle", tool.Identity()), value("platform", plat.OS+"/"+plat.Arch)}},
		Run:  protocol.Run{Exec: &protocol.Exec{Argv: argv, Problems: problems}},
		Cost: &protocol.Cost{Locks: []string{PackName + ":build:" + b.Root}},
	}
	// Settings outside the tree that change what Gradle builds or how: keyed by content.
	a.Key.Material = append(a.Key.Material, settingsItems(tool, env, plat)...)
	what := "Gradle " + tool.Version + " (" + tool.Exe + ")"
	if tool.Wrapper {
		what = "the Gradle wrapper (" + tool.Exe + ")"
	}
	diags := []protocol.Diagnostic{{Severity: protocol.SeverityInfo, Code: "gradle:tool",
		Message: fmt.Sprintf("%s: %s with %s on %s", m.label, label, what, strings.TrimPrefix(tok, "toolchain:"))}}
	why := b.uncacheable()
	if why == "" && b.Dir != b.Root {
		why = fmt.Sprintf("the build's root is %s, outside this directory, and its other projects are not keyed (run jk there to keep passes)", b.Root)
	}
	if why != "" {
		no := false
		a.Cacheable = &no
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "gradle:uncacheable",
			Message: fmt.Sprintf("%s: each build runs Gradle: %s", m.label, why)})
	}
	tested := map[string]bool{}
	if sel != nil {
		for _, t := range sel.tasks {
			if t.project == "" {
				tested = nil // every project's test task
				break
			}
			tested[t.project] = true
		}
	}
	for _, pr := range b.Projects {
		base := strings.TrimPrefix(path.Join(pr.Dir, "build"), "./")
		key := strings.ReplaceAll(pr.Dir, "/", ".")
		if pr.Dir == "." {
			key = "root"
		}
		out := func(n, rel, store string) protocol.OutputDecl {
			return protocol.OutputDecl{Name: n + "-" + key, Path: path.Join(base, rel), Kind: "dir", Base: protocol.BaseMember, Store: store, Optional: true}
		}
		// Gradle's own outputs, kept by digest: a hit needs them on disk as the pass left them (a
		// deleted build directory runs Gradle again), and Gradle updates them in place, with its
		// own up-to-date checks.
		a.Outputs = append(a.Outputs, out("classes", "classes", protocol.StoreDigest), out("resources", "resources", protocol.StoreDigest))
		if name == "build" || name == "build-no-tests" {
			a.Outputs = append(a.Outputs, out("libs", "libs", protocol.StoreDigest), out("distributions", "distributions", protocol.StoreDigest))
		}
		if tests && (tested == nil || len(tested) == 0 || tested[pr.Path]) {
			// The reports stay in place, so Gradle keeps a test task whose inputs did not move up
			// to date, as it does alone (a comment edit recompiles to the same classes). jkd keeps
			// of them what this run wrote, or all of them when Gradle says the task is up to date;
			// a report an earlier run left (a compile error kept the task from running) is removed,
			// never read as this run's.
			o := out("test-results", "test-results/test", protocol.StoreFiles)
			a.Outputs = append(a.Outputs, o)
			a.Reports = append(a.Reports, protocol.Report{Output: o.Name, Format: ReportJUnit,
				Kept: &protocol.KeptReport{Current: upToDate(pr.Path)}})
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

// upToDate is the line Gradle's plain console prints when the test task of the project at path
// (":" for the root) is up to date, or its outputs came from the build cache.
func upToDate(path string) string {
	return `^> Task ` + regexp.QuoteMeta(strings.TrimSuffix(path, ":")+":test") + ` (?:UP-TO-DATE|FROM-CACHE)\s*$`
}

// selectTests turns jk test's selection into Gradle's test tasks and filters. Containers are
// project directories (that project's test task, unfiltered), test source files (their project's
// task, filtered to their class) or test filters as Gradle takes them (a class, a qualified class,
// a pattern with *), each given to the test task of the projects whose test sources hold the class
// (Gradle fails a test task whose filter matches nothing), or to every project's when that is not
// known; cases become <class>.<case>. Suites and tags are not Gradle's selections: refused.
func selectTests(m *member, t *protocol.TestSelection) (*selection, *protocol.Diagnostic) {
	if len(t.Suites) > 0 || len(t.IncludeTags) > 0 || len(t.ExcludeTags) > 0 || t.Guard {
		d := protocol.Diagnostic{Severity: protocol.SeverityError, Code: "gradle:select",
			Message: m.label + ": suites, tags and the guard are not selections a Gradle build takes; select classes or projects (jk test -S <class|project directory>)"}
		return nil, &d
	}
	if len(t.Containers) == 0 && len(t.Cases) == 0 {
		if t.AllSuites {
			return &selection{applied: []string{protocol.TestSelectionAllSuites}}, nil
		}
		return nil, nil
	}
	b := m.build
	s := &selection{}
	byProject := map[string]*testTask{}
	var order []string
	add := func(project, filter string) {
		tt := byProject[project]
		if tt == nil {
			tt = &testTask{project: project}
			byProject[project] = tt
			order = append(order, project)
		}
		if filter != "" && !slices.Contains(tt.filters, filter) {
			tt.filters = append(tt.filters, filter)
		}
	}
	withCases := func(class string) []string {
		if len(t.Cases) == 0 {
			return []string{class}
		}
		var out []string
		for _, c := range t.Cases {
			out = append(out, class+"."+c)
		}
		return out
	}
	whole := map[string]bool{} // projects selected whole
	var tests testIndex        // read for the first class a filter names
	for _, c := range t.Containers {
		c = strings.TrimSuffix(filepath.ToSlash(c), "/")
		if pr, ok := projectNamed(b, c); ok {
			whole[pr.Path] = true
			add(pr.Path, "")
			continue
		}
		if pr, class, ok := sourceClass(b, c); ok {
			for _, f := range withCases(class) {
				add(pr.Path, f)
			}
			continue
		}
		var projects []string
		if !strings.Contains(c, "*") { // a pattern is every project's
			if tests == nil {
				var err error
				if tests, err = indexTests(b); err != nil {
					return nil, &protocol.Diagnostic{Severity: protocol.SeverityError, Code: "gradle:select",
						Message: fmt.Sprintf("%s: which projects test %s is not known: %v; make it readable, or select a project directory (jk test -S <project directory>)", m.label, c, err)}
				}
			}
			projects = tests.holding(c)
		}
		if len(projects) == 0 {
			projects = []string{""}
		}
		for _, pr := range projects {
			for _, f := range withCases(c) {
				add(pr, f)
			}
		}
	}
	if len(t.Containers) == 0 {
		for _, c := range t.Cases {
			add("", "*."+c)
		}
	}
	for _, pr := range order {
		tt := *byProject[pr]
		if whole[pr] {
			if len(t.Cases) > 0 {
				tt.filters = nil
				for _, c := range t.Cases {
					tt.filters = append(tt.filters, "*."+c)
				}
			} else {
				tt.filters = nil // the whole project's tests
			}
		}
		s.tasks = append(s.tasks, tt)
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
	return s, nil
}

// projectNamed is the project whose directory (relative to the member) or Gradle path is c.
func projectNamed(b *Build, c string) (Project, bool) {
	clean := path.Clean(c)
	for _, pr := range b.Projects {
		if (pr.Dir == clean && (clean != "." || len(b.Projects) == 1)) || (strings.HasPrefix(c, ":") && pr.Path == c) {
			return pr, true
		}
	}
	return Project{}, false
}

// projectOf is the project whose directory holds file (member-relative): the deepest.
func projectOf(b *Build, file string) (Project, string, bool) {
	var best *Project
	for i, pr := range b.Projects {
		prefix := pr.Dir + "/"
		if pr.Dir == "." {
			prefix = ""
		}
		if strings.HasPrefix(file, prefix) && (best == nil || len(pr.Dir) > len(best.Dir) || best.Dir == ".") {
			best = &b.Projects[i]
		}
	}
	if best == nil {
		return Project{}, "", false
	}
	rel := file
	if best.Dir != "." {
		rel = strings.TrimPrefix(file, best.Dir+"/")
	}
	return *best, rel, true
}

// sourceClass is the project and class of a test source file named by its member-relative path.
func sourceClass(b *Build, file string) (Project, string, bool) {
	file = path.Clean(file)
	if !strings.HasSuffix(file, ".java") && !strings.HasSuffix(file, ".kt") && !strings.HasSuffix(file, ".groovy") && !strings.HasSuffix(file, ".scala") {
		return Project{}, "", false
	}
	pr, rel, ok := projectOf(b, file)
	if !ok {
		return Project{}, "", false
	}
	for _, root := range testRoots {
		if after, ok := strings.CutPrefix(rel, root+"/"); ok {
			class := strings.TrimSuffix(after, path.Ext(after))
			return pr, strings.ReplaceAll(class, "/", "."), true
		}
	}
	return Project{}, "", false
}

// testIndex are the classes of a build's test sources by their simple name (a file's name without
// its extension), read once for a selection however many classes it names.
type testIndex map[string][]testClass

// testClass is where a test source file is: its project's path and its package's directory below
// the test root.
type testClass struct{ project, pkg string }

// indexTests reads the build's test sources. A project without one of the test roots has no
// tests there; any other directory it cannot read is an error, since which classes it holds is
// then not known.
func indexTests(b *Build) (testIndex, error) {
	ix := testIndex{}
	var walk func(project, dir, pkg string) error
	walk = func(project, dir, pkg string) error {
		ents, err := os.ReadDir(dir)
		if err != nil {
			if pkg == "" && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if pkg != "" && slices.ContainsFunc(ents, func(e fs.DirEntry) bool {
			return !e.IsDir() && (e.Name() == "build.gradle" || e.Name() == "build.gradle.kts")
		}) {
			return nil // a nested project's own tests are its own
		}
		for _, e := range ents {
			if e.IsDir() {
				if err := walk(project, filepath.Join(dir, e.Name()), path.Join(pkg, e.Name())); err != nil {
					return err
				}
				continue
			}
			simple := strings.TrimSuffix(e.Name(), path.Ext(e.Name()))
			ix[simple] = append(ix[simple], testClass{project, pkg})
		}
		return nil
	}
	for _, pr := range b.Projects {
		for _, root := range testRoots {
			if err := walk(pr.Path, filepath.Join(b.Dir, filepath.FromSlash(pr.Dir), filepath.FromSlash(root)), ""); err != nil {
				return nil, err
			}
		}
	}
	return ix, nil
}

// holding are the paths of the projects whose test sources hold a file of the class a filter
// names (its simple name; a qualified one's package too), sorted; none when no project does.
func (ix testIndex) holding(filter string) []string {
	simple, pkg := filter, ""
	if i := strings.LastIndex(filter, "."); i >= 0 {
		simple, pkg = filter[i+1:], strings.ReplaceAll(filter[:i], ".", "/")
	}
	var out []string
	for _, c := range ix[simple] {
		if pkg == "" || c.pkg == pkg {
			out = append(out, c.project)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// envInputs are the variables that change what Gradle builds: the launcher's, set or not, and each one
// env holds that gives the build a project property.
func envInputs(env map[string]string) []protocol.Input {
	names := slices.Clone(launcherEnv)
	for n := range env {
		if strings.HasPrefix(n, projectEnv) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var in []protocol.Input
	for _, n := range names {
		in = append(in, protocol.Input{Role: "env", Env: n})
	}
	return in
}

// settingsItems key the files outside the build whose content changes it: the person's
// gradle.properties and init scripts, and the installed Gradle's own init scripts.
func settingsItems(t jvmtool.Tool, env map[string]string, plat protocol.Platform) []protocol.KeyItem {
	userHome := env["GRADLE_USER_HOME"]
	if userHome == "" {
		if h := jvmtool.UserHome(env, plat); h != "" {
			userHome = filepath.Join(h, ".gradle")
		}
	}
	var items []protocol.KeyItem
	if userHome != "" {
		items = append(items, personal("user-gradle-properties", jvmtool.Digest(filepath.Join(userHome, "gradle.properties"))),
			personal("user-init", jvmtool.Digest(filepath.Join(userHome, "init.gradle"))),
			personal("user-init-kts", jvmtool.Digest(filepath.Join(userHome, "init.gradle.kts"))),
			personal("user-init-d", dirDigest(filepath.Join(userHome, "init.d"))))
	}
	if t.Home != "" {
		items = append(items, value("gradle-init-d", dirDigest(filepath.Join(t.Home, "init.d"))))
	}
	return items
}

// dirDigest is the digests of a directory's init scripts, by name: "absent" when it holds none.
func dirDigest(dir string) string {
	ms, _ := filepath.Glob(filepath.Join(dir, "*.gradle*"))
	if len(ms) == 0 {
		return "absent"
	}
	sort.Strings(ms)
	var parts []string
	for _, f := range ms {
		parts = append(parts, filepath.Base(f)+"="+jvmtool.Digest(f))
	}
	return strings.Join(parts, ",")
}

func value(name, v string) protocol.KeyItem { return protocol.KeyItem{Name: name, Value: &v} }

// personal is value for a file of the person's own: when it is there it may hold a login.
func personal(name, digest string) protocol.KeyItem {
	item := value(name, digest)
	item.Personal = digest != "absent"
	return item
}
