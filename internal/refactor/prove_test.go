package refactor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// A pack proves a change in place of a build only when the build would cover one member, and that
// member's pack proves and speaks the declaration's language.
func TestProverOf(t *testing.T) {
	proves := &protocol.RefactorRules{Schemes: []string{"ts"}, Proves: true}
	builds := &protocol.RefactorRules{Schemes: []string{"go"}}
	v := graphsvc.View{
		Members:  []graphsvc.Member{{Dir: "web", Packs: []string{"node"}}, {Dir: "svc", Packs: []string{"go"}}, {Dir: "both", Packs: []string{"go", "node"}}},
		Refactor: map[string]*protocol.RefactorRules{"node": proves, "go": builds},
	}
	const tsID, goID = "ts npm web 1.0.0 src/a#f().", "go gomod svc . a/f()."
	for _, c := range []struct {
		name    string
		v       graphsvc.View
		members []string
		id      string
		member  string
		pack    string
	}{
		{"one member whose pack proves", v, []string{"web"}, tsID, "web", "node"},
		{"the member's second pack proves", v, []string{"both"}, tsID, "both", "node"},
		{"a pack that does not prove", v, []string{"svc"}, goID, "", ""},
		{"another language than the pack's", v, []string{"web"}, goID, "", ""},
		{"two members built", v, []string{"web", "svc"}, tsID, "", ""},
		{"every member, several", v, nil, tsID, "", ""},
		{"every member, one", graphsvc.View{Members: v.Members[:1], Refactor: v.Refactor}, nil, tsID, "web", "node"},
		{"a member the workspace does not have", v, []string{"gone"}, tsID, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			member, pack, ok := proverOf(c.v, c.members, c.id)
			if member != c.member || pack != c.pack || ok != (c.pack != "") {
				t.Errorf("proverOf = %q %q %v, want %q %q", member, pack, ok, c.member, c.pack)
			}
		})
	}
}

// fakeProver answers every proof with its proof or err, and keeps what it was asked.
type fakeProver struct {
	moveGraphs
	proof protocol.Proof
	err   error
	asked []protocol.Change
}

func (f *fakeProver) Prove(_ context.Context, _, _, _ string, ch protocol.Change) (protocol.Proof, error) {
	f.asked = append(f.asked, ch)
	return f.proof, f.err
}

// A proven change is kept with what the pack said; a refuted one fails with the pack's
// reason after what was done; one the pack cannot tell, or that it fails to answer, is left to the
// build. The change goes to the pack in path order, edits as they are and moves after them.
func TestPackProof(t *testing.T) {
	edits := map[string][]Edit{
		"src/z.ts": {{Path: "src/z.ts", Span: graph.SpanOn(3, 5, 9), Old: "area", New: "size"}},
		"src/a.ts": {{Path: "src/a.ts", Span: graph.SpanOn(1, 2, 6), Old: "area", New: "size"}},
	}
	moves := []Move{{From: "src/z.ts", To: "src/y.ts"}}
	for _, c := range []struct {
		name    string
		proof   protocol.Proof
		err     error
		decided bool
		ok      bool
		said    string
	}{
		{"proven", protocol.Proof{Verdict: protocol.ProofProven, Said: "the project type-checks: 3 files checked again"}, nil, true, true, "the project type-checks: 3 files checked again"},
		{"refuted", protocol.Proof{Verdict: protocol.ProofRefuted, Why: "src/d.ts:5 has an error it did not have: x"}, nil, true, false, "after the edits src/d.ts:5 has an error it did not have: x"},
		{"unknown", protocol.Proof{Verdict: protocol.ProofUnknown, Why: "no program"}, nil, false, false, ""},
		{"no answer", protocol.Proof{}, errors.New("host gone"), false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeProver{proof: c.proof, err: c.err}
			e := New(Config{Graphs: f})
			pr, decided := e.packProof(context.Background(), "/w", "web", "node", "the edits", edits, moves)
			if decided != c.decided || pr.ok != c.ok {
				t.Fatalf("packProof = %+v %v, want decided %v ok %v", pr, decided, c.decided, c.ok)
			}
			if c.ok && pr.checked != c.said {
				t.Errorf("proven: %+v", pr)
			}
			if c.decided && !c.ok && pr.fail.why != c.said {
				t.Errorf("refuted: %q, want %q", pr.fail.why, c.said)
			}
			if len(f.asked) != 1 {
				t.Fatalf("asked %d times", len(f.asked))
			}
			ch := f.asked[0]
			var got []string
			for _, e := range ch.Edits {
				got = append(got, e.Path+":"+e.Old+">"+e.New)
			}
			if strings.Join(got, " ") != "src/a.ts:area>size src/z.ts:area>size" || len(ch.Moves) != 1 || ch.Moves[0].To != "src/y.ts" ||
				ch.Edits[1].Line != 3 || ch.Edits[1].Col != 5 || ch.Edits[1].EndCol != 9 {
				t.Errorf("asked %+v", ch)
			}
		})
	}
	// A graph service that cannot ask a pack leaves it to the build.
	e := New(Config{Graphs: diskGraphs{t: t}})
	if _, decided := e.packProof(context.Background(), "/w", "web", "node", "the edits", edits, nil); decided {
		t.Error("decided with no prover")
	}
}

