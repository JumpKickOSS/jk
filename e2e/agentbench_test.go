package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// The agent bench's tier 0 without a model, on both systems.
//
// The earlier repository's agent bench (bench/agent-loop) runs tier 0 as `smoke-test`: two tasks on
// a 166-line Java fixture (smoke/fixture, smoke/tasks.toml), each driven by a real coding agent, so
// every tier calls a model. This test keeps the tasks, the fixture, the preflight (jk's AGENTS.md
// section, an MCP tools/list that offers usages) and the grading (recall and precision of the
// answer's Type.method lines against the task's answer), and replaces the agent by the scripted
// oracle the bench's own harness uses (harness --driver scripted): it makes the one call the
// task's prescription names, over `jk mcp`, takes that answer as written, and for a change runs the
// task's build. Arms: the Java-only jk (its installed client and engine, on a private home copied
// from ~/.jk's bin, lib and its plugins' part of the store, a copied JDK, its own HTTP port) and jkd (this tree's jk, jkd and Java
// pack, the e2e harness's private home). Walls are measured per step.
//
//	JK_E2E_AGENTBENCH=1 TMPDIR=/var/tmp/x go test ./e2e -run TestAgentBenchTier0 -v
//
// JK_AGENTBENCH_REPO names the frozen Java-only repository (default ~/src/oss/jk-java); it is read,
// never written.
func TestAgentBenchTier0(t *testing.T) {
	if os.Getenv("JK_E2E_AGENTBENCH") == "" {
		t.Skip("opt-in: JK_E2E_AGENTBENCH=1")
	}
	repo := os.Getenv("JK_AGENTBENCH_REPO")
	if repo == "" {
		u, _ := os.UserHomeDir()
		repo = filepath.Join(u, "src", "oss", "jk-java")
	}
	smoke := filepath.Join(repo, "bench", "agent-loop", "smoke")
	var spec struct {
		Tasks map[string]benchTask `toml:"tasks"`
	}
	b, err := os.ReadFile(filepath.Join(smoke, "tasks.toml"))
	if err != nil {
		t.Skipf("no agent bench: %v", err)
	}
	if err := toml.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	var names []string
	for n, tk := range spec.Tasks {
		if !tk.OptIn {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	arms := []benchArm{oldArm(t), jkdArm(t)}
	var rows []string
	for _, arm := range arms {
		for _, name := range names {
			rows = append(rows, runBenchTask(t, arm, filepath.Join(smoke, "fixture"), name, spec.Tasks[name]))
		}
	}
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("tier 0, scripted (load %s)\n| arm | task | outcome | detail | prepare | preflight | call | verify |\n|---|---|---|---|---|---|---|---|\n%s",
		strings.Fields(string(load) + " ?")[0], strings.Join(rows, "\n"))
}

type benchTask struct {
	Kind   string   `toml:"kind"`
	Prompt string   `toml:"prompt"`
	Answer []string `toml:"answer"`
	Test   []string `toml:"test"`
	OptIn  bool     `toml:"opt-in"`
}

// benchArm is one system: how to run its jk in a sandbox, and how it turns a fixture into a
// project it builds.
type benchArm struct {
	name    string
	jk      func(dir string, args ...string) result
	mcp     func(dir string) *mcpClient
	convert func(t *testing.T, dir string)
}

func jkdArm(t *testing.T) benchArm {
	e := javaEnv(t)
	return benchArm{name: "jkd", jk: e.jk, mcp: e.mcp, convert: func(t *testing.T, dir string) {
		if _, err := manifest.RewriteWorkspace(dir, true); err != nil {
			t.Fatal(err)
		}
	}}
}

// oldArm is the Java-only jk on a private home: copies of the installed client and engine, a
// JDK 25, its plugins' part of the store; nothing of the owner's Maven repository (the fixture
// has no dependencies).
func oldArm(t *testing.T) benchArm {
	u, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	owner := filepath.Join(u, ".jk")
	if _, err := os.Stat(filepath.Join(owner, "bin", "jk")); err != nil {
		t.Skip("no installed Java jk")
	}
	base := shortTempDir(t)
	h := filepath.Join(base, "jkhome")
	cp := func(from, to string) {
		if b, err := exec.Command("cp", "-a", "--reflink=auto", from, to).CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v\n%s", from, err, b)
		}
	}
	if err := os.MkdirAll(filepath.Join(base, "jdks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	cp(filepath.Join(owner, "bin"), filepath.Join(h, "bin"))
	cp(filepath.Join(owner, "lib"), filepath.Join(h, "lib"))
	// Its own plugins (the compiler, the test runner) and what they resolve from Central: copies of
	// those parts of the store, about 470 MB and its short-name catalog; none of the IDE downloads.
	if err := os.MkdirAll(filepath.Join(h, "store", "repos"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"repos/jumpkick", "repos/jk-local", "repos/central", "metadata", "jk-layout", "sha256", "libs.global.toml"} {
		if _, err := os.Stat(filepath.Join(owner, "store", part)); err == nil {
			cp(filepath.Join(owner, "store", part), filepath.Join(h, "store", part))
		}
	}
	jdks, _ := filepath.Glob(filepath.Join(u, ".jdks", "temurin-25*"))
	for _, j := range jdks {
		if fi, err := os.Lstat(j); err == nil && fi.IsDir() {
			cp(j, filepath.Join(base, "jdks", filepath.Base(j)))
		}
	}
	port := 20944 + os.Getpid()%1000
	vars := []string{"PATH=" + filepath.Join(h, "bin") + ":/usr/bin:/bin", "LANG=C.UTF-8", "TERM=dumb", "NO_COLOR=1",
		"TMPDIR=" + os.TempDir(), "JK_HOME=" + h, "JK_STORE_DIR=" + filepath.Join(h, "store"),
		"JK_M2_LOCAL=" + filepath.Join(base, "m2"), "JK_JDKS_DIR=" + filepath.Join(base, "jdks"),
		"JK_HTTP_PORT=" + strconv.Itoa(port), "JK_SELF_UPDATE=never", "JK_NONINTERACTIVE=1", "JK_AGENTS=none"}
	vars = append(vars, privateUserEnv(t, filepath.Join(base, "user"))...)
	if err := javatest.Check(vars); err != nil {
		t.Fatal(err)
	}
	for _, kv := range vars {
		if strings.Contains(kv, owner+"/") || strings.HasSuffix(kv, owner) || strings.Contains(kv, filepath.Join(u, ".m2")) {
			t.Fatalf("would hand the owner's home to the Java jk: %s", kv)
		}
	}
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", base).Run() })
	bin := filepath.Join(h, "bin", "jk")
	run := func(dir string, args ...string) result {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, bin, args...)
		c.Dir, c.Env = dir, vars
		var out, errb strings.Builder
		c.Stdout, c.Stderr = &out, &errb
		t0 := time.Now()
		err := c.Run()
		r := result{stdout: out.String(), stderr: errb.String(), wall: time.Since(t0)}
		if ee, ok := err.(*exec.ExitError); ok {
			r.code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("jk %v: %v", args, err)
		}
		return r
	}
	t.Cleanup(func() {
		// Its engine only: the one whose command line names this private home.
		m, _ := filepath.Glob(filepath.Join(h, "state", "engine", "*.pid"))
		for _, f := range m {
			b, _ := os.ReadFile(f)
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
			if pid <= 0 || err != nil || !strings.Contains(string(cmd), h) {
				continue
			}
			_ = run(base, "engine", "stop", "--now")
			for i := 0; i < 100; i++ {
				if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err != nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err == nil {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		}
	})
	return benchArm{name: "java-only jk", jk: run, mcp: func(dir string) *mcpClient {
		c := exec.Command(bin, "mcp")
		c.Dir, c.Env = dir, vars
		return startMCP(t, c)
	}, convert: func(*testing.T, string) {}}
}

// typeMember is a Type.member a line of an answer names, as the bench's answer_key reads it.
var typeMember = regexp.MustCompile(`\b([A-Z][A-Za-z0-9_$]*)[.#]([a-z][A-Za-z0-9_$]*)\b`)

var fileExt = map[string]bool{"java": true, "kt": true, "groovy": true, "scala": true, "xml": true, "sql": true, "html": true,
	"md": true, "toml": true, "json": true, "yaml": true, "yml": true, "properties": true, "go": true, "ts": true, "js": true}

// answerOf is the Type.method set an answer names, without the subject itself.
func answerOf(text, subject string) []string {
	var out []string
	for _, m := range typeMember.FindAllStringSubmatch(text, -1) {
		k := m[1] + "." + m[2]
		if fileExt[m[2]] {
			continue // a file name (Billing.java), not a member
		}
		if k != subject && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// subjectOf is the `Type.method(Params)` a prompt names, and its Type.method.
func subjectOf(prompt string) (string, string) {
	m := regexp.MustCompile("`([A-Z][A-Za-z0-9_]*\\.[a-z][A-Za-z0-9_]*(\\([^)]*\\))?)`").FindStringSubmatch(prompt)
	if m == nil {
		return "", ""
	}
	return m[1], strings.SplitN(m[1], "(", 2)[0]
}

func runBenchTask(t *testing.T, arm benchArm, fixtureDir, name string, tk benchTask) string {
	sandbox := filepath.Join(shortTempDir(t), "sandbox")
	copyTree(t, fixtureDir, sandbox)
	arm.convert(t, sandbox)
	cell := func(outcome, detail string, ds ...time.Duration) string {
		cols := []string{arm.name, name, outcome, detail}
		for _, d := range ds {
			cols = append(cols, fmt.Sprintf("%.2f s", d.Seconds()))
		}
		for len(cols) < 8 {
			cols = append(cols, "")
		}
		return "| " + strings.Join(cols, " | ") + " |"
	}
	// Prepare, as the bench does: the baseline built, then jk's AGENTS.md section (no agent's files).
	t0 := time.Now()
	if r := arm.jk(sandbox, "-u", "-x", "-a", "build", "-S"); r.code != 0 {
		t.Logf("%s %s baseline build: %s", arm.name, name, r)
		return cell("error", "baseline build failed: "+benchLine(r.stdout+r.stderr), time.Since(t0))
	}
	if r := arm.jk(sandbox, "-u", "-x", "agents"); r.code != 0 {
		return cell("error", "jk agents failed: "+benchLine(r.stdout+r.stderr), time.Since(t0))
	}
	prepare := time.Since(t0)
	// Preflight: jk's section, and an MCP server whose tools/list offers usages.
	t1 := time.Now()
	guide, _ := os.ReadFile(filepath.Join(sandbox, "AGENTS.md"))
	if !strings.Contains(string(guide), "<!-- BEGIN:jumpkick -->") {
		return cell("preflight", "AGENTS.md has no jk section", prepare, time.Since(t1))
	}
	c := arm.mcp(sandbox)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "agentbench", "version": "1"}})
	c.notify("notifications/initialized")
	listed := map[string]bool{}
	tl := c.call("tools/list", map[string]any{})
	tools, _ := tl["tools"].([]any)
	for _, x := range tools {
		if m, ok := x.(map[string]any); ok {
			listed[fmt.Sprint(m["name"])] = true
		}
	}
	if !listed["usages"] {
		return cell("preflight", "tools/list has no usages", prepare, time.Since(t1))
	}
	if name == "smoke-callers" {
		def, _ := json.Marshal(tl)
		ext, _ := json.Marshal(c.call("tools/list", map[string]any{"extended": true}))
		var lst struct{ Tools []any }
		_ = json.Unmarshal(ext, &lst)
		t.Logf("%s tools/list: default %d tools, %d bytes; extended %d tools, %d bytes", arm.name, len(tools), len(def), len(lst.Tools), len(ext))
	}
	preflight := time.Since(t1)
	full, subject := subjectOf(tk.Prompt)
	switch tk.Kind {
	case "question":
		t2 := time.Now()
		text, isErr := c.tool("usages", map[string]any{"address": full})
		call := time.Since(t2)
		if isErr {
			return cell("red", "usages: "+benchLine(text), prepare, preflight, call)
		}
		got := answerOf(text, subject)
		hit := 0
		for _, a := range tk.Answer {
			if slices.Contains(got, a) {
				hit++
			}
		}
		recall := float64(hit) / float64(len(tk.Answer))
		precision := 0.0
		if len(got) > 0 {
			precision = float64(hit) / float64(len(got))
		}
		outcome := "green"
		if recall < 1 || precision < 1 {
			outcome = "red"
		}
		t.Logf("%s %s: usages(%s) answered %d bytes, named %v", arm.name, name, full, len(text), got)
		return cell(outcome, fmt.Sprintf("recall %.2f, precision %.2f, %d bytes", recall, precision, len(text)), prepare, preflight, call)
	default: // a change: the prescription's one call, then the task's build
		to := regexp.MustCompile("to `([a-z][A-Za-z0-9_]*)`").FindStringSubmatch(tk.Prompt)
		if !listed["rename"] || len(to) < 2 {
			return cell("red", "rename is not on tools/list", prepare, preflight)
		}
		t2 := time.Now()
		text, isErr := c.tool("rename", map[string]any{"goal": tk.Prompt, "address": full, "to": to[1]})
		call := time.Since(t2)
		if isErr {
			return cell("red", "rename: "+benchLine(text), prepare, preflight, call)
		}
		t3 := time.Now()
		args := tk.Test
		if len(args) > 0 && args[0] == "jk" {
			args = args[1:]
		}
		r := arm.jk(sandbox, args...)
		verify := time.Since(t3)
		left := 0
		_ = filepath.WalkDir(filepath.Join(sandbox, "src"), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".java") {
				b, _ := os.ReadFile(p)
				left += strings.Count(string(b), "ledger.post(") + strings.Count(string(b), "this.post(")
			}
			return nil
		})
		if r.code != 0 || left > 0 {
			return cell("red", fmt.Sprintf("build exit %d, %d old calls left", r.code, left), prepare, preflight, call, verify)
		}
		return cell("green", "renamed, built", prepare, preflight, call, verify)
	}
}

func benchLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := lines[len(lines)-1]
	if len(l) > 120 {
		l = l[:120]
	}
	return strings.ReplaceAll(l, "|", "/")
}
