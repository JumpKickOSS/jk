package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The build-logic scripts under .jk/scripts are found while planning: which scripts a build
// runs, and whether one runs on every build (its "jk: always" pragma), are answers of the plan,
// not of the scripts' actions. A plan jkd keeps (its plan cache) must go stale when a script
// comes, goes or changes, with jkd running or not (JK-BXJW1). Each case starts from a no-op.

// logicRun is the status of the build-logic step of stem in a build's step statuses, and the
// steps' names, for the message ("" when no such step finished).
func logicRun(st map[string]string, stem string) string {
	for k, v := range st {
		if strings.HasSuffix(k, "java:logic:"+stem) || strings.HasSuffix(k, "java:logic:root:"+stem) {
			return v
		}
	}
	return ""
}

// scriptReplan drives the cases of one workspace: build, then check a stem ran or did not.
type scriptReplan struct {
	t   *testing.T
	e   *env
	dir string
}

func (s scriptReplan) build(args ...string) (result, map[string]string) {
	s.t.Helper()
	if len(args) == 0 {
		args = []string{"build"}
	}
	r := s.e.jk(s.dir, append([]string{"-O", "jsonl"}, args...)...)
	if r.code != 0 {
		return r, nil
	}
	return r, stepStatuses(s.t, r.stdout)
}

// brief is a failed build's exit code and error diagnostics, for a message.
func (s scriptReplan) brief(r result) string {
	var errs []string
	for _, ev := range events(s.t, r.stdout) {
		if d, ok := ev["diagnostic"].(map[string]any); ok && d["severity"] == "error" {
			errs = append(errs, fmt.Sprint(d["message"]))
		}
	}
	if len(errs) == 0 {
		return r.String()
	}
	return fmt.Sprintf("exit %d: %s", r.code, strings.Join(errs, "; "))
}

// repair touches manifest (a change every plan sees) so that the next case starts from the
// state a right build leaves, and builds.
func (s scriptReplan) repair(what, manifest string, args ...string) map[string]string {
	s.t.Helper()
	write(s.t, manifest, read(s.t, manifest)+"# replan\n")
	r, st := s.build(args...)
	if r.code != 0 {
		s.t.Fatalf("%s: even after a manifest edit the build failed: %s", what, s.brief(r))
	}
	return st
}

// noop builds and fails the test when the build ran a step.
func (s scriptReplan) noop(what, manifest string, args ...string) {
	s.t.Helper()
	r, st := s.build(args...)
	if r.code != 0 {
		s.t.Errorf("%s: want a no-op, the build failed: %s", what, s.brief(r))
		s.repair(what, manifest, args...)
		return
	}
	for k, v := range st {
		if v == "succeeded" || v == "failed" {
			s.t.Errorf("%s: want a no-op, the build ran %s (%s)", what, k, v)
		}
	}
}

// ran builds and reports whether stem's script ran; when it did not, the manifest is touched
// and the build repeated (repair).
func (s scriptReplan) ran(what, stem, manifest string, args ...string) bool {
	s.t.Helper()
	r, st := s.build(args...)
	switch {
	case r.code != 0:
		s.t.Errorf("WRONG %s: want %s run, the build failed: %s", what, stem, s.brief(r))
	case logicRun(st, stem) == "succeeded":
		s.t.Logf("right: %s (%s ran)", what, stem)
		return true
	default:
		s.t.Errorf("WRONG %s: want %s run, it did not (%v)", what, stem, st)
	}
	if st := s.repair(what, manifest, args...); logicRun(st, stem) != "succeeded" {
		s.t.Fatalf("%s: even after a manifest edit %s did not run (%v)", what, stem, st)
	}
	return false
}

// notRan builds and checks the build passes without running stem.
func (s scriptReplan) notRan(what, stem, manifest string, args ...string) {
	s.t.Helper()
	r, st := s.build(args...)
	switch {
	case r.code != 0:
		s.t.Errorf("WRONG %s: want a passing build without %s, got %s", what, stem, s.brief(r))
	case logicRun(st, stem) != "":
		s.t.Errorf("WRONG %s: want %s gone from the build, it finished %s", what, stem, logicRun(st, stem))
	default:
		s.t.Logf("right: %s (%s did not run)", what, stem)
		return
	}
	if st := s.repair(what, manifest, args...); logicRun(st, stem) != "" {
		s.t.Fatalf("%s: even after a manifest edit %s ran (%v)", what, stem, st)
	}
}

// buildLogicKtsReplan (in TestJavaBuildLogicKotlin): a Kotlin script added to a built project, and
// removed.
func buildLogicKtsReplan(t *testing.T, e *env) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "jk.toml")
	writeAll(t, manifest, "name = \"replankts\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	writeAll(t, filepath.Join(dir, "src/main/java/demo/A.java"), "package demo;\n\npublic final class A {}\n")
	s := scriptReplan{t: t, e: e, dir: dir}
	if r, _ := s.build(); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	kts := filepath.Join(dir, ".jk/scripts/before-compile.kts")
	writeAll(t, kts, "println(\"kts ran\")\n")
	s.ran("before-compile.kts added", "before-compile", manifest)
	s.noop("before-compile.kts kept, no-op", manifest)
	if err := os.Remove(kts); err != nil {
		t.Fatal(err)
	}
	s.notRan("before-compile.kts removed", "before-compile", manifest)
}

