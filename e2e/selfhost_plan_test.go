package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// TestSelfHostPlanCapture prepares jk's tree for profiling the Java host's planning apart from
// jkd: the rewritten copy and its seeded stores are written under JK_E2E_PLAN_OUT and kept, and
// one cold `jk build -S` runs with the host launched through JK_E2E_PLAN_WRAP (a program given the
// host's argv, which can record its streams). Opt-in; JK_E2E_SELFHOST names the tree.
func TestSelfHostPlanCapture(t *testing.T) {
	out, wrap := os.Getenv("JK_E2E_PLAN_OUT"), os.Getenv("JK_E2E_PLAN_WRAP")
	src := os.Getenv("JK_E2E_SELFHOST")
	if out == "" || wrap == "" || src == "" {
		t.Skip("set JK_E2E_SELFHOST, JK_E2E_PLAN_OUT and JK_E2E_PLAN_WRAP")
	}
	src = selfHostTree(t, src)
	for _, d := range []string{"stores", "capture"} {
		if err := os.RemoveAll(filepath.Join(out, d)); err != nil {
			t.Fatal(err)
		}
	}
	e := javaEnvWith(t, func(string) javatest.Stores {
		s, missing := javatest.SeedLock(t, filepath.Join(out, "stores"), filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages missing", len(missing))
		}
		return s
	})
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(out, "packs")
	if err := os.MkdirAll(filepath.Join(packs, "java"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"describe.json", "lib", "plugins", "bin", "agents"} {
		_ = os.Symlink(filepath.Join(root, "packs", "java", f), filepath.Join(packs, "java", f))
	}
	b, err := os.ReadFile(filepath.Join(root, "packs", "java", "pack.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	host := d["host"].(map[string]any)
	host["argv"] = append([]any{wrap}, host["argv"].([]any)...)
	b, _ = json.MarshalIndent(d, "", "  ")
	if err := os.WriteFile(filepath.Join(packs, "java", "pack.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	e.vars = append(e.vars, "JK_PACKS="+packs, "JK_A1_CAPTURE="+filepath.Join(out, "capture"), "JK_PLAN_CACHE=0", "JK_PACK_TIMINGS=1")
	// JK_E2E_PLAN_VARS: more of jkd's variables, ';'-separated (JK_GRAPH_FACTS=0, JK_PACK_JAVAC_JVM_ARGS=…).
	for _, kv := range strings.Split(os.Getenv("JK_E2E_PLAN_VARS"), ";") {
		if strings.Contains(kv, "=") {
			e.vars = append(e.vars, kv)
		}
	}
	rss := sampleTree(e.home)
	tree := filepath.Join(out, "jk")
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	copySource(t, src, tree)
	if _, err := manifest.RewriteWorkspace(tree, true); err != nil {
		t.Fatal(err)
	}
	r := e.jk(tree, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("cold build: %s", r)
	}
	t.Logf("cold build: %v; %s", r.wall, rss.done())
	stopAndWait(t, e)
}
