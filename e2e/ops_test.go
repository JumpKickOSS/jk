package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestHousekeepingVerbs drives the verbs around a build through the real jk and jkd on a Go
// workspace of two members: explain says why steps ran (a first run, then the input an edit
// moved), clean removes the output tree and the next build restores it from the cache, the cache
// and storage tables, a prune, jobs and cancel with nothing running, selective over a changed
// file, and a nuke that stops the daemon and empties the caches.
func TestHousekeepingVerbs(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "duo")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "explain")
	if r.code != 0 || !strings.Contains(r.stdout, "first run") {
		t.Fatalf("explain after the first build: %s", r)
	}

	// An edit to lib moves lib's inputs: explain names the file.
	lib := filepath.Join(dir, "lib", "lib.go")
	src, _ := os.ReadFile(lib)
	write(t, lib, strings.Replace(string(src), "returns a greeting.", "returns a greeting (edited).", 1))
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after the edit: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "explain")
	if r.code != 0 {
		t.Fatalf("explain -O jsonl: %s", r)
	}
	moved := false
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "explain-step" || ev["member"] != "lib" {
			continue
		}
		if !strings.Contains(ev["reason"].(string), "key changed since run 1") {
			t.Errorf("lib step %v: reason %q", ev["step"], ev["reason"])
		}
		b, _ := json.Marshal(ev["changes"])
		if strings.Contains(string(b), "lib.go") {
			moved = true
		}
	}
	if !moved {
		t.Fatalf("explain names no change to lib.go:\n%s", r.stdout)
	}
	if r := e.jk(dir, "explain", "-A", "1"); r.code != 0 || !strings.Contains(r.stdout, "Run 1 (build)") {
		t.Fatalf("explain -A 1: %s", r)
	}

	// clean: the output tree goes, the caches stay, and the next build restores from them.
	target := filepath.Join(dir, "target")
	if !dirExists(target) {
		t.Fatalf("no output tree at %s", target)
	}
	if r := e.jk(dir, "clean", "--dry-run"); r.code != 0 || !strings.Contains(r.stdout, "Would remove") || !dirExists(target) {
		t.Fatalf("clean --dry-run: %s", r)
	}
	if r := e.jk(dir, "clean", "-m", "app"); r.code != 0 || dirExists(filepath.Join(target, "app")) || !dirExists(filepath.Join(target, "lib")) {
		t.Fatalf("clean -m app: %s", r)
	}
	if r := e.jk(dir, "clean"); r.code != 0 || dirExists(target) {
		t.Fatalf("clean: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build after clean: %s", r)
	}
	for step, st := range stepStatuses(t, r.stdout) {
		// A passed go test step is kept (the output tree it left is not part of its key).
		if st != "cached" {
			t.Errorf("after clean, step %s was %s, want cached (restored)", step, st)
		}
	}

	// The cache and the home.
	r = e.jk(dir, "-O", "jsonl", "cache", "usage")
	if r.code != 0 || !strings.Contains(r.stdout, `"name":"cache/cas"`) || !strings.Contains(r.stdout, `"name":"cache/actions"`) {
		t.Fatalf("cache usage: %s", r)
	}
	// The one place to read the cache's truth: its bytes against its limit, where the limit came
	// from, the disk, and the last pass.
	for _, want := range []string{`"type":"cache-usage-total"`, `"limitBytes":`, `"limitSource":"`, `"freeBytes":`, `"lowBelowBytes":`, `"journalBytes":`} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("cache usage lacks %s: %s", want, r.stdout)
		}
	}
	if r := e.jk(dir, "storage"); r.code != 0 || !strings.Contains(r.stdout, "journal") {
		t.Fatalf("storage: %s", r)
	}
	if r := e.jk(dir, "cache", "dir"); r.code != 0 || strings.TrimSpace(r.stdout) != filepath.Join(e.home, "cache") {
		t.Fatalf("cache dir: %s", r)
	}
	if r := e.jk(dir, "cache", "clean"); r.code != 0 || !strings.Contains(r.stdout, "Finished cleaning the cache") {
		t.Fatalf("cache clean: %s", r)
	}
	// A pruned cache still serves the build: nothing it holds was unused long enough to go.
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build after cache clean: %s", r)
	}
	for step, st := range stepStatuses(t, r.stdout) {
		if st != "cached" {
			t.Errorf("after cache clean, step %s was %s, want cached", step, st)
		}
	}
	if r := e.jk(dir, "explain"); r.code != 0 || !strings.Contains(r.stdout, "from the cache") || strings.Contains(r.stdout, "key changed") {
		t.Fatalf("explain of a build served from the cache: %s", r)
	}

	// jobs and cancel with nothing running.
	if r := e.jk(dir, "jobs"); r.code != 0 || !strings.Contains(r.stdout, "No job is running") || !strings.Contains(r.stdout, "Recent runs") {
		t.Fatalf("jobs: %s", r)
	}
	if r := e.jk(dir, "cancel"); r.code != 0 || !strings.Contains(r.stdout, "Nothing to cancel") {
		t.Fatalf("cancel: %s", r)
	}
	if r := e.jk(dir, "cancel", "x"); r.code != 64 {
		t.Fatalf("cancel x: want a usage error: %s", r)
	}

	// selective: a change in lib reaches lib and app; one in app only app.
	r = e.jk(dir, "selective", "resolve", "--files", "lib/lib.go")
	if r.code != 0 || !strings.Contains(r.stdout, "lib\n") || !strings.Contains(r.stdout, "app  (through lib)") {
		t.Fatalf("selective resolve lib: %s", r)
	}
	r = e.jk(dir, "selective", "resolve", "--files", "app/main.go")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "app" {
		t.Fatalf("selective resolve app: %s", r)
	}
	r = e.jk(dir, "selective", "resolve", "--files", "jk.toml")
	if r.code != 0 || !strings.Contains(r.stdout, "lib") || !strings.Contains(r.stdout, "app") {
		t.Fatalf("selective resolve jk.toml: %s", r)
	}
	if _, err := exec.LookPath("git"); err == nil {
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "HOME="+e.user, "GIT_CONFIG_NOSYSTEM=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		write(t, filepath.Join(dir, ".gitignore"), "target/\n")
		git("init", "-q", "-b", "main")
		git("add", ".")
		git("commit", "-q", "-m", "base")
		write(t, filepath.Join(dir, "app", "main.go"), strings.Replace(readFile(t, filepath.Join(dir, "app", "main.go")), "package main", "// edited\npackage main", 1))
		r = e.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main")
		if r.code != 0 || !strings.Contains(r.stdout, `"files":["app/main.go"]`) || strings.Contains(r.stdout, `"member":"lib"`) {
			t.Fatalf("selective --since main: %s", r)
		}
		r = e.jk(dir, "selective", "run", "build", "--since", "main")
		if r.code != 0 {
			t.Fatalf("selective run build: %s", r)
		}
		// A committed change is measured from the revision named: --since reaches jkd.
		git("commit", "-q", "-am", "edit")
		r = e.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "HEAD~1")
		if r.code != 0 || !strings.Contains(r.stdout, `"files":["app/main.go"]`) {
			t.Fatalf("selective --since HEAD~1 after a commit: %s", r)
		}
	}

	// stats, tasks and inspect over the runs so far.
	r = e.jk(dir, "stats")
	if r.code != 0 || !strings.Contains(r.stdout, "Steps served from the cache") || !strings.Contains(r.stdout, "Build time avoided") {
		t.Fatalf("stats: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "stats", "--since", "all")
	if r.code != 0 || !strings.Contains(r.stdout, `"type":"stats"`) || strings.Contains(r.stdout, `"cachedSteps":0,`) {
		t.Fatalf("stats -O jsonl: %s", r)
	}
	if r := e.jk(dir, "stats", "--since", "yesterday"); r.code != 64 {
		t.Fatalf("stats --since yesterday: want a usage error: %s", r)
	}
	if r := e.jk(dir, "tasks"); r.code != 0 || !strings.Contains(r.stdout, "go:build") || !strings.Contains(r.stdout, "lib") {
		t.Fatalf("tasks: %s", r)
	}
	if r := e.jk(dir, "tasks", "inspect", "go:build", "-m", "lib"); r.code != 0 || !strings.Contains(r.stdout, "Why") || !strings.Contains(r.stdout, "cache hit") {
		t.Fatalf("inspect: %s", r)
	}

	// nuke: refused without -y off a terminal; with it, the daemon stops and the caches go.
	if r := e.jk(dir, "cache", "nuke"); r.code == 0 {
		t.Fatalf("cache nuke without -y: %s", r)
	}
	if r := e.jk(dir, "cache", "nuke", "-y"); r.code != 0 || !strings.Contains(r.stdout, "Nuked") || dirExists(filepath.Join(e.home, "cache", "cas")) {
		t.Fatalf("cache nuke -y: %s", r)
	}
	// Nothing is left: jkd writes its plan bindings and digests into the cache on its way out, and
	// the nuke returned only once it had exited (before, a nuke on Windows was refused the rename
	// while jkd held one of them; elsewhere jkd wrote a new cache after the old one went).
	if left, _ := filepath.Glob(filepath.Join(e.home, "cache*")); len(left) != 0 {
		t.Fatalf("the nuke left %v", left)
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build after nuke: %s", r)
	}
	ran := false
	for _, st := range stepStatuses(t, r.stdout) {
		ran = ran || st == "succeeded"
	}
	if !ran {
		t.Fatalf("a build after the nuke ran nothing:\n%s", r)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestJavaToolchainVerbs drives jk toolchain through the Java pack's kind, spelled as the earlier
// client did (jk jdk …): list, home, pin into the lock (an exact pin binds: one naming a JDK that
// does not exist fails the build), remove the pin, verify.
func TestJavaToolchainVerbs(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	r := e.jk(dir, "jdk")
	if r.code != 0 || !strings.Contains(r.stdout, "jdk:") {
		t.Fatalf("jk jdk: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "toolchain", "list", "jdk")
	if r.code != 0 {
		t.Fatalf("toolchain list jdk: %s", r)
	}
	var version string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "toolchain" && version == "" {
			version, _ = ev["version"].(string)
		}
	}
	if version == "" {
		t.Fatalf("no JDK listed:\n%s", r.stdout)
	}
	if r := e.jk(dir, "jdk", "home", version); r.code != 0 || !dirExists(strings.TrimSpace(r.stdout)) {
		t.Fatalf("jk jdk home %s: %s", version, r)
	}
	if r := e.jk(dir, "jdk", "pin", version, "--exact"); r.code != 0 {
		t.Fatalf("jk jdk pin: %s", r)
	}
	lockFile := filepath.Join(dir, "jk-lock.toml")
	lock := readFile(t, lockFile)
	if !strings.Contains(lock, "[[toolchain]]\nkind = \"jdk\"\nexact = true") {
		t.Fatalf("the lock has no exact jdk pin:\n%s", lock)
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build with the pin: %s", r)
	}
	// The lock's pin binds: one naming a JDK nobody has fails the build.
	bogus := strings.Replace(lock, "toolchain = \"toolchain:jdk:", "toolchain = \"toolchain:jdk:nobody-", 1)
	write(t, lockFile, bogus)
	if r := e.jk(dir, "build", "-S"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "nobody-") {
		t.Fatalf("a build pinned to a missing JDK: %s", r)
	}
	if r := e.jk(dir, "jdk", "pin", "--remove"); r.code != 0 || strings.Contains(readFile(t, lockFile), "[[toolchain]]") {
		t.Fatalf("jk jdk pin --remove: %s\n%s", r, readFile(t, lockFile))
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build after the pin went: %s", r)
	}
	if r := e.jk(dir, "jdk", "verify"); r.code != 0 {
		t.Fatalf("jk jdk verify: %s", r)
	}
	if r := e.jk(dir, "jdk", "uninstall", version); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "only installs jk made") {
		t.Fatalf("uninstalling a JDK jk did not install: %s", r)
	}
}

// TestMCPHousekeepingTools calls the housekeeping tools over MCP on a Go workspace: run starts the
// app and waits for the port it logs (READY), logs tails it, stop ends it; explain, disk (a
// preview, then a prune), affected_tests over an uncommitted edit, doctor and machine.
func TestMCPHousekeepingTools(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "duo")
	// The app takes a free port itself and logs it: a port the test picked and let go could be
	// taken by another process before the app binds it, and the app would exit before ready.
	write(t, filepath.Join(dir, "app", "main.go"), `// Command app greets over HTTP.
package main

import (
	"fmt"
	"net"
	"net/http"

	"example.com/lib"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, lib.Greet("web")) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	fmt.Println("listening on", ln.Addr())
	_ = http.Serve(ln, nil)
}
`)
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")

	text, isErr := c.tool("run", map[string]any{"action": "start", "timeout_s": 120})
	m := regexp.MustCompile(`answers on port (\d+)`).FindStringSubmatch(text)
	if isErr || !strings.HasPrefix(text, "READY") || m == nil {
		t.Fatalf("run start: %q (isError %v)\n%s", text, isErr, c.stderrText())
	}
	t.Logf("run start: %s", strings.SplitN(text, "\n", 2)[0]) // how long the app took to answer
	port, _ := strconv.Atoi(m[1])
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		t.Fatalf("the app does not answer: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "hello, web") {
		t.Fatalf("the app answered %q", body)
	}
	if text, _ := c.tool("run", map[string]any{"action": "logs", "request": "listening"}); !strings.Contains(text, "listening on") {
		t.Fatalf("run logs: %q", text)
	}
	if text, _ := c.tool("run", map[string]any{"action": "stop"}); !strings.HasPrefix(text, "stopped") {
		t.Fatalf("run stop: %q", text)
	}
	if _, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/"); err == nil {
		t.Fatalf("the app still answers after stop")
	}

	if text, isErr := c.tool("explain", map[string]any{}); isErr || !strings.Contains(text, "first run") {
		t.Fatalf("explain: %q", text)
	}
	if text, isErr := c.tool("disk", map[string]any{"action": "usage"}); isErr || !strings.Contains(text, "cache/cas") || !strings.Contains(text, "limitBytes") {
		t.Fatalf("disk usage: %q", text)
	}
	if text, isErr := c.tool("disk", map[string]any{"action": "clean"}); isErr || !strings.Contains(text, "confirm=true") {
		t.Fatalf("disk clean preview: %q", text)
	}
	if text, isErr := c.tool("disk", map[string]any{"action": "clean", "confirm": true}); isErr || !strings.Contains(text, "evicted") {
		t.Fatalf("disk clean: %q", text)
	}
	text, isErr = c.tool("doctor", map[string]any{})
	if isErr || !strings.Contains(text, "toolchain go") || !strings.Contains(text, "project") {
		t.Fatalf("doctor: %q", text)
	}
	if text, isErr := c.tool("machine", map[string]any{}); isErr || !strings.Contains(text, runtime.GOARCH) {
		t.Fatalf("machine: %q", text)
	}
	if _, err := exec.LookPath("git"); err == nil {
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "HOME="+e.user, "GIT_CONFIG_NOSYSTEM=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		write(t, filepath.Join(dir, ".gitignore"), "target/\n")
		git("init", "-q", "-b", "main")
		git("add", ".")
		git("commit", "-q", "-m", "base")
		lib := filepath.Join(dir, "lib", "lib.go")
		write(t, lib, strings.Replace(readFile(t, lib), "returns a greeting.", "returns a greeting (edited).", 1))
		text, isErr = c.tool("affected_tests", map[string]any{})
		if isErr || !strings.Contains(text, "lib") {
			t.Fatalf("affected_tests: %q", text)
		}
		t.Logf("affected_tests: %s", text)
	}
}

// TestShellHook evaluates jk's shell hook in a real bash on a Java project: in the project the
// JDK its member asks for is JAVA_HOME and first on PATH; out of it both are as they were. With no
// daemon running the hook starts none.
func TestShellHook(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil || runtime.GOOS == "windows" {
		t.Skip("no bash (on Windows: TestShellHookPowerShell)")
	}
	e := javaEnv(t)
	// The hook's shell has no JAVA_HOME (the hook is what sets it), so the JDK must be one jkd
	// finds by itself: in the private home's ~/.jdks, where a user's IDE puts one. Without it the
	// hook found a JDK only where the machine had one in a system directory (Linux's
	// /usr/lib/jvm), never on a Mac whose only JDK the test's JAVA_HOME named.
	if err := os.MkdirAll(filepath.Join(e.user, ".jdks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(jdkHome(), filepath.Join(e.user, ".jdks", "jdk-under-test")); err != nil {
		t.Fatal(err)
	}
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	jk := filepath.Join(bin, exe("jk"))
	script := `export PATH="` + filepath.Join(e.home, "bin") + `:$PATH"
p0="$PATH"
eval "$('` + jk + `' activate bash)"
echo "in=$JAVA_HOME"
echo "path=${PATH%%:*}"
cd /
_jk_hook
echo "out=${JAVA_HOME:-none}"
[ "$PATH" = "$p0" ] || echo "path changed: $PATH"
`
	r := e.run(dir, []string{"JAVA_HOME="}, "bash", "--noprofile", "--norc", "-c", script)
	if r.code != 0 {
		t.Fatalf("bash: %s", r)
	}
	var in, out, path string
	for _, l := range strings.Split(r.stdout, "\n") {
		switch {
		case strings.HasPrefix(l, "in="):
			in = strings.TrimPrefix(l, "in=")
		case strings.HasPrefix(l, "out="):
			out = strings.TrimPrefix(l, "out=")
		case strings.HasPrefix(l, "path="):
			path = strings.TrimPrefix(l, "path=")
		}
	}
	if in == "" || !dirExists(in) || path != filepath.Join(in, "bin") {
		t.Fatalf("in the project JAVA_HOME=%q, PATH starts %q:\n%s", in, path, r)
	}
	if out != "none" || strings.Contains(r.stdout, "path changed") {
		t.Fatalf("out of the project JAVA_HOME=%q:\n%s", out, r)
	}
	e.stopDaemon()
	r = e.run(dir, []string{"JAVA_HOME="}, jk, "hook-env", "-s", "bash")
	if r.code != 0 || !strings.Contains(r.stdout, "export JAVA_HOME=") {
		t.Fatalf("hook-env with no daemon (should read cached/offline activation): %s", r)
	}
	if st := e.run(dir, nil, jk, "-O", "jsonl", "status"); !strings.Contains(st.stdout, `"running":false`) {
		t.Fatalf("the hook started a daemon: %s", st)
	}
}

// TestShellHookPowerShell is TestShellHook in PowerShell (pwsh and Windows PowerShell 5.1):
// jk activate pwsh / powershell puts the member's JDK on JAVA_HOME and first on PATH in the
// project, handles unchanged prompts without error, survives re-sourcing, and takes both away
// out of the project.
func TestShellHookPowerShell(t *testing.T) {
	type psHost struct {
		shell string
		bin   string
	}
	var hosts []psHost
	if p, err := exec.LookPath("pwsh"); err == nil {
		hosts = append(hosts, psHost{shell: "pwsh", bin: p})
	}
	if p, err := exec.LookPath("powershell"); err == nil {
		hosts = append(hosts, psHost{shell: "powershell", bin: p})
	}
	if len(hosts) == 0 {
		t.Skip("no PowerShell")
	}
	e := javaEnv(t)
	var runnable []psHost
	for _, h := range hosts {
		// A pwsh installed as a .NET tool (<dotnet>/tools/pwsh) is a shim that finds its runtime
		// through DOTNET_ROOT, which the private environment drops: it names the runtime's directory,
		// read and never written.
		if root := dotnetRoot(h.bin); root != "" {
			e.vars = append(e.vars, "DOTNET_ROOT="+root)
		}
		if r := e.run(t.TempDir(), nil, h.bin, "-NoProfile", "-NonInteractive", "-Command", "exit 0"); r.code == 0 {
			runnable = append(runnable, h)
		}
	}
	if len(runnable) == 0 {
		t.Skip("no PowerShell starts in a private environment (a .NET tool shim wants DOTNET_ROOT)")
	}
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	jk := filepath.Join(bin, exe("jk"))
	sep := string(os.PathListSeparator)
	for _, h := range runnable {
		t.Run(h.shell, func(t *testing.T) {
			script := `$ErrorActionPreference = 'Stop'
$Env:PATH = '` + filepath.Join(e.home, "bin") + sep + `' + $Env:PATH
$p0 = $Env:PATH
function global:prompt { 'PS> ' }
& '` + jk + `' activate ` + h.shell + ` | Out-String | Invoke-Expression
"in=$Env:JAVA_HOME"
"path=$(($Env:PATH -split '` + sep + `')[0])"
prompt | Out-Null
& '` + jk + `' activate ` + h.shell + ` | Out-String | Invoke-Expression
prompt | Out-Null
Set-Location ([IO.Path]::GetPathRoot((Get-Location).Path))
prompt | Out-Null
prompt | Out-Null
"out=$(if ($Env:JAVA_HOME) { $Env:JAVA_HOME } else { 'none' })"
if ($Env:PATH -ne $p0) { "path changed: $Env:PATH" }
`
			r := e.run(dir, []string{"JAVA_HOME="}, h.bin, "-NoProfile", "-NonInteractive", "-Command", script)
			if r.code != 0 {
				t.Fatalf("%s: %s", h.shell, r)
			}
			var in, out, path string
			for _, l := range strings.Split(strings.ReplaceAll(r.stdout, "\r", ""), "\n") {
				switch {
				case strings.HasPrefix(l, "in="):
					in = strings.TrimPrefix(l, "in=")
				case strings.HasPrefix(l, "out="):
					out = strings.TrimPrefix(l, "out=")
				case strings.HasPrefix(l, "path="):
					path = strings.TrimPrefix(l, "path=")
				}
			}
			if in == "" || !dirExists(in) || path != filepath.Join(in, "bin") {
				t.Fatalf("in the project JAVA_HOME=%q, PATH starts %q:\n%s", in, path, r)
			}
			if out != "none" || strings.Contains(r.stdout, "path changed") {
				t.Fatalf("out of the project JAVA_HOME=%q:\n%s", out, r)
			}
		})
	}
}

// dotnetRoot is the .NET runtime a tool shim at exe needs: $DOTNET_ROOT, else the directory above
// the shim's tools directory when it holds the dotnet host; "" when neither.
func dotnetRoot(exe string) string {
	if r := os.Getenv("DOTNET_ROOT"); r != "" {
		return r
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	tools := filepath.Dir(exe)
	if filepath.Base(tools) != "tools" {
		return ""
	}
	root := filepath.Dir(tools)
	if fi, err := os.Stat(filepath.Join(root, "dotnet"+filepath.Ext(exe))); err != nil || fi.IsDir() {
		return ""
	}
	return root
}

// An output tree committed as a link out of the workspace, in one home, each subtest a fresh copy
// of the duo fixture: clean refuses it, then build does (the build's subtest is last: it names a
// directory in the home's config.toml and restarts the daemon).
func TestLinkedOutputTreeRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	e := newEnv(t)
	t.Run("clean", func(t *testing.T) { cleanRefusesALinkedOutputTree(t, e.sub(t)) })
	t.Run("build", func(t *testing.T) { buildRefusesALinkedOutputTree(t, e.sub(t)) })
}

// cleanRefusesALinkedOutputTree: a repository can commit `target` as a link out of the workspace:
// `jk clean -m <member>` once removed <wherever it pointed>/<member>. It refuses to clean through
// the link and removes nothing.
func cleanRefusesALinkedOutputTree(t *testing.T, e *env) {
	dir := fixture(t, "duo")
	victim := t.TempDir()
	precious := filepath.Join(victim, "app", "precious.txt")
	if err := os.MkdirAll(filepath.Dir(precious), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, precious, "keep me\n")
	if err := os.Symlink(victim, filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	r := e.jk(dir, "clean", "-m", "app")
	if _, err := os.Stat(precious); err != nil {
		t.Fatalf("clean -m app removed a file through the linked target: %v\n%s", err, r)
	}
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is a link") {
		t.Fatalf("clean -m app through a linked target: %s", r)
	}
}

// Tests get the caller's environment, but not the two jk secrets SECURITY.md keeps from them: the
// remote cache's token (jkd's own) and the signing key's passphrase (a publish's).
func jobSecretsStayOutOfTests(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "calc", "secrets_test.go"), `package calc

import (
	"os"
	"testing"
)

func TestTheSecretsAreNotHere(t *testing.T) {
	if os.Getenv("PLAIN_CANARY") != "seen" {
		t.Fatal("the caller's environment did not reach the test")
	}
	for _, n := range []string{"JK_CACHE_REMOTE_TOKEN", "JK_GPG_PASSPHRASE"} {
		if _, ok := os.LookupEnv(n); ok {
			t.Errorf("%s reached the test", n)
		}
	}
}
`)
	r := e.run(dir, []string{"PLAIN_CANARY=seen", "JK_CACHE_REMOTE_TOKEN=canary-remote", "JK_GPG_PASSPHRASE=canary-pass"},
		filepath.Join(bin, exe("jk")), "test")
	if r.code != 0 {
		t.Fatalf("jk test with the secrets set: %s", r)
	}
}