// buildLogicModuleReplan (in TestJavaBuildLogic): a standalone module's stems (before-compile, after-resources,
// after-compile, before-package) added to a project with no .jk at all, to an
// existing .jk/scripts, edited, given the "jk: always" pragma, made executable and removed; and
// a script added while jkd was down.
func buildLogicModuleReplan(t *testing.T, e *env) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "jk.toml")
	writeAll(t, manifest, "name = \"replan\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	writeAll(t, filepath.Join(dir, "src/main/java/demo/A.java"), "package demo;\n\npublic final class A {}\n")
	s := scriptReplan{t: t, e: e, dir: dir}
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	s.noop("no scripts, no-op", manifest)
	scripts := filepath.Join(dir, ".jk/scripts")
	script := func(name, body string) string {
		p := filepath.Join(scripts, name)
		writeAll(t, p, body)
		return p
	}

	// Added where no .jk/ existed.
	ac := script("after-compile.groovy", "println 'after-compile ran'\n")
	if !s.ran("after-compile added to a project with no .jk/", "after-compile", manifest) {
		r, _ := s.build()
		buildLogicFetched(t, r)
	}
	s.noop("after-compile kept, no-op", manifest)

	// Added beside an existing script, each module stem in turn.
	for _, c := range []struct{ file, stem string }{
		{"before-package.groovy", "before-package"},
		{"after-resources.groovy", "after-resources"},
		{"before-compile.groovy", "before-compile"},
	} {
		script(c.file, "println '"+c.stem+" ran'\n")
		s.ran(c.stem+" added beside another script", c.stem, manifest)
		s.noop(c.stem+" kept, no-op", manifest)
	}
	for _, f := range []string{"before-package.groovy", "after-resources.groovy", "before-compile.groovy"} {
		if err := os.Remove(filepath.Join(scripts, f)); err != nil {
			t.Fatal(err)
		}
	}
	s.notRan("three scripts removed", "before-package", manifest)
	s.noop("three scripts removed, no-op", manifest)

	// Content: an edit runs the script again (its bytes key its action).
	write(t, ac, "println 'after-compile ran, edited'\n")
	s.ran("after-compile edited", "after-compile", manifest)
	s.noop("after-compile edited, no-op", manifest)

	// The executable bit: the script hosts read the script, they do not execute the file, so it
	// is no change of the build; the build must stay right either way.
	if err := os.Chmod(ac, 0o755); err != nil {
		t.Fatal(err)
	}
	if r, st := s.build(); r.code != 0 {
		t.Errorf("after-compile made executable: the build failed: %s", r)
	} else {
		t.Logf("after-compile made executable: the build passed (after-compile %q)", logicRun(st, "after-compile"))
	}
	s.noop("after-compile executable, no-op", manifest)

	// The pragma is read while planning: with it the script runs on every build.
	write(t, ac, "// jk: always\nprintln 'after-compile ran, always'\n")
	s.ran("after-compile given jk: always", "after-compile", manifest)
	s.ran("after-compile with jk: always, the next build", "after-compile", manifest)
	write(t, ac, "println 'after-compile ran, not always'\n")
	s.ran("jk: always taken out", "after-compile", manifest)
	s.noop("jk: always taken out, no-op", manifest)

	// Removed: the script stops running and the build passes.
	if err := os.Remove(ac); err != nil {
		t.Fatal(err)
	}
	s.notRan("after-compile removed", "after-compile", manifest)
	s.noop("after-compile removed, no-op", manifest)
	if err := os.RemoveAll(filepath.Join(dir, ".jk")); err != nil {
		t.Fatal(err)
	}
	s.noop("the empty .jk/ removed, no-op", manifest)

	// A directory of the project's own ([build] logic): a script added there, then removed.
	write(t, manifest, read(t, manifest)+"\n[java.build]\nlogic = \"build-logic\"\n")
	writeAll(t, filepath.Join(dir, "build-logic/README"), "scripts\n")
	s.build()
	s.noop("[java.build] logic set, no-op", manifest)
	own := filepath.Join(dir, "build-logic/after-compile.groovy")
	writeAll(t, own, "println 'after-compile ran from build-logic'\n")
	s.ran("after-compile added to [build] logic's directory", "after-compile", manifest)
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	s.notRan("after-compile removed from [build] logic's directory", "after-compile", manifest)
	if err := os.RemoveAll(filepath.Join(dir, "build-logic")); err != nil {
		t.Fatal(err)
	}
	write(t, manifest, strings.Replace(read(t, manifest), "\n[java.build]\nlogic = \"build-logic\"\n", "", 1))
	s.build()

	// Added while jkd was down.
	e.stopDaemon()
	script("after-compile.groovy", "println 'after-compile ran, jkd was down'\n")
	s.ran("after-compile added while jkd was down", "after-compile", manifest)
}

