package e2e

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/packs/java/javatest"
)

// defaultTemplates are the templates the default offline run makes: the Java and the Kotlin
// application, which the fixtures' packages seed. go test -tags slow and the network job make all.
var defaultTemplates = []string{"java/app", "kotlin/app"}

// Every template this tree holds (a .jk-template.toml anywhere under packs/: the trees a pack
// ships, the Java pack's in its engine jar and its plugins' jars) is offered by jk template list,
// and every one is made with jk new in a private home and must then: pass jk test with at least
// one test run (a manifest jk.toml's format refuses fails first, read by the core; a
// suite that runs none is the false green this test exists for), pass jk build, pass jk guard
// (the starter guard pack it extends pinned in jkd's lock), and leave the project's tree as the
// first build left it after a second build and the guard (git status in a repository made after
// the first build). Each template's outcome is logged as a table. No list of templates to keep:
// a template added to the tree is tested, one that jk template list does not offer fails.
// A template failing on a filed product bug is in knownTemplateFailures, logged as such.
//
// Offline (JK_E2E_NETWORK unset), the stores are copies of this machine's (reflinked where the
// file system can), every request any child sends goes to a recording proxy that answers nothing,
// and a template whose packages those stores do not hold is skipped, naming them, unless the stores
// are packs/java/test-seed.sh --templates' and it seeded that template: then it fails, naming them
// and the seed (templateSeed); with
// JK_E2E_NETWORK=1 (CI's daily network job) everything is fetched and every template must pass.
// JK_E2E_TEMPLATES_SEED=none starts from empty stores (a new user's first run, with the network),
// =fixtures from the fixtures' packages only, =all from copies of this machine's stores either way. JK_E2E_TEMPLATES=1 adds jk run (a server stopped a
// minute after it said it started), the day-one audit. JK_E2E_TEMPLATES_ONLY=<id,…> narrows it.
// Without the network and without -tags slow only defaultTemplates are made (the list and the tree
// are still compared whole).
func TestJavaNewEveryTemplate(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	tree := treeTemplates(t, filepath.Join(root, "packs"))
	network := os.Getenv("JK_E2E_NETWORK") == "1"
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		switch os.Getenv("JK_E2E_TEMPLATES_SEED") {
		case "none":
			s := javatest.Stores{Home: filepath.Join(dir, "jkhome"), Store: filepath.Join(dir, "store"), M2: filepath.Join(dir, "m2")}
			for _, d := range []string{s.Home, s.Store, s.M2} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			return s
		case "fixtures":
			return javatest.Seed(t, dir, nil)
		case "all":
			return seedAll(t, javatest.Seed(t, dir, nil))
		}
		if network {
			return javatest.Seed(t, dir, nil)
		}
		// Offline: every package of the real Maven repository and the real store's records,
		// copied (reflinked where the file system can), never linked.
		return seedAll(t, javatest.Seed(t, dir, nil))
	})
	if network {
		cachedCentral(t, e)
	}
	var asked []string
	var askedMu sync.Mutex
	if !network {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			askedMu.Lock()
			asked = append(asked, r.Method+" "+r.Host+r.URL.Path)
			askedMu.Unlock()
			http.Error(w, "offline test: no network", http.StatusForbidden)
		}))
		defer proxy.Close()
		for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
			e.vars = append(e.vars, k+"="+proxy.URL)
		}
		e.vars = append(e.vars, "NO_PROXY=", "no_proxy=")
	}
	top := t.TempDir()
	listed := listedTemplates(t, e, top)
	// The tree and the list agree: a template with no source here, or one here jk new does not
	// offer, is a failure (the templates the Java-only jk's catalogue held had no source in this
	// repository and no test, and nothing noticed).
	for _, id := range listed {
		if _, ok := tree[id]; !ok {
			t.Errorf("jk template list offers %s, which has no source under packs/", id)
		}
	}
	ids := make([]string, 0, len(tree))
	for id := range tree {
		ids = append(ids, id)
		if !slices.Contains(listed, id) {
			t.Errorf("the template %s (%s) is not offered by jk template list", id, tree[id])
		}
	}
	sort.Strings(ids)
	for id, k := range knownTemplateFailures {
		if _, ok := tree[id]; !ok {
			t.Errorf("knownTemplateFailures names %s (%s), which is no template in the tree: remove its entry", id, k.ticket)
		}
	}
	if only := os.Getenv("JK_E2E_TEMPLATES_ONLY"); only != "" {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(strings.Split(only, ","), id) })
	} else if !network && !slowTests {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(defaultTemplates, id) })
		if len(ids) != len(defaultTemplates) {
			t.Errorf("the default run's templates %v are not all in the tree (it has %v)", defaultTemplates, ids)
		}
		t.Logf("templates: %v (go test -tags slow or JK_E2E_NETWORK=1 makes every one)", ids)
	}
	audit := os.Getenv("JK_E2E_TEMPLATES") == "1"
	seed := readTemplateSeed(t)
	var table, bad, skipped, expected []string
	var excused [][2]int  // the proxy's requests of templates whose packages the stores lack (said in their rows)
	var restoreSDK func() // the official repository as it was, after a template that took the tree's SDK
	sdkNote := ""
	for _, id := range ids {
		if restoreSDK != nil {
			restoreSDK()
			restoreSDK = nil
		}
		sdkNote = ""
		name := "t-" + strings.NewReplacer("/", "-", ".", "-").Replace(id)
		dir := filepath.Join(top, name)
		askedMu.Lock()
		before := len(asked)
		askedMu.Unlock()
		start := time.Now()
		row := func(what string) {
			askedMu.Lock()
			hosts := map[string]int{}
			for _, a := range asked[before:] {
				hosts[strings.Fields(a)[1]]++
			}
			askedMu.Unlock()
			if len(hosts) > 0 {
				what += fmt.Sprintf(" (requests: %v)", hosts)
			}
			if sdkNote != "" {
				what += " (" + sdkNote + ")"
			}
			table = append(table, fmt.Sprintf("| %s | %s | %v |", id, what, time.Since(start).Round(100*time.Millisecond)))
			switch {
			case strings.HasPrefix(what, "pass"):
			case strings.HasPrefix(what, "skip"):
				skipped = append(skipped, id)
			case strings.HasPrefix(what, "expected failure"):
				expected = append(expected, id+": "+what)
			default:
				bad = append(bad, id+": "+what)
			}
		}
		// offlineMiss rows a step that failed offline because the stores lack the template's
		// packages (templateSeed says whether that is a skip or a failure); never with the network.
		offlineMiss := func(code int, out string) bool {
			if network {
				return false
			}
			askedMu.Lock()
			n := len(asked) - before
			askedMu.Unlock()
			pkgs, ok := storeMiss(code, out, n)
			if !ok {
				return false
			}
			askedMu.Lock()
			excused = append(excused, [2]int{before, len(asked)})
			askedMu.Unlock()
			row(seed.missRow(id, pkgs))
			return true
		}
		if r := e.jk(top, "new", "-t", id, "-U", "com.acme", name); r.code != 0 {
			if !network && strings.Contains(r.stdout+r.stderr, "jk is offline and the newest version of") {
				// A default the template looks up when it is made (the newest Quarkus BOM).
				row("skip: jk new looks a version up in a repository (JK_E2E_NETWORK=1)")
				continue
			}
			row("new failed: " + firstLine(r.stdout+r.stderr))
			continue
		}
		// Every manifest jk new wrote is in jk.toml's format, read here by the core itself, since
		// a node member below goes no further offline.
		if _, err := workspace.Load(dir, workspace.LoadOptions{Claims: templateClaims(t)}); err != nil {
			row("new wrote a manifest jk.toml's format refuses: " + firstLine(err.Error()))
			continue
		}
		if network {
			restoreSDK, sdkNote = treePluginSDK(t, e, top, dir)
		}
		if !network && hasFile(dir, "package.json") {
			// A front end's packages come from npm's registry, which no store here seeds.
			row("skip: a Node member, whose npm packages are fetched (JK_E2E_NETWORK=1)")
			continue
		}
		noFormatFirstOffline(t, dir)
		log := dayOneLog{dir: os.Getenv("JK_E2E_DAYONE_OUT"), id: name}
		r := e.jk(dir, "-O", "jsonl", "test")
		log.write("test", r.String())
		if offlineMiss(r.code, r.stdout+r.stderr) {
			continue
		}
		known, isKnown := knownTemplateFailures[id]
		if r.code != 0 && isKnown {
			if !strings.Contains(r.stdout+r.stderr, known.text) {
				row(fmt.Sprintf("test exit %d without the known failure %q (%s): %s", r.code, known.text, known.ticket, firstError(r)))
				continue
			}
			// The steps the known failure does not reach still hold: the project compiles and
			// packages (jk build runs the tests too, so without them here).
			if b := e.jk(dir, "-O", "jsonl", "build", "--skip-tests"); b.code != 0 {
				if offlineMiss(b.code, b.stdout+b.stderr) {
					continue
				}
				row(fmt.Sprintf("known test failure (%s), and build exit %d: %s", known.ticket, b.code, firstError(b)))
				continue
			}
			row(fmt.Sprintf("expected failure %s: jk test fails with %q; new, manifest and build pass", known.ticket, known.text))
			continue
		}
		if r.code != 0 {
			row(fmt.Sprintf("test exit %d: %s", r.code, firstError(r)))
			continue
		}
		n := passedCases(t, r.stdout)
		if n == 0 {
			row("test exit 0 but no test ran: not a pass")
			continue
		}
		cases := fmt.Sprintf("%d tests, %v", n, r.wall.Round(100*time.Millisecond))
		if r := e.jk(dir, "-O", "jsonl", "build"); r.code != 0 {
			if offlineMiss(r.code, r.stdout+r.stderr) {
				continue
			}
			row(fmt.Sprintf("tests ran (%s); build exit %d: %s", cases, r.code, firstError(r)))
			continue
		}
		// The tree as the first build left it (its lock written), committed, so the second build
		// and the guard must change nothing a .gitignore the template writes does not cover.
		if msg := gitSnapshot(dir); msg != "" {
			row("git: " + msg)
			continue
		}
		if r := e.jk(dir, "-O", "jsonl", "build"); r.code != 0 {
			row(fmt.Sprintf("tests ran (%s); second build exit %d: %s", cases, r.code, firstError(r)))
			continue
		}
		run := ""
		if audit {
			run = dayOneRun(t, e, dir, &log)
			if strings.Contains(run, "nothing to run") && strings.Contains(id, "library") {
				run = "pass (a library: no program)"
			}
			if !strings.HasPrefix(run, "pass") {
				row(fmt.Sprintf("tests ran (%s); run: %s", cases, run))
				continue
			}
			run = "; run " + strings.TrimPrefix(run, "pass ")
		}
		guard := dayOneStep(t, e, dir, &log, "guard", "guard")
		if !strings.HasPrefix(guard, "pass") && offlineMiss(exitOf(guard), guard) {
			continue
		}
		if !strings.HasPrefix(guard, "pass") {
			row(fmt.Sprintf("tests ran (%s)%s; guard %s", cases, run, guard))
			continue
		}
		rules, _ := os.ReadFile(filepath.Join(dir, "jk-guards.toml"))
		lock, _ := os.ReadFile(filepath.Join(dir, "jk-lock.toml"))
		if strings.Contains(string(rules), "cc.jumpkick.guards:") && strings.Contains(string(lock), "[[pack.java.guards]]") {
			row("jk-lock.toml pins a starter guard pack ([[pack.java.guards]]), which no other release of jk could honour")
			continue
		}
		if dirty := gitDirty(dir); dirty != "" {
			row(fmt.Sprintf("tests ran (%s); a second build and the guard changed the tree: %s", cases, dirty))
			continue
		}
		if isKnown {
			row(fmt.Sprintf("%s passes now: remove its expected-failure entry (%s)", id, known.ticket))
			continue
		}
		row(fmt.Sprintf("pass: %s%s; guard %s; tree unchanged", cases, run, strings.TrimPrefix(guard, "pass ")))
	}
	if restoreSDK != nil {
		restoreSDK()
	}
	mode := "offline, this machine's stores"
	if network {
		mode = "with the network"
	}
	t.Logf("jk new -t <id>, then jk test, jk build twice and jk guard, each template (%s):\n| template | result | wall |\n|---|---|---|\n%s",
		mode, strings.Join(table, "\n"))
	for _, x := range expected {
		t.Logf("EXPECTED FAILURE, not a pass: %s", x)
	}
	for _, b := range bad {
		t.Errorf("template %s", b)
	}
	if len(skipped) > 0 {
		t.Logf("skipped offline, packages not here (JK_E2E_NETWORK=1 runs them): %s", strings.Join(skipped, ", "))
	}
	askedMu.Lock()
	defer askedMu.Unlock()
	// A request of a template whose packages the stores lack is said in its row; any other is a
	// child reaching for the network offline.
	var stray []string
	for i, a := range asked {
		if !slices.ContainsFunc(excused, func(r [2]int) bool { return i >= r[0] && i < r[1] }) {
			stray = append(stray, a)
		}
	}
	if len(stray) > 0 {
		t.Errorf("offline, %d requests reached the network (the proxy):\n  %s", len(stray), strings.Join(stray, "\n  "))
	}
}

