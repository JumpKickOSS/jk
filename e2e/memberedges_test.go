package e2e

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/workspace"
)

// edgeWorkspace writes a workspace of Java members under dir, each with the tables given after its
// [java] one, over the repository repo of com.example.g.
func edgeWorkspace(t *testing.T, dir, repo, rootRest string, members map[string]string) {
	t.Helper()
	var names []string
	for name, tables := range members {
		names = append(names, `"`+name+`"`)
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n"+tables)
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	slices.Sort(names)
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = ["+strings.Join(names, ", ")+"]\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\"com.example.g\"]\n"+rootRest)
}

// A change selects every member that uses the changed one, whatever else the packs report: a loop
// through a test dependency, a project from a git repository only a job included, a manifest its pack
// refuses. The member of that manifest is selected itself, and named with the reason.
func TestJavaSelectiveNeverSelectsTooFew(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	selected := func(dir string, args ...string) (members []string, out string) {
		t.Helper()
		r := e.jk(dir, append(args, "selective", "resolve", "--files", "lib/src/main/java/lib/Use.java")...)
		if r.code != 0 {
			t.Fatalf("jk selective resolve: %s", r)
		}
		for _, line := range strings.Split(r.stdout, "\n") {
			if f := strings.Fields(line); len(f) > 0 {
				members = append(members, f[0])
			}
		}
		return members, r.stdout + r.stderr
	}
	const uses = "[java.dependencies]\nlib.workspace = true\n"

	loop := filepath.Join(root, "loop")
	edgeWorkspace(t, loop, root, "", map[string]string{"lib": "[java.test-dependencies]\ntestkit.workspace = true\n", "testkit": uses, "app": uses})
	if got, _ := selected(loop); !slices.Contains(got, "app") || !slices.Contains(got, "testkit") {
		t.Errorf("a change in lib, whose tests use testkit, which uses lib, selects %v, want app and testkit too", got)
	}

	core, git := filepath.Join(root, "core"), filepath.Join(root, "git")
	writeAll(t, filepath.Join(core, "jk.toml"), "name = \"core\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.core\"\nversion = 25\n")
	writeAll(t, filepath.Join(core, "src/main/java/core/Core.java"), "package core;\n\npublic final class Core {}\n")
	url, _ := gitRepo(t, e, core, "v1.0.0")
	edgeWorkspace(t, git, root, "", map[string]string{"lib": "", "other": "", "app": uses + "core = { git = \"" + url + "\", tag = \"v1.0.0\" }\n"})
	for range 2 { // the second writes nothing: the workspace asked about before it is the one after
		if r := e.jk(git, "build"); r.code != 0 {
			t.Fatalf("jk build with a git dependency: %s", r)
		}
		selected(git)
	}
	if r := e.jk(git, "build"); r.code != 0 {
		t.Fatalf("jk build with a git dependency: %s", r)
	}
	if got, _ := selected(git); !slices.Contains(got, "app") || slices.Contains(got, "other") {
		t.Errorf("a change in lib after a build that included a git dependency selects %v, want app and not other", got)
	}

	refused := filepath.Join(root, "refused")
	broken := uses + "\n[java.test]\nno-such-key = 1\n"
	edgeWorkspace(t, refused, root, "", map[string]string{"lib": "", "other": "", "app": broken, "top": "[java.dependencies]\napp.workspace = true\n"})
	for _, args := range [][]string{nil, nil, {"-q"}, {"-O", "jsonl"}} {
		got, out := selected(refused, args...)
		if args == nil && (!slices.Contains(got, "app") || !slices.Contains(got, "top") || slices.Contains(got, "other")) {
			t.Errorf("a change in lib beside a manifest that does not read selects %v, want app and top and not other", got)
		}
		if !strings.Contains(out, "app") || !strings.Contains(out, "no-such-key") {
			t.Errorf("jk %v selective resolve does not say that app could not be read, and why:\n%s", args, out)
		}
	}
	// The tests a member not read has are not known: the run is no "nothing to test".
	if r := e.jk(refused, "selective", "run", "test", "--tests", "--files", "lib/src/main/java/lib/Use.java"); r.code == 0 || strings.Contains(r.stdout, "nothing to test") || !strings.Contains(r.stdout+r.stderr, "no-such-key") {
		t.Errorf("jk selective run test --tests beside a manifest that does not read: %s", r)
	}
	// Known to use lib before its manifest broke, it is still.
	edgeWorkspace(t, refused, root, "", map[string]string{"lib": "", "other": "", "app": uses, "top": "[java.dependencies]\napp.workspace = true\n"})
	if got, out := selected(refused); !slices.Contains(got, "app") || strings.Contains(out, "no-such-key") {
		t.Errorf("a change in lib once app's manifest is right selects %v:\n%s", got, out)
	}
	r := e.jk(refused, "selective", "run", "build", "--files", "lib/src/main/java/lib/Use.java")
	if r.code != 0 {
		t.Errorf("jk selective run build: %s", r)
	}
}