// buildLogicRootReplan (in TestJavaBuildLogicRoot): a workspace root's stems (after-build, guard) and a
// member's, added after a no-op, removed, and a root stem added while jkd was down.
func buildLogicRootReplan(t *testing.T, e *env) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "jk.toml")
	writeAll(t, manifest, "name = \"shop\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"lib\", \"app\"]\n")
	for _, m := range []string{"lib", "app"} {
		writeAll(t, filepath.Join(dir, m, "src/main/java/"+m+"/A.java"), "package "+m+";\n\npublic final class A {}\n")
	}
	libManifest := filepath.Join(dir, "lib/jk.toml")
	writeAll(t, libManifest, "name = \"lib\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	writeAll(t, filepath.Join(dir, "app/jk.toml"), "name = \"app\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nlib = { workspace = true }\n")
	s := scriptReplan{t: t, e: e, dir: dir}
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	s.noop("no scripts, no-op", manifest)
	if r, _ := s.build("test", "-g"); r.code != 0 {
		t.Fatalf("jk test -g with no scripts: %s", r)
	}
	s.noop("no scripts, jk test -g no-op", manifest, "test", "-g")

	rootScripts := filepath.Join(dir, ".jk/scripts")
	ab := filepath.Join(rootScripts, "after-build.groovy")
	writeAll(t, ab, "println 'after-build ran'\n")
	if !s.ran("the root's after-build added", "after-build", manifest) {
		r, _ := s.build()
		buildLogicFetched(t, r)
	}
	s.noop("after-build kept, no-op", manifest)

	guard := filepath.Join(rootScripts, "guard.groovy")
	writeAll(t, guard, "println 'guard ran'\n")
	s.ran("the root's guard added, jk test -g", "guard", manifest, "test", "-g")

	member := filepath.Join(dir, "lib/.jk/scripts/after-resources.groovy")
	writeAll(t, member, "println 'lib after-resources ran'\n")
	s.ran("a member's after-resources added", "after-resources", libManifest)
	s.noop("the member's script kept, no-op", manifest)

	// A root stem in a member is refused, as jk refuses it, as soon as it is there.
	misplaced := filepath.Join(dir, "lib/.jk/scripts/after-build.groovy")
	writeAll(t, misplaced, "println 'no'\n")
	if r := e.jk(dir, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is not a valid stem for a module") {
		t.Errorf("a root stem added to a member: want it refused, got %s", r)
	} else {
		t.Logf("a root stem added to a member: right (refused)")
	}
	if err := os.Remove(misplaced); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{member, ab, guard} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	s.notRan("the member's and the root's scripts removed", "after-build", manifest)
	s.notRan("the root's guard removed, jk test -g", "guard", manifest, "test", "-g")
	s.noop("scripts removed, no-op", manifest)

	e.stopDaemon()
	writeAll(t, ab, "println 'after-build ran, jkd was down'\n")
	s.ran("the root's after-build added while jkd was down", "after-build", manifest)
}

// TestJavaOutsideExtraSrcReplan: an extra-src root outside the member is planned as each file by
// digest, read while planning; the plan reports those reads, so a kept plan goes stale when a file
// there is edited or added, and the program runs the edited source.
func TestJavaOutsideExtraSrcReplan(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	writeAll(t, filepath.Join(app, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.application]\nmain = \"demo.App\"\n\n[java.build]\nextra-src = [\"../shared\"]\n")
	writeAll(t, filepath.Join(app, "src/main/java/demo/App.java"), "package demo;\n\npublic final class App {\n    public static void main(String[] args) {\n        System.out.println(Shared.WORD);\n    }\n}\n")
	shared := filepath.Join(dir, "shared/demo/Shared.java")
	writeAll(t, shared, "package demo;\n\nfinal class Shared {\n    static final String WORD = \"one\";\n}\n")
	if r := firstJavaBuild(t, e, app, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if r := e.jk(app, "run"); r.code != 0 || !strings.Contains(r.stdout, "one") {
		t.Fatalf("jk run: %s", r)
	}
	write(t, shared, "package demo;\n\nfinal class Shared {\n    static final String WORD = \"two\";\n}\n")
	if r := e.jk(app, "run"); r.code != 0 || !strings.Contains(r.stdout, "two") {
		t.Errorf("an outside source edited: want the edit run, got %s", r)
	}
	writeAll(t, filepath.Join(dir, "shared/demo/More.java"), "package demo;\n\nfinal class More {\n    static final String WORD = \"three\";\n}\n")
	write(t, filepath.Join(app, "src/main/java/demo/App.java"), "package demo;\n\npublic final class App {\n    public static void main(String[] args) {\n        System.out.println(Shared.WORD + More.WORD);\n    }\n}\n")
	if r := e.jk(app, "run"); r.code != 0 || !strings.Contains(r.stdout, "twothree") {
		t.Errorf("an outside source added: want it compiled, got %s", r)
	}
}