// officialRepo is the repository the Java pack fetches cc.jumpkick packages from (RepositorySpec.JUMPKICK).
const officialRepo = "https://jumpkick.build/repo/"

var pluginSDKPin = regexp.MustCompile(`"cc\.jumpkick:jk-plugin-sdk:([^"]+)"`)

// treePluginSDK, with the network, gives a project jk new made that pins the plugin SDK (the plugin
// template pins the SDK of the release that scaffolds it, $jk_release$) that SDK when the official
// repository does not serve it: on a release candidate the tree's own version, which only the
// release publishes. It asks the official repository for the pinned POM; served, the project
// resolves the published SDK as a user's does, and nothing changes (so after the release this
// tests the published SDK). Not served, the tree's SDK is staged as a release stages it (jk-dist
// sdk, seedPluginSDKAt) and served ahead of the official repository, everything else redirected
// to it, through JK_OFFICIAL_REPO_URL in the daemon's environment (it restarts to take it) until
// restore. What jk new wrote is not touched. The note says which SDK the project resolved.
func treePluginSDK(t *testing.T, e *env, top, dir string) (restore func(), note string) {
	t.Helper()
	m := pluginSDKPin.FindStringSubmatch(read(t, filepath.Join(dir, "jk.toml")))
	if m == nil {
		return nil, ""
	}
	v := m[1]
	pom := officialRepo + "cc/jumpkick/jk-plugin-sdk/" + v + "/jk-plugin-sdk-" + v + ".pom"
	if resp, err := http.Head(pom); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil, "the published plugin SDK " + v
		}
	}
	staged := filepath.Join(t.TempDir(), "jumpkick-repo")
	seedPluginSDKAt(t, staged, v)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if fi, err := os.Stat(filepath.Join(staged, filepath.FromSlash(rel))); err == nil && !fi.IsDir() {
			http.ServeFile(w, r, filepath.Join(staged, filepath.FromSlash(rel)))
			return
		}
		http.Redirect(w, r, officialRepo+rel, http.StatusFound)
	}))
	setRepo := func(url string) {
		e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_OFFICIAL_REPO_URL=") })
		if url != "" {
			e.vars = append(e.vars, "JK_OFFICIAL_REPO_URL="+url)
		}
		if r := e.jk(top, "daemon", "stop"); r.code != 0 {
			t.Fatalf("jk daemon stop, for the official repository to change: %s", r)
		}
	}
	setRepo(srv.URL + "/")
	return func() {
		setRepo("")
		srv.Close()
	}, "the tree's plugin SDK " + v + ", staged: the official repository does not serve it yet"
}