// A project built from source that cannot join the workspace is named, and it alone: the members that
// build it are selected, those that build another beside it are not.
func TestJavaSelectiveNamesAProjectItCouldNotInclude(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	for name, rest := range map[string]string{"x": "\n[uses]\nnobody = \"library\"\n", "y": ""} {
		writeAll(t, filepath.Join(root, name, "jk.toml"), "name = \""+name+"\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.p\"\nversion = 25\n"+rest)
		writeAll(t, filepath.Join(root, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	const x, y = "x = { path = \"../../x\" }\n", "y = { path = \"../../y\" }\n"
	dir := filepath.Join(root, "ws")
	edgeWorkspace(t, dir, root, "", map[string]string{"lib": "", "both": "[java.dependencies]\n" + x + y, "good": "[java.dependencies]\n" + y,
		"top": "[java.dependencies]\nboth.workspace = true\n"})
	r := e.jk(dir, "selective", "resolve", "--files", "lib/src/main/java/lib/Use.java")
	out := r.stdout + r.stderr
	var members []string
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		members = append(members, strings.Fields(line)[0])
	}
	slices.Sort(members)
	if r.code != 0 || !slices.Equal(members, []string{"both", "lib", "top"}) {
		t.Errorf("a change in lib beside a project that cannot be included selects %v, want both, lib and top: %s", members, r)
	}
	if strings.Count(out, "could not be") != 1 || !strings.Contains(out, "project x could not be included") || !strings.Contains(out, "nobody") {
		t.Errorf("want project x alone named, and why: %s", r)
	}
}

// An edit of a member that a project built from source uses in turn relocks both: that project is no
// member the lock job is asked for, and joins it by itself.
func TestJavaEditOfAMemberAnIncludeUses(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	for _, v := range []string{"1.0.0", "1.1.0"} {
		fixtureModule(t, repo, g, "other", v, nil, nil)
	}
	writeAll(t, filepath.Join(root, "x", "jk.toml"), "name = \"x\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.x\"\nversion = 25\n\n[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n\n[java.dependencies]\nlib = { path = \"../ws/lib\" }\n")
	writeAll(t, filepath.Join(root, "x", "src/main/java/x/Use.java"), "package x;\n\npublic final class Use {}\n")
	edgeWorkspace(t, dir, repo, "", map[string]string{"lib": "", "app": "[java.dependencies]\nx = { path = \"../../x\" }\n"})
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	if r := e.jk(dir, "add", "-m", "lib", "--scope", "export", g+":other@1.0.0"); r.code != 0 {
		t.Fatalf("jk add in a member an included project uses: %s", r)
	}
	for _, args := range [][]string{{"update"}, {"update", "-m", "lib"}} {
		if r := e.jk(dir, args...); r.code != 0 {
			t.Fatalf("jk %v: %s", args, r)
		}
		text := read(t, filepath.Join(dir, workspace.LockName))
		if got := lockedVersions(lockSection(t, text, "lib"), g+":other"); len(got) != 1 || got[0] != "1.1.0" {
			t.Errorf("jk %v locks other of lib at %v", args, got)
		}
		if r := e.jk(dir, "lock"); r.code != 0 || read(t, filepath.Join(dir, workspace.LockName)) != text {
			t.Errorf("jk lock after jk %v has more to write: %s", args, r)
		}
		for _, m := range []string{"@x", "app"} {
			if got := lockedVersions(lockSection(t, text, m), g+":other"); args[len(args)-1] == "update" && (len(got) != 1 || got[0] != "1.1.0") {
				t.Errorf("jk %v locks other of %s at %v", args, m, got)
			}
		}
		if r := e.jk(dir, "add", "-m", "lib", "--scope", "export", g+":other@1.0.0"); r.code != 0 {
			t.Fatalf("jk add: %s", r)
		}
	}
}

// Beside a member whose manifest does not read, an edit or an update inside another goes on, and says that
// the unread one was left out of the lock job. (From the root the job is over every member, and fails on it.)
func TestJavaRelockNamesTheMemberItCouldNotRead(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "other", "1.0.0", nil, nil)
	fixtureModule(t, repo, g, "other", "1.1.0", nil, nil)
	edgeWorkspace(t, dir, repo, "", map[string]string{"lib": "", "app": "[java.dependencies]\nlib.workspace = true\n",
		"dist": "[java.dependencies]\nlib.workspace = true\napp.workspace = true\n"})
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	writeAll(t, filepath.Join(dir, "app", "jk.toml"), read(t, filepath.Join(dir, "app", "jk.toml"))+"\n[java.test]\nno-such-key = 1\n")
	for _, args := range [][]string{{"add", g + ":other@1.0.0"}, {"update"}} {
		r := e.jk(filepath.Join(dir, "lib"), args...)
		if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "member app could not be read") != 1 || !strings.Contains(out, "no-such-key") || !strings.Contains(out, "app, dist") {
			t.Errorf("jk %v beside a manifest that does not read: want success, saying once that app was not read, and that dist, which uses it, was not locked: %s", args, r)
		}
	}
}

