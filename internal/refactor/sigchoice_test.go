package refactor

import (
	"context"
	"errors"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// The Woodpecker task (wp-logstore-ctx) in small: an interface method of a log service, its
// implementation, the calls through it from a function with a context of its own (named c), a
// handler of a web framework's context passed as a value (its parameters fixed), a helper with no
// context called by a handler (threaded), a goroutine inside it, an RPC server method nothing in
// the workspace calls (a runtime does, by name), and a test.

const (
	wpSvc     = "go gomod m v1 `m/svc/log`/Service#"
	wpFind    = "go gomod m v1 `m/svc/log`/Service#Find()."
	wpStore   = "go gomod m v1 `m/file`/store#"
	wpStoreF  = "go gomod m v1 `m/file`/store#Find()."
	wpUpdate  = "go gomod m v1 `m/api`/Update()."
	wpGet     = "go gomod m v1 `m/api`/Get()."
	wpRoutes  = "go gomod m v1 `m/api`/Routes."
	wpDelAll  = "go gomod m v1 `m/api`/deleteAll()."
	wpDel     = "go gomod m v1 `m/api`/Del()."
	wpServe   = "go gomod m v1 `m/api`/Serve()."
	wpTestFnd = "go gomod m v1 `m/api`/TestFind()."
)

const wpSvcSrc = `package log

import "m/model"

type Service interface {
	Find(step *model.Step) error
}
`

const wpFileSrc = `package file

import "m/model"

type store struct{}

func (s store) Find(step *model.Step) error { return nil }
`

const wpAPISrc = `package api

import (
	"context"

	"m/model"
	svclog "m/svc/log"
	"m/web"
)

var S svclog.Service

func Update(c context.Context, st *model.Step) error {
	return S.Find(st)
}

func Get(c *web.Context) {
	_ = S.Find(c.Step)
}

var Routes = []func(*web.Context){Get}

func deleteAll(st *model.Step) error {
	go func() { _ = S.Find(st) }()
	return S.Find(st)
}

func Del(c *web.Context) {
	_ = deleteAll(c.Step)
}

func Serve(st *model.Step) error { return S.Find(context.TODO(), st) }
`

const wpTestSrc = `package api

import "testing"

func TestFind(t *testing.T) { _ = S.Find(nil) }
`

// lineOf is the line of body holding s first.
func lineOf(body, s string) int {
	for i, l := range strings.Split(body, "\n") {
		if strings.Contains(l, s) {
			return i + 1
		}
	}
	panic("no " + s)
}

func wpTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := func(src, line, word string, n int) graph.Span { return span(src, lineOf(src, line), word, n) }
	f := tr.file("svc/log/service.go", wpSvcSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: wpSvc, Kind: graph.KindInterface, Name: "Service", Span: at(wpSvcSrc, "type Service", "Service", 0)},
		{Symbol: wpFind, Kind: graph.KindMethod, Name: "Find", Parent: wpSvc, Span: at(wpSvcSrc, "Find(", "Find", 0)},
	}
	f = tr.file("file/file.go", wpFileSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: wpStore, Kind: graph.KindType, Name: "store", Span: at(wpFileSrc, "type store", "store", 0)},
		{Symbol: wpStoreF, Kind: graph.KindMethod, Name: "Find", Parent: wpStore, Span: at(wpFileSrc, "Find(", "Find", 0)},
	}
	f.Refs = []graph.Ref{{From: wpStoreF, To: wpFind, Rel: graph.RelOverrides, Span: at(wpFileSrc, "Find(", "Find", 0)}}
	// The API's Serve passes a placeholder already: it is not a call the change edits (Find there
	// takes two arguments in no fact); the test fixture's facts leave it out.
	f = tr.file("api/api.go", wpAPISrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: wpUpdate, Kind: graph.KindFunction, Name: "Update", Span: at(wpAPISrc, "func Update", "Update", 0)},
		{Symbol: wpGet, Kind: graph.KindFunction, Name: "Get", Span: at(wpAPISrc, "func Get", "Get", 0)},
		{Symbol: wpRoutes, Kind: graph.KindVariable, Name: "Routes", Span: at(wpAPISrc, "var Routes", "Routes", 0)},
		{Symbol: wpDelAll, Kind: graph.KindFunction, Name: "deleteAll", Span: at(wpAPISrc, "func deleteAll", "deleteAll", 0)},
		{Symbol: wpDel, Kind: graph.KindFunction, Name: "Del", Span: at(wpAPISrc, "func Del", "Del", 0)},
		{Symbol: wpServe, Kind: graph.KindFunction, Name: "Serve", Span: at(wpAPISrc, "func Serve", "Serve", 0)},
	}
	f.Refs = []graph.Ref{
		{From: wpUpdate, To: wpFind, Rel: graph.RelCall, Span: span(wpAPISrc, lineOf(wpAPISrc, "func Update")+1, "Find", 0)},
		{From: wpGet, To: wpFind, Rel: graph.RelCall, Span: at(wpAPISrc, "S.Find(c.Step)", "Find", 0)},
		{From: wpRoutes, To: wpGet, Rel: graph.RelReference, Span: at(wpAPISrc, "var Routes", "Get", 0)},
		{From: wpDelAll, To: wpFind, Rel: graph.RelCall, Span: at(wpAPISrc, "go func()", "Find", 0)},
		{From: wpDelAll, To: wpFind, Rel: graph.RelCall, Span: span(wpAPISrc, lineOf(wpAPISrc, "go func()")+1, "Find", 0)},
		{From: wpDel, To: wpDelAll, Rel: graph.RelCall, Span: at(wpAPISrc, "_ = deleteAll", "deleteAll", 0)},
	}
	f = tr.file("api/api_test.go", wpTestSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: wpTestFnd, Kind: graph.KindFunction, Name: "TestFind", Span: at(wpTestSrc, "func TestFind", "TestFind", 0)}}
	f.Refs = []graph.Ref{{From: wpTestFnd, To: wpFind, Rel: graph.RelCall, Span: at(wpTestSrc, "S.Find", "Find", 1)}}
	return tr, tr.graph()
}