// knownTemplateFailures are the templates whose tests fail on a product bug that has a ticket, each
// with the text its failure must show. Such a template must still be made, in jkd's format, and
// build; its test must fail showing that text (another failure fails here); a pass fails here
// too, until its entry is removed. Each is logged with its ticket, so the run never reads green
// for it. No other skip list: a template with no product bug filed must pass.
var knownTemplateFailures = map[string]struct{ ticket, text string }{}

var templateKey = regexp.MustCompile(`(?m)^\s*(language|framework|name)\s*=\s*"([^"]*)"`)

// treeTemplates are the templates under packsDir, by id (language/[framework/]name, as jk
// template list names them), each with its directory relative to packsDir: every directory
// holding a .jk-template.toml, outside build output.
func treeTemplates(t *testing.T, packsDir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(packsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "target", "node_modules", ".git":
				return filepath.SkipDir // build output
			}
			if filepath.Dir(p) == filepath.Join(packsDir, "java") && (d.Name() == "lib" || d.Name() == "plugins") {
				return filepath.SkipDir // the assembled pack: jars, not template trees
			}
			return nil
		}
		if d.Name() != ".jk-template.toml" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		keys := map[string]string{}
		for _, m := range templateKey.FindAllStringSubmatch(string(b), -1) {
			if _, seen := keys[m[1]]; !seen {
				keys[m[1]] = m[2]
			}
		}
		if keys["language"] == "" || keys["name"] == "" {
			t.Errorf("%s names no language or name", p)
			return nil
		}
		id := keys["language"] + "/" + keys["name"]
		if f := keys["framework"]; f != "" && f != "none" {
			id = keys["language"] + "/" + f + "/" + keys["name"]
		}
		rel, _ := filepath.Rel(packsDir, filepath.Dir(p))
		if prev, dup := out[id]; dup {
			t.Errorf("the template %s is in the tree twice: %s and %s", id, prev, rel)
		}
		out[id] = rel
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatalf("no template (.jk-template.toml) under %s: a moved tree, not an empty catalogue", packsDir)
	}
	return out
}

