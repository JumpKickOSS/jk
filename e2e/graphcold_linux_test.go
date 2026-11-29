package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"jumpkick.build/jk/packs/java/manifest"
)

// TestBenchGraphCold measures graph questions through the real jk and jkd on jk's Java tree with
// the graph's files cold: after the first index, the idle unload (two minutes), and every file
// of the private home (graph state, fragment cache) and the tree evicted from the page cache
// (posix_fadvise DONTNEED, which needs no privilege: pages still mapped stay), each question in
// turn, then each again warm. jkd's RSS is logged beside each.
//
//	JK_E2E_GRAPHCOLD=<jk checkout> go test ./e2e -run TestBenchGraphCold -v -timeout 30m
func TestBenchGraphCold(t *testing.T) {
	src := os.Getenv("JK_E2E_GRAPHCOLD")
	if src == "" {
		t.Skip("set JK_E2E_GRAPHCOLD to a jk checkout")
	}
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, dir)
	if _, err := manifest.RewriteWorkspace(dir, true); err != nil {
		t.Fatal(err)
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	e.vars = append(e.vars, "JK_PACKS="+filepath.Join(root, "packs"), "JK_PACK_JAVA_OFFLINE=1")
	if h := os.Getenv("JAVA_HOME"); h != "" {
		e.vars = append(e.vars, "JAVA_HOME="+h)
	}
	defer stopAndWait(t, e)
	questions := [][]string{
		{"code", "usages", "Hashing"},
		{"code", "usages", "Hashing.sha256Hex"},
		{"code", "find", "*Tool"},
		{"code", "outline", "plugins/java-compiler/src/main/java/cc/jumpkick/java/compiler/ZincJavaCompiler.java"},
		{"code", "impact", "Hashing.sha256Hex"},
		{"code", "usages", "McpTool.call"},
	}
	ask := func(what string, q []string) {
		s := sampleTree(e.home)
		r := e.jk(dir, q...)
		first, _, _ := strings.Cut(strings.TrimSpace(r.stdout), "\n")
		if len(first) > 90 {
			first = first[:90] + "…"
		}
		t.Logf("%-6s %-60s %6d ms  exit %d  %s  (%s)", what, strings.Join(q[1:], " "), r.wall.Milliseconds(), r.code, s.done(), first)
	}
	t.Logf("load %s", loadAvg())
	ask("index", questions[0])
	time.Sleep(20 * time.Second) // the snapshot's write, the freeze
	s := sampleTree(e.home)
	time.Sleep(150 * time.Second) // the idle unload (two minutes)
	t.Logf("idle 150 s: %s", s.done())
	for _, q := range questions {
		evicted := evict(t, e.home, dir)
		ask("cold", q)
		if q[2] == questions[0][2] {
			t.Logf("(%d files evicted before each cold question)", evicted)
		}
		// The next cold question needs the graph unloaded again: ask it as the first after an
		// unload only for the first; the others are cold for the files, the graph mapped.
	}
	for _, q := range questions {
		ask("warm", q)
	}
	t.Logf("load %s", loadAvg())
}

// evict drops every regular file under the dirs from the page cache.
func evict(t *testing.T, dirs ...string) int {
	n := 0
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err != nil || !de.Type().IsRegular() {
				return nil
			}
			f, err := os.Open(p)
			if err != nil {
				return nil
			}
			if unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED) == nil {
				n++
			}
			f.Close()
			return nil
		})
	}
	return n
}
