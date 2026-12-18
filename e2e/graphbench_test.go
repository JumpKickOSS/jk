//go:build bench

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/packs/java/javatest"
)

// The earlier repository's graph-retrieval bench (bench/graph-retrieval), on both systems: its
// questions (questions/<repo>.json: callers, implementers, overrides, definition, with the
// compiler's truth from Truth.java), its corpus (set up once by its `bench setup` under
// $GRAPH_RETRIEVAL_HOME, default ~/.cache/jk-bench/graph-retrieval; copied, never written) and its
// grading (a truth entity counts when the answer cites a line inside it or names it), asked over
// each system's `jk mcp` with the calls its jk-tool arm makes on the CLI: usages(address=Owner.m),
// find(implements=T), find(name=m, kind=method, implements=Owner), read(address=Owner.m,
// view=headline). No model is called. Arms as in TestAgentBenchTier0; jkd's store is seeded from
// the repository's lock (javatest.SeedLock).
//
//	JK_E2E_AGENTBENCH=1 TMPDIR=/var/tmp/x go test -tags bench ./e2e -run TestGraphRetrievalBench -v
//
// JK_GR_REPOS picks the repositories (comma-separated; default commons-cli).
func TestGraphRetrievalBench(t *testing.T) {
	if os.Getenv("JK_E2E_AGENTBENCH") == "" {
		t.Skip("opt-in: JK_E2E_AGENTBENCH=1")
	}
	repo := os.Getenv("JK_AGENTBENCH_REPO")
	if repo == "" {
		u, _ := os.UserHomeDir()
		repo = filepath.Join(u, "src", "oss", "jk-java")
	}
	corpus := os.Getenv("GRAPH_RETRIEVAL_HOME")
	if corpus == "" {
		u, _ := os.UserHomeDir()
		corpus = filepath.Join(u, ".cache", "jk-bench", "graph-retrieval")
	}
	names := strings.Split(os.Getenv("JK_GR_REPOS"), ",")
	if names[0] == "" {
		names = []string{"commons-cli"}
	}
	alone(t) // one corpus at a time: its walls are the figures
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			var qs grQuestions
			b, err := os.ReadFile(filepath.Join(repo, "bench", "graph-retrieval", "questions", name+".json"))
			if err != nil {
				t.Skipf("no questions: %v", err)
			}
			if err := json.Unmarshal(b, &qs); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(corpus, "repos", name)
			if _, err := os.Stat(filepath.Join(src, "jk.toml")); err != nil {
				t.Skipf("%s is not set up (the earlier repository's bench/graph-retrieval/bench setup): %v", src, err)
			}
			e := javaEnvWith(t, func(dir string) javatest.Stores {
				s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
				if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
					t.Skipf("%d packages %s's lock names are not on this machine; JK_E2E_NETWORK=1 lets jkd fetch them", len(missing), name)
				}
				return s
			})
			arms := []benchArm{oldArm(t), {name: "jkd", jk: e.jk, mcp: e.mcp, convert: func(t *testing.T, dir string) {
				jkdForm(t, dir)
				lockTree(t, e, dir)
			}}}
			var summary []string
			for _, arm := range arms {
				summary = append(summary, grArm(t, arm, src, qs)...)
			}
			load, _ := os.ReadFile("/proc/loadavg")
			t.Logf("graph retrieval, %s (%d lines, %d questions; load %s)\n| arm | kind | questions | recall | precision | tokens (median) | wall (median) |\n|---|---|---|---|---|---|---|\n%s",
				name, qs.Loc, len(qs.Questions), strings.Fields(string(load) + " ?")[0], strings.Join(summary, "\n"))
		})
	}
}

type grQuestions struct {
	Loc       int `json:"loc"`
	Questions []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Question string `json:"question"`
		Subject  struct {
			Label string `json:"label"`
		} `json:"subject"`
		Truth []grTruth `json:"truth"`
	} `json:"questions"`
}

type grTruth struct {
	Label string `json:"label"`
	Path  string `json:"path"`
	Lines []int  `json:"lines"`
}

// grMaterialise is the corpus repository as the bench's sandboxes are: tracked files at HEAD,
// its jk manifests, and no other build tool's files.
func grMaterialise(t *testing.T, src, dst string) {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	archive := exec.Command("git", "-C", src, "archive", "HEAD")
	tar := exec.Command("tar", "-x") // in dst, not -C dst: GNU tar reads C:\… as a remote host
	tar.Dir = dst
	pipe, _ := archive.StdoutPipe()
	tar.Stdin = pipe
	if err := tar.Start(); err != nil {
		t.Fatal(err)
	}
	if err := archive.Run(); err != nil {
		t.Fatal(err)
	}
	if err := tar.Wait(); err != nil {
		t.Fatal(err)
	}
	_ = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "target" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if !d.IsDir() && (d.Name() == "jk.toml" || d.Name() == "jk-lock.toml") {
			rel, _ := filepath.Rel(src, p)
			if fi, err := os.Stat(filepath.Dir(filepath.Join(dst, rel))); err == nil && fi.IsDir() {
				b, _ := os.ReadFile(p)
				write(t, filepath.Join(dst, rel), string(b))
			}
		}
		return nil
	})
	_ = filepath.WalkDir(dst, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (d.Name() == "pom.xml" || strings.HasPrefix(d.Name(), "build.gradle") ||
			strings.HasPrefix(d.Name(), "settings.gradle") || strings.HasPrefix(d.Name(), "mvnw") || strings.HasPrefix(d.Name(), "gradlew")) {
			_ = os.Remove(p)
		}
		return nil
	})
}

