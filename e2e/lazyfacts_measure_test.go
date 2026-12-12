//go:build bench && linux

package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// TestLazyFactsMeasure measures what keeping the graph facts apart from the compile changed
// (JK-DCG89; e2e/BENCH.md): per project a cold `jk build -S` in a fresh home, the bytes under the
// home and under target/ after it (the facts named apart: report files and state copies in the
// output tree), the first graph question, an ABI edit's build and the question after it. The same
// file runs unchanged on the commit before the change, so the two alternate.
//
//	JK_E2E_LAZYMEASURE=<work dir> JK_E2E_NETWORK=1 JK_E2E_SELFHOST=1 \
//	  flock /var/tmp/jkd-selfhost.lock go test -tags bench ./e2e -run TestLazyFactsMeasure -v -timeout 120m
//	JK_E2E_LAZYMEASURE_PROJECTS=jk,guava   which projects (default both)
func TestLazyFactsMeasure(t *testing.T) {
	work := os.Getenv("JK_E2E_LAZYMEASURE")
	if work == "" {
		t.Skip("measurement: JK_E2E_LAZYMEASURE=<work dir>")
	}
	alone(t) // one project at a time: its walls are the figures
	t.Logf("| project | step | wall | detail | load |")
	for _, p := range strings.Split(cmpOr(os.Getenv("JK_E2E_LAZYMEASURE_PROJECTS"), "jk,guava"), ",") {
		t.Run(p, func(t *testing.T) { lazyMeasure(t, work, p) })
	}
}

func lazyMeasure(t *testing.T, work, project string) {
	e, tree, build := lazySetup(t, work, project)
	row := func(step string, wall time.Duration, detail, load string) {
		t.Logf("| %s | %s | %.1f s | %s | %s |", project, step, wall.Seconds(), detail, strings.Fields(load)[0])
	}
	load := loadAvg()
	r := e.jk(tree, build...)
	if r.code != 0 || !strings.Contains(r.stdout, `"status":"succeeded"`) {
		t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
	}
	row("cold build", r.wall, "", load)

	mib := func(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) }
	homeCache, _ := duDir(filepath.Join(e.home, "cache"))
	homeGraph, _ := duDir(filepath.Join(e.home, "graph"))
	target, _ := duDir(filepath.Join(tree, "target"))
	var reports, stateCopies int64
	_ = filepath.WalkDir(filepath.Join(tree, "target"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		switch {
		case strings.HasSuffix(p, "-graph.jsonl"):
			reports += fi.Size()
		case filepath.Base(p) == "graph-facts.jsonl":
			stateCopies += fi.Size()
		}
		return nil
	})
	t.Logf("| %s | bytes after the build | | home cache %s MiB, home graph %s MiB; target/ %s MiB (fact reports %s, state copies %s) | |",
		project, mib(homeCache), mib(homeGraph), mib(target), mib(reports), mib(stateCopies))

	sym, edit := "Hashing.sha256Hex", filepath.Join(tree, rtHashing)
	if project == "guava" {
		sym, edit = "ImmutableList.of", filepath.Join(tree, "guava/src/com/google/common/base/Strings.java")
	}
	load = loadAvg()
	r = e.jk(tree, "-O", "jsonl", "code", "usages", sym)
	if r.code != 0 {
		t.Fatalf("first question: %s", r)
	}
	row("first graph question", r.wall, lazyTier(r.stdout), load)
	// The graph service's own copy: the per-file fragment blobs it stored in the shared CAS and
	// marks as its own (graphsvc blobs.go), beside the facts the compile wrote.
	n, frags := ownedFragments(t, e.home)
	t.Logf("| %s | graph's fragment copy | | %d fragment blobs, %s MiB; home graph %s MiB | |", project, n, mib(frags), mib(func() int64 { b, _ := duDir(filepath.Join(e.home, "graph")); return b }()))

	b, err := os.ReadFile(edit)
	if err != nil {
		t.Fatal(err)
	}
	i := strings.LastIndex(string(b), "}")
	write(t, edit, string(b[:i])+"  public static int lazyFactsProbe() {\n    return 1;\n  }\n}\n")
	load = loadAvg()
	r = e.jk(tree, build...)
	if r.code != 0 {
		t.Fatalf("ABI edit: %s", errorLines(r.stdout+r.stderr))
	}
	row("ABI edit build", r.wall, ranSteps(t, r.stdout), load)
	load = loadAvg()
	r = e.jk(tree, "-O", "jsonl", "code", "usages", sym)
	if r.code != 0 {
		t.Fatalf("question after the edit: %s", r)
	}
	row("question after the edit", r.wall, lazyTier(r.stdout), load)
	homeCache, _ = duDir(filepath.Join(e.home, "cache"))
	target, _ = duDir(filepath.Join(tree, "target"))
	t.Logf("| %s | bytes after the edit | | home cache %s MiB; target/ %s MiB | |", project, mib(homeCache), mib(target))
	stopAndWait(t, e)
}

// ownedFragments counts the fragment blobs the graph service marks as its own under
// <home>/graph/owned (<2 hex>/<62 hex>) and their bytes in <home>/cache/cas.
func ownedFragments(t *testing.T, home string) (int, int64) {
	store, err := cas.Open(filepath.Join(home, "cache", "cas"))
	if err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(home, "graph", "owned")
	n, size := 0, int64(0)
	_ = filepath.WalkDir(owned, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(owned, p)
		dg, err := cas.ParseDigest(strings.ReplaceAll(filepath.ToSlash(rel), "/", ""))
		if err != nil {
			return nil
		}
		if info, err := store.Stat(dg); err == nil {
			n++
			size += info.Size
		}
		return nil
	})
	return n, size
}

// lazyTier is a graph answer's tier and completeness from its -O jsonl summary.
func lazyTier(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, `"tier":`) && strings.Contains(l, `"complete":`) {
			tier, complete := "", ""
			if _, rest, ok := strings.Cut(l, `"tier":"`); ok {
				tier, _, _ = strings.Cut(rest, `"`)
			}
			if _, rest, ok := strings.Cut(l, `"complete":`); ok {
				complete, _, _ = strings.Cut(rest, `,`)
			}
			return "tier " + tier + ", complete " + strings.TrimSuffix(complete, "}")
		}
	}
	return "no summary"
}
