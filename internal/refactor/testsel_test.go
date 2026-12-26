package refactor

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

const (
	sqTestSrc  = "package p\nclass SqTest {\n  void grows() { new Sq().grow(); }\n}\n"
	useTestSrc = "package p\nclass UseTest {\n  void runs() { new Use().run(null); }\n}\n"
	goTestSrc  = "package q\nfunc TestGet() { p.Sq{}.getSide() }\ntype fixture struct{}\n"
	sideTest   = "package p\nclass SideTest {\n  int n = new Sq().side;\n}\n"
)

// testTree is shapes with test sources beside it: one in a type whose method uses Sq.grow (two
// hops from Sq.side), one whose method uses Use.run (three hops from Sq.side), one with a
// top-level test function that uses Sq.getSide (two hops) and a type, and one whose field reads
// Sq.side.
func testTree(t *testing.T) (*tree, *graph.Graph) {
	tr, _ := shapes(t)
	f := tr.file("p/test/SqTest.x", sqTestSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: "lang . . . p/SqTest#", Kind: graph.KindType, Name: "SqTest", Span: span(sqTestSrc, 2, "SqTest", 0)},
		{Symbol: "lang . . . p/SqTest#grows().", Kind: graph.KindMethod, Name: "grows", Parent: "lang . . . p/SqTest#", Span: span(sqTestSrc, 3, "grows", 0)},
	}
	f.Refs = []graph.Ref{{From: "lang . . . p/SqTest#grows().", To: sSqGrow, Rel: graph.RelCall, Span: span(sqTestSrc, 3, "grow", 1)}}
	f = tr.file("p/test/UseTest.x", useTestSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: "lang . . . p/UseTest#", Kind: graph.KindType, Name: "UseTest", Span: span(useTestSrc, 2, "UseTest", 0)},
		{Symbol: "lang . . . p/UseTest#runs().", Kind: graph.KindMethod, Name: "runs", Parent: "lang . . . p/UseTest#", Span: span(useTestSrc, 3, "runs", 0)},
	}
	f.Refs = []graph.Ref{{From: "lang . . . p/UseTest#runs().", To: sUseRun, Rel: graph.RelCall, Span: span(useTestSrc, 3, "run", 1)}}
	f = tr.file("q/q_test.x", goTestSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: "lang . . . q/TestGet().", Kind: graph.KindFunction, Name: "TestGet", Span: span(goTestSrc, 2, "TestGet", 0)},
		{Symbol: "lang . . . q/fixture#", Kind: graph.KindType, Name: "fixture", Span: span(goTestSrc, 3, "fixture", 0)},
	}
	f.Refs = []graph.Ref{{From: "lang . . . q/TestGet().", To: sGetSide, Rel: graph.RelCall, Span: span(goTestSrc, 2, "getSide", 0)}}
	f = tr.file("p/test/SideTest.x", sideTest, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: "lang . . . p/SideTest#", Kind: graph.KindType, Name: "SideTest", Span: span(sideTest, 2, "SideTest", 0)},
		{Symbol: "lang . . . p/SideTest#n.", Kind: graph.KindField, Name: "n", Parent: "lang . . . p/SideTest#", Span: span(sideTest, 3, "n", 0)},
	}
	f.Refs = []graph.Ref{{From: "lang . . . p/SideTest#n.", To: sSqSide, Rel: graph.RelRead, Span: span(sideTest, 3, "side", 0)}}
	return tr, tr.graph()
}

