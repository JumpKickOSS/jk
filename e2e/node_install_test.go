package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestNodeInstallPhases: an install large enough to be waited for, first made, then unchanged, then
// restored into a checkout that lost it. A person's three modes settle quietly (a golden: the parts
// are said only while they last, held by internal/tui's tests); the agents' channels say what npm
// took and what jk did, with a label a part and no event a file, and never that npm ran on a
// restore. npm's cache is laid down by hand: no registry.
func TestNodeInstallPhases(t *testing.T) {
	needNode(t)
	project, cache := installFixture(t, installShape{name: "phases", packages: 60, files: 2400}, t.TempDir())
	e := newEnv(t)
	e.vars = append(e.vars, "npm_config_cache="+cache, "npm_config_offline=true", "npm_config_registry=http://127.0.0.1:9/")
	dir := filepath.Join(e.user, "shop")
	copyTree(t, project, dir)
	modules := filepath.Join(dir, "web", "node_modules")
	lose := func() {
		t.Helper()
		if err := os.RemoveAll(modules); err != nil {
			t.Fatal(err)
		}
	}
	// said is the install step's end, its phases' names, and the labels it had by phase.
	said := func(recs []map[string]any) (end map[string]any, phases, labels []string) {
		t.Helper()
		for _, r := range recs {
			if step, _ := r["step"].(string); step != "node:install" {
				continue
			}
			switch r["type"] {
			case "step-label":
				text, _ := r["text"].(string)
				phase, _ := r["phase"].(string)
				labels = append(labels, phase+": "+text)
			case "step-finished":
				end = r
				for _, p := range jlist(r["phases"]) {
					name, _ := jobj(p)["phase"].(string)
					phases = append(phases, name)
				}
			}
		}
		return end, phases, labels
	}

	r, recs := jsonlRecords(t, e, dir, 0, "build")
	end, phases, labels := said(recs)
	files := 0 // npm writes three launchers a command on Windows, and one link elsewhere
	if err := filepath.WalkDir(modules, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files++
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if files < 2400 {
		t.Fatalf("npm laid down %d files", files)
	}
	if end["status"] != "succeeded" || !slices.Equal(phases, []string{"run", "save"}) ||
		!slices.Equal(labels, []string{"run: running npm ci", fmt.Sprintf("save: saving %d files to cache", files)}) {
		t.Fatalf("first install: %v, phases %v, labels %v: %s", end, phases, labels, r)
	}
	if len(recs) > 60 {
		t.Errorf("%d records for one install", len(recs))
	}
	save := jobj(jlist(end["phases"])[1])
	if int(jnum(save["files"])) != files || jnum(save["bytes"]) == 0 {
		t.Errorf("the save counts %v", save)
	}

	_, recs = jsonlRecords(t, e, dir, 0, "build")
	if end, phases, labels := said(recs); end["status"] != "cached" || end["restored"] == true || len(phases)+len(labels) > 0 {
		t.Errorf("unchanged: %v, phases %v, labels %v", end, phases, labels)
	}

	lose()
	_, recs = jsonlRecords(t, e, dir, 0, "build")
	end, phases, labels = said(recs)
	if end["status"] != "cached" || end["restored"] != true || !slices.Equal(phases, []string{"restore"}) ||
		!slices.Equal(labels, []string{fmt.Sprintf("restore: restoring %d files from cache", files)}) {
		t.Errorf("restored: %v, phases %v, labels %v", end, phases, labels)
	}
	// The step's wall is the restore's, not zero with everything counted as waiting.
	if took := jnum(jobj(jlist(end["phases"])[0])["durationMs"]); took == 0 || jnum(end["durationMs"]) < took || jnum(end["waitMs"]) != 0 {
		t.Errorf("the restored step took %v ms and waited %v; its restore took %v", end["durationMs"], end["waitMs"], took)
	}
	for verb, want := range map[string]string{"results": "its tool did not run", "details": "restore "} {
		if out := e.jk(dir, verb); out.code != 0 || !strings.Contains(out.stdout, want) || !strings.Contains(out.stdout, fmt.Sprintf("%d files", files)) {
			t.Errorf("jk %s does not say what the restore was: %s", verb, out)
		}
	}

	if runtime.GOOS == "windows" {
		return // the goldens are Unix output
	}
	g := newGolden(t, e, "node-install", "DIR="+dir)
	for _, mode := range []outMode{modeANSI, modePlain, modeQuiet} {
		lose()
		if r := g.run(dir, []outMode{mode}, "build"); r.code != 0 {
			t.Fatalf("jk build (%s): %s", mode.name, r)
		}
		g.run(dir, []outMode{mode}, "build")
	}
	g.check()
}