// listedTemplates are the ids jk template list offers.
func listedTemplates(t *testing.T, e *env, dir string) []string {
	t.Helper()
	r := e.jk(dir, "-O", "jsonl", "template", "list")
	if r.code != 0 {
		t.Fatalf("jk template list: %s", r)
	}
	var ids []string
	for _, ev := range events(t, r.stdout) {
		for _, key := range []string{"templates", "rows"} {
			rows, _ := ev[key].([]any)
			for _, x := range rows {
				if m, ok := x.(map[string]any); ok {
					if id, _ := m["id"].(string); id != "" {
						ids = append(ids, id)
					}
				}
			}
		}
		if id, ok := ev["id"].(string); ok && ev["type"] == "template" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		t.Fatalf("no templates listed: %s", r.stdout)
	}
	return ids
}

// git runs git in dir with no user or system configuration.
func templateGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// gitSnapshot commits dir's tree as it is into a new repository; "" or what failed.
func gitSnapshot(dir string) string {
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "first build"}} {
		if out, err := templateGit(dir, args...); err != nil {
			return fmt.Sprintf("%v: %v %s", args, err, firstLine(out))
		}
	}
	return ""
}

// gitDirty is git status --short since gitSnapshot, on one line; "" when nothing changed.
func gitDirty(dir string) string {
	out, err := templateGit(dir, "status", "--short", "--untracked-files=all")
	if err != nil {
		return fmt.Sprintf("git status: %v %s", err, firstLine(out))
	}
	return strings.Join(strings.Fields(strings.TrimSpace(out)), " ")
}

// hasFile reports whether a file of that name is anywhere under dir.
func hasFile(dir, name string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == name {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// templateClaims are the packs a template's members name ([java], a front end's pack = "node"),
// as their descriptors claim them, for the core's read of what jk new wrote.
func templateClaims(t *testing.T) *workspace.Claims {
	t.Helper()
	c, err := workspace.NewClaims(nil,
		workspace.PackClaim{Pack: "java", Toolchain: "jdk"},
		workspace.PackClaim{Pack: "node", Toolchain: "node", NativeFiles: []workspace.NativeFile{{Pattern: "package.json", Role: workspace.RoleMarker}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
