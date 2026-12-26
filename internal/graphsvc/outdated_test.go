package graphsvc

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph/query"
)

// packBuildSource is reportSource's workspace whose pack has a build: a report is found under the build
// that wrote it (reports, by build).
type packBuildSource struct {
	reportSource
	build   string
	reports map[string]string
}

func (s *packBuildSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := s.reportSource.Workspace(ctx, dir)
	w.ExtractorBuild = func(string) string { return s.build }
	w.ReportKey = func(action, output, build string) string {
		if s.reports[build] == "" {
			return "none:" + build // the record a build of that pack would have written
		}
		return fileReportKey(s.reports[build])(action, output, build)
	}
	w.OpenReport = func(ctx context.Context, key string) (io.ReadCloser, time.Time, error) {
		return openFileReport(ctx, key)
	}
	return w, err
}

// Facts another build of the pack made are dropped, whether this daemon or an earlier one read them,
// and the report they came from is not read again. The member is then as one no build compiled: the
// answer is neither exact nor complete and names it, and facts are not fresh for it. The new build's
// report makes it exact. A pack built again to the same files (the same build) drops nothing.
func TestFactsOfAnotherBuildOfThePackAreDropped(t *testing.T) {
	for _, restart := range []bool{true, false} {
		t.Run(map[bool]string{true: "a new daemon", false: "the same daemon"}[restart], func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcB)
			old, anew := filepath.Join(root, "target", "m", "old.jsonl"), filepath.Join(root, "target", "m", "new.jsonl")
			writeReport(t, old, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			writeReport(t, anew, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			src := &packBuildSource{reportSource: reportSource{root: root, listed: true}, build: "one", reports: map[string]string{"one": old}}
			ctx := context.Background()
			s := newService(t, state, src, nil)
			ask := func(again bool) View {
				t.Helper()
				if again && restart {
					s.Close()
					s = newService(t, state, src, nil)
				}
				v, err := s.Graph(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			exact := func(v View) bool {
				r := query.Usages(v.Graph, "A.run()")
				return v.Tier == "exact" && r.Complete && len(v.Unplanned) == 0 && v.FreshFor([]string{"m"}, nil)
			}
			if v := ask(false); !exact(v) {
				t.Fatalf("after the first build: tier %s, unplanned %v, note %s", v.Tier, v.Unplanned, v.Note)
			}
			if v := ask(true); !exact(v) || !v.Outdated.IsZero() {
				t.Fatalf("the same build of the pack dropped facts: tier %s, unplanned %v, note %s", v.Tier, v.Unplanned, v.Note)
			}

			src.build = "two"
			for i := range 2 { // the second question reads nothing back either
				v := ask(i == 0)
				if exact(v) || v.Tier == "exact" {
					t.Fatalf("question %d after the update rests on the older build's facts: tier %s, note %s", i, v.Tier, v.Note)
				}
				if got := v.Unplanned["m"]; !slices.Equal(got, []string{"m/src/A.java", "m/src/B.java"}) {
					t.Errorf("question %d: unplanned %v, want m's files", i, v.Unplanned)
				}
				if v.FreshFor([]string{"m"}, nil) || len(v.Changed) > 0 || len(v.Uncompiled) > 0 || len(v.Unwritten) > 0 {
					t.Errorf("question %d: fresh %v changed %v uncompiled %v unwritten %v", i, v.FreshFor([]string{"m"}, nil), v.Changed, v.Uncompiled, v.Unwritten)
				}
				if v.Outdated.IsZero() || !strings.Contains(v.Note, "member m, which this jk has not compiled yet") || strings.Contains(v.Note, "no pack offers") {
					t.Errorf("question %d: dropped at %v, note %s", i, v.Outdated, v.Note)
				}
				if r := query.Usages(v.Graph, "A.run"); len(r.Sites) == 0 {
					t.Errorf("question %d: the files are not read by a parser instead: %s", i, r.Text(0))
				}
			}

			src.reports["two"] = anew
			if v := ask(true); !exact(v) {
				t.Errorf("after the new build's compile: tier %s, unplanned %v, note %s", v.Tier, v.Unplanned, v.Note)
			}
		})
	}
}