// stayedBehind is the warning of a -O jsonl run that members were left behind: its message, and the
// members its data names.
func stayedBehind(t *testing.T, r result) (string, []string) {
	t.Helper()
	message := ""
	var members []string
	for _, line := range strings.Split(r.stdout, "\n") {
		if !strings.Contains(line, `"behind"`) {
			continue
		}
		var rec struct {
			Diagnostic struct {
				Message string `json:"message"`
				Data    struct {
					Behind []struct {
						Member string `json:"member"`
					} `json:"behind"`
				} `json:"data"`
			} `json:"diagnostic"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		if message != "" {
			t.Errorf("said twice: %s", r)
		}
		message = rec.Diagnostic.Message + rec.Message
		for _, b := range rec.Diagnostic.Data.Behind {
			members = append(members, b.Member)
		}
	}
	slices.Sort(members)
	return message, members
}

// Only a member that runs what it uses, or its tests do, stays behind it; the remedy is the update
// that moves it, or where that would not, what holds its version. Nothing is said beside a member that
// does not resolve, as nothing moved.
func TestJavaUpdateSaysWhatMovesWhoStaysBehind(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "ranged", "1.0.0", nil, nil)
	fixtureModule(t, repo, g, "bom", "1.0.0", nil, []string{g + ":ranged:1.0.0"})
	ranged := func(selector string) string { return "ranged = \"" + g + ":ranged:" + selector + "\"\n" }
	const lib = "lib.workspace = true\n"
	members := map[string]string{
		"lib":      "[java.export-dependencies]\n" + ranged("^1.0.0"),
		"exact":    "[java.dependencies]\n" + lib + ranged("1.0.0"),
		"tilde":    "[java.dependencies]\n" + lib + ranged("~1.0.0"),
		"bom":      "[java.platform-dependencies]\nbom = \"" + g + ":bom:1.0.0\"\n\n[java.dependencies]\n" + lib,
		"tests":    "[java.test-dependencies]\n" + lib,
		"provided": "[java.provided-dependencies]\n" + lib + "\n[java.dependencies]\n" + ranged("^1.0.0"),
		"gen":      "[java.processor-dependencies]\n" + lib + "\n[java.dependencies]\n" + ranged("^1.0.0"),
		"shared":   "[java.dependencies]\n" + lib + "ranged.workspace = true\n",
		"include":  "[java.dependencies]\nx = { path = \"../../x\" }\n",
	}
	writeAll(t, filepath.Join(root, "x", "jk.toml"), "name = \"x\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.x\"\nversion = 25\n\n[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n\n[java.dependencies]\nlib = { path = \"../ws/lib\" }\n")
	writeAll(t, filepath.Join(root, "x", "src/main/java/x/Use.java"), "package x;\n\npublic final class Use {}\n")
	edgeWorkspace(t, dir, repo, "\n[workspace.java.dependencies]\n"+ranged("1.0.0"), members)
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	fixtureModule(t, repo, g, "ranged", "1.1.0", nil, nil)
	r := e.jk(dir, "-O", "jsonl", "update", "-m", "lib")
	if r.code != 0 {
		t.Fatalf("jk update -m lib: %s", r)
	}
	message, who := stayedBehind(t, r)
	if want := []string{"@x", "bom", "exact", "include", "provided", "shared", "tests", "tilde"}; !slices.Equal(who, want) {
		t.Errorf("jk update -m lib leaves behind %v, want %v: %s", who, want, r)
	}
	for _, w := range []string{"`jk update -m exact,include,provided,tests`", "`jk update`", "BOM " + g + ":bom:1.0.0", "tilde's own jk.toml (~1.0.0)", "the workspace's [workspace.java.dependencies] (1.0.0)"} {
		if !strings.Contains(message, w) {
			t.Errorf("the warning does not name %s: %s", w, message)
		}
	}
	// The remedies hold: the update moves whom the command names, and not the rest, named or not.
	if r := e.jk(dir, "update", "-m", "bom,exact,include,provided,tests,tilde"); r.code != 0 {
		t.Fatalf("jk update: %s", r)
	}
	text := read(t, filepath.Join(dir, workspace.LockName))
	for m, want := range map[string]string{"exact": "1.1.0", "include": "1.1.0", "provided": "1.1.0", "tests": "1.1.0", "bom": "1.0.0", "tilde": "1.0.0"} {
		if got := lockedVersions(lockSection(t, text, m), g+":ranged"); len(got) != 1 || got[0] != want {
			t.Errorf("after the update named, %s locks ranged at %v, want %s", m, got, want)
		}
	}

	fixtureModule(t, repo, g, "ranged", "1.2.0", nil, nil)
	writeAll(t, filepath.Join(dir, "tests", "jk.toml"), "name = \"tests\"\n\n[java.test-dependencies]\n"+lib+"missing = \""+g+":missing:1.0.0\"\n")
	before := read(t, filepath.Join(dir, workspace.LockName))
	r = e.jk(dir, "-O", "jsonl", "update", "-m", "lib")
	if message, _ := stayedBehind(t, r); r.code == 0 || message != "" || read(t, filepath.Join(dir, workspace.LockName)) != before {
		t.Errorf("jk update -m lib beside a member that does not resolve: want a failure, the lock as it was and no word of who stays behind: %s", r)
	}
}
