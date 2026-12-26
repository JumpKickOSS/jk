package graphsvc

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph/query"
)

// twoMemberSource is reportSource's workspace with a second Java member, n, that no plan declared
// a report for: a member left out of every build's selection (`jk build -m m`).
type twoMemberSource struct{ reportSource }

func (s *twoMemberSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := s.reportSource.Workspace(ctx, dir)
	w.Members = append(w.Members, Member{Dir: "n", Packs: []string{"java"}}, Member{Dir: "docs"})
	return w, err
}

// A member whose pack gives its sibling exact facts with its builds, but that no build planned
// (hoplite: `jk build -m` four members of 24, the other twenty's files syntactic for good), is
// named: View.Unplanned lists its code files, the note says which members answer from syntactic
// facts until a build of them, Status marks it (not "no pack offers exact facts"), and facts are
// not fresh for it. A member with no pack (docs) is none of these.
func TestUnplannedMembers(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	writeFile(t, root, "n/src/p/E.java", "package p;\nclass E {\n  void use() { new A().run(); }\n}\n")
	writeFile(t, root, "n/README.md", "# n\n")
	writeFile(t, root, "docs/p/F.java", "package p;\nclass F {}\n")
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	src := &twoMemberSource{reportSource{root: root, report: report, listed: true}}
	s := newService(t, state, src, nil)
	ctx := context.Background()
	v, err := s.Graph(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Unplanned; len(got) != 1 || !slices.Equal(got["n"], []string{"n/src/p/E.java"}) {
		t.Fatalf("Unplanned %v, want n: [n/src/p/E.java]", got)
	}
	if !strings.Contains(v.Note, "member n, which this jk has not compiled yet") {
		t.Errorf("the note does not name the unplanned member: %s", v.Note)
	}
	if r := query.Usages(v.Graph, "A.run()"); r.Complete {
		t.Errorf("complete over a member no build compiled:\n%s", r.Text(0))
	}
	if v.FreshFor([]string{"n"}, nil) || v.FreshFor(nil, nil) || !v.FreshFor([]string{"m"}, nil) {
		t.Errorf("FreshFor(n) %v FreshFor(all) %v FreshFor(m) %v, want false false true", v.FreshFor([]string{"n"}, nil), v.FreshFor(nil, nil), v.FreshFor([]string{"m"}, nil))
	}
	st, err := s.Status(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range st.Members {
		if want := m.Dir == "n"; m.Unplanned != want {
			t.Errorf("member %s: Unplanned %v, want %v", m.Dir, m.Unplanned, want)
		}
	}
}

// Before any build reported facts, nothing is unplanned: no pack has shown it gives exact facts
// with its builds, and the answer is syntactic as before.
func TestUnplannedNeedsAReportingPack(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "n/src/p/E.java", "package p;\nclass E {\n  void use() { new A().run(); }\n}\n")
	src := &twoMemberSource{reportSource{root: root}}
	s := newService(t, state, src, nil)
	v, err := s.Graph(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Unplanned) != 0 {
		t.Errorf("Unplanned %v before any report", v.Unplanned)
	}
}

// A member whose plan declared a report that no build wrote (its compile failed: guava-gwt's
// ForceGuavaCompilationEntryPoint without gwt-user) is named in the note, not left as files
// "with only syntactic facts" and nothing said about why.
func TestUnwrittenMembers(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl") // declared, never written
	s := newService(t, state, &reportSource{root: root, report: report, listed: true}, nil)
	v, err := s.Graph(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Unwritten["m"]; !slices.Equal(got, []string{"m/src/A.java", "m/src/B.java"}) {
		t.Errorf("Unwritten %v", v.Unwritten)
	}
	if !strings.Contains(v.Note, "2 files of member m, whose build wrote no facts") {
		t.Errorf("the note does not name the member whose build wrote no facts: %s", v.Note)
	}
}