var grMention = regexp.MustCompile(`(?P<path>[\w./\-]+\.(?:java|kt|kts|groovy))(?:\s+loc=L|:L?|#L|#line=|\s+line\s+|\s*\(line\s+|:)(?P<line>\d+)`)

type grMention2 struct {
	path string
	line int
}

func grMentions(text string) []grMention2 {
	seen := map[grMention2]bool{}
	var out []grMention2
	for _, m := range grMention.FindAllStringSubmatch(text, -1) {
		var n int
		fmt.Sscan(m[2], &n)
		k := grMention2{strings.TrimPrefix(m[1], "./"), n}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func grSame(a, b string) bool {
	return a == b || strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a)
}

func grQualified(t grTruth) string {
	p := "/" + t.Path
	for _, root := range []string{"/java/", "/kotlin/", "/groovy/"} {
		if i := strings.Index(p, root); i >= 0 {
			rest := p[i+len(root):]
			if j := strings.LastIndex(rest, "/"); j >= 0 {
				return strings.ReplaceAll(rest[:j], "/", ".") + "." + t.Label
			}
			return t.Label
		}
	}
	return t.Label
}

// grGrade is the bench's grade(): recall over the truth, precision over the cited lines.
func grGrade(kind string, truth []grTruth, text string) (recall float64, precision float64, hasPrecision bool) {
	ms := grMentions(text)
	inside := func(m grMention2, tr grTruth) bool {
		return grSame(m.path, tr.Path) && len(tr.Lines) == 2 && tr.Lines[0]-4 <= m.line && m.line <= tr.Lines[1]
	}
	found := 0
	for _, tr := range truth {
		name := tr.Label
		if kind == "implementers" {
			name = grQualified(tr)
		}
		named := regexp.MustCompile(`(?:^|[^\w$])` + regexp.QuoteMeta(name) + `(?:[^\w$]|$)`).MatchString(text)
		for _, m := range ms {
			if inside(m, tr) {
				named = true
			}
		}
		if named {
			found++
		}
	}
	useful := 0
	for _, m := range ms {
		for _, tr := range truth {
			if inside(m, tr) {
				useful++
				break
			}
		}
	}
	recall = float64(found) / float64(len(truth))
	if len(ms) > 0 {
		return recall, float64(useful) / float64(len(ms)), true
	}
	return recall, 0, false
}

// grArm builds a copy with arm's system and asks every question over its MCP: one row per kind.
func grArm(t *testing.T, arm benchArm, src string, qs grQuestions) []string {
	tree := filepath.Join(shortTempDir(t), "repo")
	grMaterialise(t, src, tree)
	arm.convert(t, tree)
	r := arm.jk(tree, "-u", "-x", "-a", "build", "-S")
	if r.code != 0 {
		t.Logf("%s build: %s", arm.name, r)
		return []string{fmt.Sprintf("| %s | (build failed: exit %d) | | | | | |", arm.name, r.code)}
	}
	c := arm.mcp(tree)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "graphbench", "version": "1"}})
	c.notify("notifications/initialized")
	type agg struct {
		recall, precision []float64
		tokens            []int
		walls             []time.Duration
	}
	by := map[string]*agg{}
	var kinds []string
	var first time.Duration
	for i, q := range qs.Questions {
		owner, name := q.Subject.Label, ""
		if k := strings.LastIndex(q.Subject.Label, "."); k >= 0 && q.Kind != "implementers" {
			owner, name = q.Subject.Label[:k], q.Subject.Label[k+1:]
		}
		var tool string
		var args map[string]any
		switch q.Kind {
		case "callers":
			tool, args = "usages", map[string]any{"address": owner + "." + name}
		case "implementers":
			tool, args = "find", map[string]any{"implements": q.Subject.Label}
		case "overrides":
			tool, args = "find", map[string]any{"name": name, "kind": "method", "implements": owner}
		default:
			tool, args = "read", map[string]any{"address": owner + "." + name, "view": "headline"}
		}
		t0 := time.Now()
		text, _ := c.tool(tool, args)
		wall := time.Since(t0)
		if i == 0 {
			first = wall
		}
		rec, prec, hasPrec := grGrade(q.Kind, q.Truth, text)
		a := by[q.Kind]
		if a == nil {
			a = &agg{}
			by[q.Kind] = a
			kinds = append(kinds, q.Kind)
		}
		a.recall = append(a.recall, rec)
		if hasPrec {
			a.precision = append(a.precision, prec)
		}
		a.tokens = append(a.tokens, (len(text)+3)/4)
		a.walls = append(a.walls, wall)
	}
	mean := func(xs []float64) string {
		if len(xs) == 0 {
			return "–"
		}
		s := 0.0
		for _, x := range xs {
			s += x
		}
		return fmt.Sprintf("%.2f", s/float64(len(xs)))
	}
	rows := []string{fmt.Sprintf("| %s | (build -S %.1f s; first question %.2f s, the index) | | | | | |", arm.name, r.wall.Seconds(), first.Seconds())}
	for _, k := range kinds {
		a := by[k]
		slices.Sort(a.tokens)
		slices.Sort(a.walls)
		rows = append(rows, fmt.Sprintf("| %s | %s | %d | %s | %s | %d | %.2f s |", arm.name, k, len(a.recall), mean(a.recall), mean(a.precision),
			a.tokens[len(a.tokens)/2], a.walls[len(a.walls)/2].Seconds()))
	}
	return rows
}