// A rename's closing line names the declarations the graph after it holds under the old name, two
// files at most, and says what was not searched; with no graph it says only what the proof showed.
func TestRenameDone(t *testing.T) {
	g := func(decls ...[2]string) *graph.Graph { // file, symbol
		tr := &tree{t: t, root: t.TempDir()}
		for _, d := range decls {
			f := tr.file(d[0], "x\n", graph.Exact)
			f.Decls = []graph.Decl{{Symbol: d[1], Kind: graph.KindMethod, Name: "read", Span: graph.SpanOn(1, 1, 2)}}
		}
		return tr.graph()
	}
	gk := func(k graph.DeclKind, d [2]string) *graph.Graph {
		tr := &tree{t: t, root: t.TempDir()}
		f := tr.file(d[0], "x\n", graph.Exact)
		f.Decls = []graph.Decl{{Symbol: d[1], Kind: k, Name: "read", Span: graph.SpanOn(1, 1, 2)}}
		return tr.graph()
	}
	rs := []Rename{{Old: "lang . . . src/a#A#read().", Name: "read", To: "value"}}
	searched := &Plan{Renames: rs, prose: true, strs: true}
	const none = "Nothing is left: the compiler finds no use of the old name, and no string or comment writes it as one"
	const unsearched = " Not searched: names built at run time, files jk does not read."
	byName := []Candidate{{ID: "c1", Path: "src/b.ts"}}
	for _, c := range []struct {
		name  string
		g     *graph.Graph
		p     *Plan
		want  string
		taken []Candidate
	}{
		{"none left", g(), searched, none + "." + unsearched, nil},
		{"no graph", nil, searched, none + "." + unsearched, nil},
		{"one other, no text read", g([2]string{"src/b.ts", "lang . . . src/b#B#read()."}), &Plan{Renames: rs},
			"Nothing is left: the compiler finds no use of the old name; 1 other declaration named read keeps it (src/b.ts).", nil},
		{"three others in three files, no text read", g([2]string{"src/b.ts", "lang . . . src/b#B#read()."}, [2]string{"src/c.ts", "lang . . . src/c#C#read()."}, [2]string{"src/d.ts", "lang . . . src/d#D#read()."}), &Plan{Renames: rs},
			"; 3 other declarations named read keep it (src/b.ts, src/c.ts, …).", nil},
		{"text read: the places still writing it say the other declarations", g([2]string{"src/b.ts", "lang . . . src/b#B#read()."}), searched,
			none + ". Still spelled read (1 place, …)." + unsearched, nil},
		{"the renamed one itself is not another", g([2]string{"src/a.ts", "lang . . . src/a#A#read()."}), searched, none + "." + unsearched, nil},
		{"a parameter of the old name is not another declaration", gk(graph.KindParameter, [2]string{"src/b.ts", "lang . . . src/b#B#set().(read)"}), searched, none + "." + unsearched, nil},
		{"a function: strings read, comments not", g(), &Plan{Renames: rs, strs: true},
			"Nothing is left: the compiler finds no use of the old name, and no string writes it as one. Not searched: comments, names built at run time, files jk does not read.", nil},
		{"a local: neither read", g(), &Plan{Renames: rs},
			"Nothing is left: the compiler finds no use of the old name. Not searched: strings, comments, names built at run time, files jk does not read.", nil},
		{"files whose strings jk does not parse", g(), &Plan{Renames: rs, prose: true, strs: true, unread: []string{"a.kt", "b.kt", "c.kt"}},
			none + ". Not searched: names built at run time, strings in 3 files jk does not parse (a.kt, b.kt, …), files jk does not read.", nil},
		{"another type's member its values may be passed for", g(), &Plan{Renames: rs, prose: true, strs: true, fits: []string{"B.read (src/b.ts:2)"}},
			"Left to check by hand: B.read (src/b.ts:2), of a type whose values may be passed as the renamed one's or the other way, which no build refuses. The compiler finds no use of the old name, and no string or comment writes it as one.", nil},
		{"read by names made at run time", g(), &Plan{Renames: rs, prose: true, strs: true, unseen: []string{"a member of its type is read by a name made at run time (src/b.ts:2)"}},
			"Not searched: names built at run time (a member of its type is read by a name made at run time (src/b.ts:2)), files", nil},
		{"a use edited where the compiler pointed", g(), searched,
			"Left to check by hand: the 1 use edited by name only, which no compiler says is this one's. The compiler finds no use of the old name", byName},
		{"uses edited as asked, and one taken", g(), &Plan{Renames: rs, prose: true, strs: true, asked: []Candidate{{ID: "c2"}}},
			"Left to check by hand: the 2 uses edited by name only, which no compiler says are this one's.", byName},
		{"a use left by name", g(), &Plan{Renames: rs, prose: true, strs: true, Left: []LeftLocal{{Name: "read", In: "src/b.ts:2", Why: "x", byName: true}}},
			"Left to check by hand: the uses by name left above, which may be this one's.", nil},
		{"a local that keeps its name is none", g(), &Plan{Renames: rs, prose: true, strs: true, Left: []LeftLocal{{Name: "read", In: "f()", Why: "not assigned"}}},
			none + "." + unsearched, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			lo := ""
			if strings.Contains(c.want, "Still spelled") {
				lo = "Still spelled read (1 place, …)."
			}
			got := renameDone(c.g, c.p, c.taken, nil, lo, nil)
			if strings.HasPrefix(c.want, "Left to check") && strings.Contains(got, "Nothing is left") {
				t.Errorf("says nothing is left: %s", got)
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}