// A refactoring's tests are the containers the graph links to what it changed within two hops (a
// test that uses it, or uses a declaration whose body it edited) and the test sources it edited,
// each named as a selection takes it: a source whose declarations are all in types by its types,
// one with top-level functions by its directory in its member. With nothing linked, or nothing to
// ask, the touched members' tests run whole, and why is said when the graph was asked.
func TestSelectTests(t *testing.T) {
	_, g := testTree(t)
	root := []graphsvc.Member{{Dir: "."}}
	split := []graphsvc.Member{{Dir: "p"}, {Dir: "q"}}
	for _, c := range []struct {
		name           string
		ms             []graphsvc.Member
		seeds, touched []string
		want           testSel
	}{
		{"a field: its readers' tests, and its accessors' (two hops)", root, []string{sSqSide}, []string{"p/Sq.x"},
			testSel{members: []string{"."}, containers: []string{"./q", "p.SideTest", "p.SqTest"}}},
		{"in members of their own: a directory relative to its member", split, []string{sSqSide}, []string{"p/Sq.x"},
			testSel{members: []string{"p", "q"}, containers: []string{"./.", "p.SideTest", "p.SqTest"}}},
		{"a method no test reaches within two hops: the members whole, and why", root, []string{sSetSide}, []string{"p/Sq.x"},
			testSel{members: []string{"."}, whole: "the code graph links no test to it"}},
		{"a test source the change edited runs, linked or not", split, []string{sArea}, []string{"p/Sq.x", "p/test/UseTest.x"},
			testSel{members: []string{"p"}, containers: []string{"p.UseTest"}}},
		{"a declaration the graph does not hold: the members whole", split, []string{"lang . . . p/Gone#"}, []string{"p/Sq.x"},
			testSel{members: []string{"p"}, whole: "the code graph does not hold it"}},
		{"no seeds (applied candidates): the members whole, nothing to say", split, nil, []string{"p/Sq.x", "q/q_test.x"},
			testSel{members: []string{"p", "q"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := selectTests(g, c.ms, c.seeds, c.touched)
			if !slices.Equal(got.members, c.want.members) || !slices.Equal(got.containers, c.want.containers) || got.whole != c.want.whole ||
				(got.containers == nil) != (c.want.containers == nil) {
				t.Errorf("selectTests = %+v, want %+v", got, c.want)
			}
		})
	}
	if got := selectTests(nil, root, []string{sSqSide}, []string{"p/Sq.x"}); got.containers != nil || got.whole != "" {
		t.Errorf("no graph: %+v, want the members whole", got)
	}
}

// A check runs only the chosen containers, and its answer says how many tests in how many
// containers that use what changed passed, in how long, and that the rest did not run; the
// members' tests whole say why; a selection whose containers ran no test case runs the members'
// tests whole instead.
func TestCheckRunsTheChosenTests(t *testing.T) {
	_, g := testTree(t)
	ms := []graphsvc.Member{{Dir: "."}}
	for _, c := range []struct {
		name   string
		seeds  []string
		script []testRun
		specs  [][]string // each job's containers
		want   string
	}{
		{"chosen", []string{sSqSide}, nil, [][]string{{"./q", "p.SideTest", "p.SqTest"}},
			" 3 tests in 3 containers that use Sq.side passed in 1.5 s (build #7); the rest of the suite did not run: build() runs it."},
		{"none linked", []string{sSetSide}, nil, [][]string{nil},
			" Every test of the workspace ran, as the code graph links no test to it: 3 passed in 1.5 s (build #7)."},
		{"the containers ran no test", []string{sSqSide}, []testRun{{status: "failed", total: 0}, {status: "succeeded", total: 3}}, [][]string{{"./q", "p.SideTest", "p.SqTest"}, nil},
			" Every test of the workspace ran, as the containers that use it ran no test: 3 passed in 1.5 s (build #8)."},
	} {
		t.Run(c.name, func(t *testing.T) {
			jobs := &scriptedJobs{script: c.script}
			e := New(Config{Jobs: jobs, Journal: timedJournal{scriptedJournal{jobs: jobs}}}).newCall()
			tr := trial{r: tools.RefactorRequest{Address: "Sq.side", Dir: "/w", Check: true}, members: ms, graph: g, seeds: c.seeds}
			ts, err := e.testEdited(context.Background(), tr, []string{"p/Sq.x"})
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs.specs) != len(c.specs) {
				t.Fatalf("%d jobs, want %d", len(jobs.specs), len(c.specs))
			}
			for i, s := range jobs.specs {
				if !slices.Equal(s.Tests, c.specs[i]) || !slices.Equal(s.Members, []string{"."}) {
					t.Errorf("job %d: members %v, tests %v; want ., %v", i, s.Members, s.Tests, c.specs[i])
				}
			}
			if got := e.testsSaid(context.Background(), ts); got != c.want {
				t.Errorf("said %q\nwant %q", got, c.want)
			}
		})
	}
}

// timedJournal gives each run a wall of 1.5 s.
type timedJournal struct{ scriptedJournal }

func (j timedJournal) FindJob(ctx context.Context, id int64) (tools.Run, bool, error) {
	r, ok, err := j.scriptedJournal.FindJob(ctx, id)
	r.DurationMs = 1500
	return r, ok, err
}

// Tests that run past the deadline never read as a pass: the answer's first line says they did
// not finish, how far they got, and the one call that runs them.
func TestCutTestsLeadTheAnswer(t *testing.T) {
	sel := testSel{members: []string{"."}, containers: []string{"p.SqTest", "p.SideTest"}}
	for _, c := range []struct {
		name string
		ts   tested
		form callform.Form
		want string
	}{
		{"chosen, some passed", tested{sel: sel, label: "the 2 test containers that use Sq.side", run: tools.Run{BuildNumber: 4, Tests: &tools.TestTotals{Passed: 12}}}, callform.MCP,
			"Tests did NOT finish: the 2 test containers that use Sq.side ran past 90 s and were cancelled (build #4; 12 passed, none failed so far), so they verify nothing. To run them: build(kind=test, tests=[\"p.SqTest\",\"p.SideTest\"])."},
		{"chosen, one failed, by the command line", tested{sel: sel, label: "the 2 test containers that use Sq.side", run: tools.Run{BuildNumber: 4, Tests: &tools.TestTotals{Passed: 3, Failed: 1}}}, callform.CLI,
			"Tests did NOT finish: the 2 test containers that use Sq.side ran past 90 s and were cancelled (build #4; 3 passed, 1 failed so far), so they verify nothing. To run them: jk test -S p.SqTest,p.SideTest."},
		{"the members whole", tested{sel: testSel{members: []string{"."}, whole: "the code graph links no test to it"}, label: "the workspace", run: tools.Run{BuildNumber: 5}}, callform.MCP,
			"Tests did NOT finish: every test of the workspace (as the code graph links no test to it) ran past 90 s and were cancelled (build #5; no test had finished), so they verify nothing. To run them: build()."},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := cutLead(c.form, c.ts, 90*time.Second); got != c.want {
				t.Errorf("cutLead =\n%s\nwant\n%s", got, c.want)
			}
		})
	}
	// Rendered, the lead is the first line, before the body.
	o := outcome{checked: "build #3 passed", lead: "Tests did NOT finish: …", tests: " The tests did not finish (build #4): see the first line."}
	if text := o.render([]string{"Renamed Sq.side to edge."}, nil, time.Now(), "", ""); !strings.HasPrefix(text, "Tests did NOT finish: …\nRenamed Sq.side to edge.\n") {
		t.Errorf("render:\n%s", text)
	}
}