// buildRefusesALinkedOutputTree, the review's shape: a repository commits its output directory as
// a link out of the workspace, and its members are named like directories there. A plain `jk
// build` (of a Go workspace, which otherwise runs no project code) once cleared and rewrote <where
// it pointed>/<member>. It refuses before anything is cleared or written, naming the link, and
// touches nothing outside; the results file is not written through the link either. A link into a
// directory the user names in their own config.toml ([build] output-links-into) is honoured.
func buildRefusesALinkedOutputTree(t *testing.T, e *env) {
	dir := fixture(t, "duo")
	victim := t.TempDir()
	var precious []string
	for _, m := range []string{"app", "lib"} {
		f := filepath.Join(victim, m, "precious.txt")
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, f, "keep me\n")
		precious = append(precious, f)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	untouched := func() {
		t.Helper()
		for _, f := range precious {
			if b, err := os.ReadFile(f); err != nil || string(b) != "keep me\n" {
				t.Fatalf("%s was changed through the linked target: %v", f, err)
			}
		}
		var extra []string
		_ = filepath.Walk(victim, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() && !slices.Contains(precious, p) {
				extra = append(extra, p)
			}
			return nil
		})
		if len(extra) > 0 {
			t.Fatalf("written through the linked target: %v", extra)
		}
	}
	r := e.jk(dir, "build")
	untouched()
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is a link") {
		t.Fatalf("build through a linked target: %s", r)
	}
	if r := e.jk(dir, "test"); r.code == 0 {
		t.Fatalf("test through a linked target: %s", r)
	}
	untouched()

	// The user's own say: outputs on another disk through a link, named in jk's config.toml.
	fast := t.TempDir()
	if err := os.Remove(filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fast, filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.home, "config.toml"), "[build]\noutput-links-into = ["+strconv.Quote(fast)+"]\n")
	e.stopDaemon()
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build into the user's named directory: %s", r)
	}
	if _, err := os.Stat(filepath.Join(fast, "jk-results.md")); err != nil {
		t.Fatalf("no results file in the user's named directory: %v", err)
	}
	untouched()
}