// goRules are the Go pack's rules as the plan reads them.
func goRules(string) *protocol.RefactorRules {
	return &protocol.RefactorRules{Signatures: true, Entry: []string{"main", "init", "Test*"},
		Placeholders: []protocol.RefactorPlaceholder{{Type: "context.Context", Value: "context.TODO()"}}}
}

// Each call passes the first alternative it sees, else the pack's placeholder, never another value
// of the type it sees; with propagate, the functions around the placeholder's calls that can take
// the parameter get it too and their own callers pass theirs.
func TestSignatureArgumentPerCall(t *testing.T) {
	update := lineOf(wpAPISrc, "func Update") + 1
	tests := []struct {
		name      string
		params    []string
		propagate int
		want      []string // what the api's files read after (substrings)
		lines     []string // in the answer
		refused   string
	}{
		{name: "the new parameter's own name, which no call sees: the placeholder, never the caller's other value of its type",
			params: []string{"ctx context.Context <- ctx", "..."},
			want: []string{"func Update(c context.Context, st *model.Step) error {\n\treturn S.Find(context.TODO(), st)",
				"_ = S.Find(context.TODO(), c.Step)", "go func() { _ = S.Find(context.TODO(), st) }()\n\treturn S.Find(context.TODO(), st)",
				"_ = S.Find(context.TODO(), nil)"},
			lines: []string{"Passed for ctx: context.TODO() at 5 calls, where ctx is not in scope (below).",
				"api/api.go:" + strconv.Itoa(update) + " in api.Update (nothing in the workspace calls it)",
				"api/api.go:" + strconv.Itoa(lineOf(wpAPISrc, "S.Find(c.Step)")) + " in api.Get (passed as a value: what it is passed to fixes its parameters)",
				"in api.deleteAll\n",
				"api/api_test.go:5 in api.TestFind (called by name)",
				`To have the callers of api.deleteAll pass their own: signature(address="api.deleteAll", params=["ctx context.Context <- ctx", "..."])`}},
		{name: "a new parameter declared alone, of a type the pack has a placeholder for, is the same",
			params: []string{"ctx context.Context", "step"},
			want:   []string{"return S.Find(context.TODO(), st)", "_ = S.Find(context.TODO(), c.Step)"}},
		{name: "several alternatives, none seen: the placeholder, said with them",
			params: []string{"ctx context.Context <- ctx else cx", "..."},
			lines:  []string{"Passed for ctx: context.TODO() at 5 calls, where none of ctx, cx is in scope (below)."}},
		{name: "a stated alternative a call sees comes before the type's value: the handler passes its c",
			params: []string{"ctx context.Context <- ctx else c", "..."},
			want:   []string{"return S.Find(c, st)", "_ = S.Find(c, c.Step)", "return S.Find(context.TODO(), st)"},
			lines:  []string{"c (stated) at 2 calls: api/api.go:14,18"}},
		{name: "propagate: the helper with no context is given it, its caller passes its own; the goroutine keeps the placeholder",
			params: []string{"ctx context.Context <- ctx else c", "..."}, propagate: 1,
			want: []string{"func deleteAll(ctx context.Context, st *model.Step) error {\n\tgo func() { _ = S.Find(context.TODO(), st) }()\n\treturn S.Find(ctx, st)",
				"_ = deleteAll(c, c.Step)", "return S.Find(c, st)", "_ = S.Find(c, c.Step)"},
			lines: []string{"Threaded through api.deleteAll: given the new parameters too",
				"in api.deleteAll (in a function literal)"}},
		{name: "a type with no placeholder: the calls that see nothing refuse it, with the call to make",
			params:  []string{"n int <- n", "..."},
			refused: `Say what they pass after "else", as the last alternative: signature(address="log.Service.Find", params=["n int <- n else 0", "..."])`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := wpTree(t)
			p, err := planThreaded(context.Background(), g, tr.root, "log.Service.Find", tc.params, noneBuilt, goRules, tc.propagate, true, callform.MCP)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal saying %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)
			all := got["api/api.go"] + got["api/api_test.go"]
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("lacks %q:\n%s", w, all)
				}
			}
			out := strings.Join(p.summaryLines(nil), "\n") + "\n"
			for _, l := range tc.lines {
				if !strings.Contains(out, l) {
					t.Errorf("answer lacks %q:\n%s", l, out)
				}
			}
		})
	}
}

