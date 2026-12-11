//go:build bench

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBenchGraphMemory measures jkd's memory around graph questions through the real jk and jkd
// (BENCH.md, "The graph's memory"): the first question on a never-indexed tree, the settled
// daemon with its linker held (frozen), an edit and its question, the daemon after the idle
// linker drop (two minutes), and an edit and its question then (the linker thawed). jkd's process
// tree is sampled four times a second ("jkd" is the daemon alone).
//
//	JK_E2E_GRAPHMEM=repo|<jk checkout>|dir:<project> [JK_E2E_GRAPHMEM_QUERY=<name>] [JK_E2E_GRAPHMEM_EDIT=<rel path>] go test -tags bench ./e2e -run TestBenchGraphMemory -v -timeout 30m
//
// A jk checkout is copied and its manifests rewritten to jkd's format, as TestSelfHostJavaTree does.
// Any other project (dir:, a TypeScript one for its anchors) is copied as it is, without .git,
// target and node_modules; it needs JK_E2E_GRAPHMEM_QUERY and JK_E2E_GRAPHMEM_EDIT.
func TestBenchGraphMemory(t *testing.T) {
	which := os.Getenv("JK_E2E_GRAPHMEM")
	if which == "" {
		t.Skip("set JK_E2E_GRAPHMEM=repo or a jk checkout")
	}
	e := newEnv(t)
	var dir, q, edit string
	if src, ok := strings.CutPrefix(which, "dir:"); ok {
		dir = filepath.Join(t.TempDir(), filepath.Base(src))
		copySource(t, src, dir)
		if os.Getenv("JK_E2E_GRAPHMEM_QUERY") == "" || os.Getenv("JK_E2E_GRAPHMEM_EDIT") == "" {
			t.Fatal("dir: needs JK_E2E_GRAPHMEM_QUERY and JK_E2E_GRAPHMEM_EDIT")
		}
	} else if which == "repo" {
		dir, q, edit = copyRepo(t), "Store.PutBytes", "internal/graph/linker.go"
	} else {
		dir = filepath.Join(t.TempDir(), "jk")
		copySource(t, which, dir)
		jkdForm(t, dir)
		q, edit = "Hashing", "shared/host/src/test/java/cc/jumpkick/config/EnvValuesTest.java"
		// Its manifests have [java] tables: the Java pack must be loaded (offline; its exact tier
		// may say it cannot resolve the tree's dependencies, which the syntactic figures ignore).
		root, err := repoRoot()
		if err != nil {
			t.Fatal(err)
		}
		e.vars = append(e.vars, "JK_PACKS="+filepath.Join(root, "packs"), "JK_PACK_JAVA_OFFLINE=1")
		if h := os.Getenv("JAVA_HOME"); h != "" {
			e.vars = append(e.vars, "JAVA_HOME="+h)
		}
	}
	if v := os.Getenv("JK_E2E_GRAPHMEM_QUERY"); v != "" {
		q = v
	}
	if v := os.Getenv("JK_E2E_GRAPHMEM_EDIT"); v != "" {
		edit = v
	}
	defer stopAndWait(t, e)
	if r := e.jk(dir, "code", "status"); r.code != 0 { // starts the daemon; indexes nothing
		t.Fatalf("code status: %s", r)
	}
	settled := func(what string, d time.Duration) {
		s := sampleTree(e.home)
		time.Sleep(d)
		t.Logf("%-40s %s", what, s.done())
	}
	ask := func(what string) {
		s := sampleTree(e.home)
		r := e.jk(dir, "code", "usages", q)
		if r.code != 0 {
			t.Fatalf("%s: %s", what, r)
		}
		first, _, _ := strings.Cut(strings.TrimSpace(r.stdout), "\n")
		t.Logf("%-40s %v; %s (%s)", what, r.wall.Round(time.Millisecond), s.done(), first)
	}
	appendTo := func(text string) {
		f, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(edit)), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(text)
		f.Close()
	}
	settled("daemon started", time.Second)
	ask("first question (index)")
	settled("settled, linker held (10 s)", 10*time.Second)
	appendTo("\n// graph memory bench edit 1\n")
	ask("edit, then a question")
	settled("settled after it (10 s)", 10*time.Second)
	settled("the idle linker drop (2 min 10 s)", 130*time.Second)
	settled("settled, linker dropped (5 s)", 5*time.Second)
	appendTo("\n// graph memory bench edit 2\n")
	ask("edit, then a question (linker thawed)")
	settled("settled after it (10 s)", 10*time.Second)
}