// A function given the new parameter passes it in place of the placeholder only as the argument
// of a call of a function this change changes (the third review of JK-KMJDM): Serve's call of
// S.Find, which this change does not change, keeps context.TODO() as written.
func TestSignatureThreadsThePlaceholder(t *testing.T) {
	tr, g := wpTree(t)
	p, err := planThreaded(context.Background(), g, tr.root, "api.Serve", []string{"ctx context.Context", "..."}, noneBuilt, goRules, 0, true, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	got := sigApplied(t, tr.root, p)["api/api.go"]
	if !strings.Contains(got, "func Serve(ctx context.Context, st *model.Step) error { return S.Find(context.TODO(), st) }") {
		t.Errorf("api.go:\n%s", got)
	}
	if out := strings.Join(p.summaryLines(nil), "\n"); strings.Contains(out, "Passing the new parameter in place of") {
		t.Errorf("answer:\n%s", out)
	}
}

func TestSplitAltsAndThreadParams(t *testing.T) {
	for in, want := range map[string][]string{
		"ctx":                                  {"ctx"},
		"ctx else c else context.TODO()":       {"ctx", "c", "context.TODO()"},
		`f(" else ") else g(a, b else c)`:      {`f(" else ")`, "g(a, b else c)"},
		"x elsewhere":                          {"x elsewhere"},
		"cond ? a : b else [a else b, c]":      {"cond ? a : b", "[a else b, c]"},
		"  r.Context()  else  context.TODO() ": {"r.Context()", "context.TODO()"},
	} {
		if got := splitAlts(in); !slices.Equal(got, want) {
			t.Errorf("splitAlts(%q) = %q, want %q", in, got, want)
		}
	}
	for _, tc := range []struct{ in, want []string }{
		{[]string{"ctx context.Context <- ctx", "..."}, []string{"ctx context.Context <- ctx", "..."}},
		{[]string{"ctx context.Context <- ctx", "step"}, []string{"ctx context.Context <- ctx", "..."}},
		{[]string{"step", "now time.Time <- time.Now()"}, []string{"...", "now time.Time <- time.Now()"}},
		{[]string{"ctx context.Context", "1", "2"}, []string{"ctx context.Context", "..."}},
	} {
		if got := threadParams(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("threadParams(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct{ text, want string }{
		{"context.Context", "context.Context"},
		{"ctxpkg.Context", "context.Context"},
		{"*gin.Context", "*github.com/gin-gonic/gin.Context"},
		{"*model.Step", "*model.Step"},
		{"string", "string"},
	} {
		got := typeKey(tc.text, func(q string) string {
			return map[string]string{"context": "context", "ctxpkg": "context", "gin": "github.com/gin-gonic/gin"}[q]
		})
		if got != tc.want {
			t.Errorf("typeKey(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// waitingJobs is a test run that never finishes on its own: Wait blocks until its context ends,
// or returns at once once cancelled.
type waitingJobs struct {
	tools.Jobs
	cancelled bool
}

func (j *waitingJobs) Submit(context.Context, tools.JobSpec) (int64, error) { return 1, nil }
func (j *waitingJobs) Wait(ctx context.Context, _ int64) error {
	if j.cancelled {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}
func (j *waitingJobs) Cancel(context.Context, int64) (bool, error) {
	j.cancelled = true
	return true, nil
}

type waitingJournal struct {
	verdictJournal
}

func (waitingJournal) FindJob(context.Context, int64) (tools.Run, bool, error) {
	return tools.Run{BuildNumber: 9, Status: "cancelled", Kind: "test"}, true, nil
}

// A refactoring's tests run within the deadline: past it they are cancelled and the answer says
// so, with what runs them; the call does not wait for them.
func TestTestsPastTheDeadline(t *testing.T) {
	jobs := &waitingJobs{}
	e := New(Config{Jobs: jobs, Journal: waitingJournal{}, TestDeadline: 50 * time.Millisecond}).newCall()
	start := time.Now()
	ts, err := e.testEdited(context.Background(), trial{r: tools.RefactorRequest{Dir: "/w"}}, []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !jobs.cancelled || !ts.cut || ts.ran || !strings.HasPrefix(ts.lead, "Tests did NOT finish: the tests of the workspace ran past 50ms and were cancelled (build #9; no test had finished)") ||
		!strings.HasSuffix(ts.lead, "To run them: build().") || !strings.Contains(ts.note, "did not finish (build #9)") {
		t.Errorf("tested = %+v, cancelled %v", ts, jobs.cancelled)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("waited %s", d)
	}
}

// A chain of callers in small (the agent bench's ladder signature, JK-KMJDM): a method, a direct
// caller, its caller and that one's caller, a direct caller with a value of its own of the name,
// and a test.
const (
	chInv  = "go gomod m v1 `m/inv`/Inv#"
	chRes  = "go gomod m v1 `m/inv`/Inv#Reserve()."
	chA    = "go gomod m v1 `m/shop`/A()."
	chB    = "go gomod m v1 `m/shop`/B()."
	chC    = "go gomod m v1 `m/shop`/C()."
	chRun  = "go gomod m v1 `m/shop`/Run()."
	chD    = "go gomod m v1 `m/shop`/D()."
	chTest = "go gomod m v1 `m/shop`/TestA()."
)

const chInvSrc = `package inv

type Inv struct{}

func (Inv) Reserve(n int) {}
`

const chShopSrc = `package shop

import "m/inv"

var I inv.Inv

func A(n int) { I.Reserve(n) }

func B(n int) { A(n) }

func C() { B(1) }

func D() { C() }

func Run(reason string) { I.Reserve(2) }
`

const chTestSrc = `package shop

import "testing"

func TestA(t *testing.T) { A(3) }
`

func chainTree(t *testing.T, refs ...graph.Ref) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := func(src, line, word string, n int) graph.Span { return span(src, lineOf(src, line), word, n) }
	f := tr.file("inv/inv.go", chInvSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: at(chInvSrc, "type Inv", "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: at(chInvSrc, "Reserve(", "Reserve", 0)},
	}
	f = tr.file("shop/shop.go", chShopSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chA, Kind: graph.KindFunction, Name: "A", Span: at(chShopSrc, "func A", "A", 0)},
		{Symbol: chB, Kind: graph.KindFunction, Name: "B", Span: at(chShopSrc, "func B", "B", 0)},
		{Symbol: chC, Kind: graph.KindFunction, Name: "C", Span: at(chShopSrc, "func C", "C", 0)},
		{Symbol: chD, Kind: graph.KindFunction, Name: "D", Span: at(chShopSrc, "func D", "D", 0)},
		{Symbol: chRun, Kind: graph.KindFunction, Name: "Run", Span: at(chShopSrc, "func Run", "Run", 0)},
	}
	f.Refs = []graph.Ref{
		{From: chA, To: chRes, Rel: graph.RelCall, Span: at(chShopSrc, "func A", "Reserve", 0)},
		{From: chB, To: chA, Rel: graph.RelCall, Span: at(chShopSrc, "func B", "A", 0)},
		{From: chC, To: chB, Rel: graph.RelCall, Span: at(chShopSrc, "func C", "B", 0)},
		{From: chD, To: chC, Rel: graph.RelCall, Span: at(chShopSrc, "func D", "C", 0)},
		{From: chRun, To: chRes, Rel: graph.RelCall, Span: at(chShopSrc, "func Run", "Reserve", 0)},
	}
	f.Refs = append(f.Refs, refs...)
	f = tr.file("shop/shop_test.go", chTestSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: chTest, Kind: graph.KindFunction, Name: "TestA", Span: at(chTestSrc, "func TestA", "TestA", 0)}}
	f.Refs = []graph.Ref{{From: chTest, To: chA, Rel: graph.RelCall, Span: at(chTestSrc, "func TestA", "A", 1)}}
	return tr, tr.graph()
}

// propagate threads a new parameter whose argument is stated, levels deep: a call inside a
// function given it passes it on, the callers past the levels pass what was stated, a caller with
// a value of its own of the name passes it, and a test (called by name) keeps the stated value.
func TestSignatureThreadsLevels(t *testing.T) {
	params := []string{"...", `reason string <- "auto"`}
	const clash = "it already declares or reads a name reason, which the new parameter would shadow"
	tests := []struct {
		name   string
		params []string
		levels int
		refs   []graph.Ref // more facts of shop.go
		want   []string    // shop.go and shop_test.go after (substrings)
		lacks  []string
		lines  []string // in the answer
		// kept is every function kept, by address, with why: Run declares reason, so it is kept
		// for that whatever uncalled says, and named with it, never as uncalled=false asked.
		kept map[string]string
		// thread: the functions nothing in the workspace calls are threaded, the default; this
		// table otherwise asks uncalled=false.
		thread bool
	}{
		{name: "no propagate: every call passes what was stated", params: params,
			want:  []string{`func A(n int) { I.Reserve(n, "auto") }`, `func Run(reason string) { I.Reserve(2, "auto") }`, "func B(n int) { A(n) }", "A(3) }"},
			lacks: []string{"Threaded", "Kept"}},
		// A call passes the new parameter's name only where this change made it the new parameter:
		// Run's own reason is not taken (the review of JK-KMJDM); Run, which declares reason, keeps
		// its parameters, named with that reason, called by nothing in the workspace or not.
		{name: "one level: the direct caller takes it and passes it on; its callers pass what was stated; one with a parameter of the name passes what was stated", params: params, levels: 1,
			want: []string{`func A(n int, reason string) { I.Reserve(n, reason) }`, `func B(n int) { A(n, "auto") }`, "func C() { B(1) }",
				`func Run(reason string) { I.Reserve(2, "auto") }`, `A(3, "auto") }`},
			lines: []string{"Threaded through shop.A: given the new parameters too",
				"Kept their parameters, their calls passing what was stated: shop.Run (" + clash + ").",
				`Threaded 1 level up (propagate=true), as asked: the calls in 1 more function that could take it pass what was stated: shop.B; a higher propagate reaches it.`,
				`Left: 1 function that calls inv.Inv.Reserve still passes "auto": it already uses the name reason`},
			lacks: []string{"Try:", "as uncalled=false asked", "Nothing is left"},
			kept:  map[string]string{"shop.Run": clash}},
		{name: "one level, the uncalled threaded: the same kept, for the same reason", params: params, levels: 1, thread: true,
			want:  []string{`func A(n int, reason string) { I.Reserve(n, reason) }`, `func Run(reason string) { I.Reserve(2, "auto") }`},
			lines: []string{"Kept their parameters, their calls passing what was stated: shop.Run (" + clash + ")."},
			lacks: []string{"as uncalled=false asked"},
			kept:  map[string]string{"shop.Run": clash}},
		{name: "two levels", params: params, levels: 2,
			want:  []string{`func A(n int, reason string) { I.Reserve(n, reason) }`, `func B(n int, reason string) { A(n, reason) }`, `func C() { B(1, "auto") }`, `A(3, "auto") }`},
			lines: []string{"Threaded through shop.A, shop.B", "pass what was stated: shop.C; a higher propagate reaches it."}},
		// A function nothing in the workspace calls keeps its parameters: its callers are outside.
		{name: "past the last function that can take it, threading ends; one nothing calls keeps its parameters, named", params: params, levels: 9,
			want: []string{`func C(reason string) { B(1, reason) }`, `func D() { C("auto") }`},
			lines: []string{"Threaded through shop.A, shop.B, shop.C: given",
				`Kept as uncalled=false asked: 1 function that calls shop.C directly still takes its old parameters and passes "auto", as nothing in the workspace calls it: shop.D.`,
				"Kept their parameters, their calls passing what was stated: shop.Run (" + clash + "); shop.TestA (called by name).",
				"Left: the function above that calls shop.C keeps its old parameters, as uncalled=false asked; 1 function that calls inv.Inv.Reserve still passes"},
			lacks: []string{"level up"},
			kept:  map[string]string{"shop.Run": clash, "shop.D": uncalledWhy, "shop.TestA": "called by name"}},
		// By default D, which nothing calls, is threaded too, named first as what code outside must
		// now pass; Run and the test, kept for their own reasons, stay kept.
		{name: "by default the one nothing calls is threaded too, named first with what it means for code outside", params: params, levels: 9, thread: true,
			want: []string{`func C(reason string) { B(1, reason) }`, `func D(reason string) { C(reason) }`, `func Run(reason string) { I.Reserve(2, "auto") }`},
			lines: []string{"Outside callers must change: 1 function nothing in the workspace calls now takes reason: shop.D. Code outside the workspace, or a framework that calls it by reflection or by name, must pass it; nothing in the workspace checks those calls. To keep its parameters instead, ask with uncalled=false.",
				"Threaded through 4 functions, 3 called in the workspace (shop.A, shop.B, shop.C) and the 1 named above: given"},
			lacks: []string{"as uncalled=false asked", "Nothing is left"},
			kept:  map[string]string{"shop.Run": clash, "shop.TestA": "called by name"}},
		{name: "one a framework may call (annotated from outside the workspace) keeps its parameters", params: params, levels: 9,
			refs:  []graph.Ref{{From: chD, To: "go gomod ext v1 `ext/fw`/Handler#", Rel: graph.RelReference, Context: "annotation", Span: span(chShopSrc, lineOf(chShopSrc, "func D"), "D", 0)}},
			want:  []string{`func C(reason string) { B(1, reason) }`, `func D() { C("auto") }`},
			lines: []string{"shop.D (annotated @Handler, which may make a framework call it)"}},
		// The name stated as the first alternative is what the asker said: a call that sees one
		// passes it (Run its own reason), and that call reads the caller's names, so Run is not
		// threaded. Only the first alternative decides (the second review of JK-KMJDM): A, whose
		// call takes the later "auto", is not threaded either.
		{name: "the parameter's own name stated first: a call seeing one passes it; a later alternative is passed as written, never threaded", params: []string{"...", `reason string <- reason else "auto"`}, levels: 1,
			want: []string{`func A(n int) { I.Reserve(n, "auto") }`, `func B(n int) { A(n) }`, `func Run(reason string) { I.Reserve(2, reason) }`},
			lines: []string{"shop.Run (its argument (reason) is not a literal, so it is passed as written)",
				`shop.A (its argument ("auto") is a later alternative, passed as written)`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := chainTree(t, tc.refs...)
			p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", tc.params, noneBuilt, goRules, tc.levels, !tc.thread, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if tc.kept != nil {
				kept := map[string]string{}
				for _, k := range p.kept {
					kept[k.address] = k.why
				}
				if !maps.Equal(kept, tc.kept) {
					t.Errorf("kept %v, want %v", kept, tc.kept)
				}
			}
			got := sigApplied(t, tr.root, p)
			for path, src := range map[string]string{"shop/shop.go": chShopSrc, "shop/shop_test.go": chTestSrc} {
				if _, ok := got[path]; !ok {
					got[path] = src
				}
			}
			all := got["shop/shop.go"] + got["shop/shop_test.go"]
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("lacks %q:\n%s", w, all)
				}
			}
			out := strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done(nil)
			for _, l := range tc.lines {
				if !strings.Contains(out, l) {
					t.Errorf("answer lacks %q:\n%s", l, out)
				}
			}
			for _, l := range tc.lacks {
				if strings.Contains(out, l) || strings.Contains(all, l) {
					t.Errorf("has %q:\n%s\n%s", l, out, all)
				}
			}
		})
	}
}
