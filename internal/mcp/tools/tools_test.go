package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file (run with -update after checking):\n--- got\n%s", name, got)
	}
}

// --- budgets ---

// Ceilings stand in for "do not waste tokens": every word must make a
// capability discoverable, prevent a wasted turn or make the next action more
// reliable. Raise one when a bench slice or transcripts show the added words
// save a turn, and say so in the commit; cut words that do none of these.
// They start from the Java server's: the default tools/list reply 3,600 bytes,
// build 664, rename 760, and deps 532, raised to 565 here for the ecosystem
// hint (a package id now names its ecosystem, and a call without it is refused
// in a workspace with two).
//
// Each keeps a literal headroom ([mcptest.Ceiling]): the text stays that many
// bytes under it, so one more true sentence fits without a re-base, and a
// re-base is a reviewable line. Measured sizes are in testdata/sizes.txt.
//
// Each lowered by 12 on 2026-12-19, the bytes goal's description saved ("the task in under eight
// words, the same until it changes"): the same fact in fewer words (tk-answers).
var cardCeilings = map[string]mcptest.Ceiling{
	"build": {Limit: 626, Headroom: 12}, "deps": {Limit: 527, Headroom: 8}, "rename": {Limit: 715, Headroom: 48},
	"update": {Limit: 649, Headroom: 32}, "publish": {Limit: 561, Headroom: 16},
}

var (
	// anyCard holds every card without one of its own: code is the largest (1,012). Raised from
	// 1,024 by the 20 bytes the code card's words take past the headroom: a file: rename moves
	// the file, and a rest parameter redeclared without its dots takes its arguments as one list
	// (921 to 1,012 bytes); on the agent bench (t8) the one-tool arm moved every file by hand and
	// made 0 of 4 signature calls (JK-R4V5D).
	anyCard = mcptest.Ceiling{Limit: 1_044, Headroom: 32}
	// listingCeiling is the default tools/list reply, paid on every turn. Lowered
	// from 3,600 when diagnostics left the list (2,985 to 2,711 bytes), and with
	// the cards' wording (2,608). Raised to 3,522 on 2026-12-16: signature first-class; Sonnet
	// made 0 signature calls behind skill+call and 3 of 3 with its own tool, -21% tokens, -17%
	// USD on Woodpecker (bench mp-wp6s-adopt) (2,599 to 3,226 bytes where it is listed). Raised
	// to 3,601 on 2026-12-19 by the 105 bytes of signature's uncalled (3,296 to 3,401 bytes): the
	// owner's coordinator ruled that only the asker knows whether the workspace's uncalled public
	// functions are an application's (thread them) or a library's (keep them), so propagate keeps
	// them unless asked; on the agent bench's ladder (tks-review) 63 of 75 direct callers were
	// uncalled, kept, and finished by hand at 3 more turns and twice the tokens (JK-KMJDM).
	// Raised to 3,608 the same day by 7 bytes (3,401 to 3,408): uncalled's card says when to
	// choose it on the first call; in 20 bench runs (tks-ab3, tks-cde) no agent did, and each
	// finished with a second call. Raised to 3,646 the same day by 38 bytes (3,408 to 3,446):
	// signature's card says to call it before editing the function, then use the parameter; on the
	// agent bench (tks-r1) all five Java agents edited the body first, were refused because the
	// workspace no longer built, and undid the edit, two turns in every run (JK-KMJDM). Raised to
	// 3,669 the same day by 23 bytes (3,446 to 3,469): uncalled is said up front, true or false,
	// and a change with such callers not said is refused asking which, so the card says the three
	// states (the second review of JK-KMJDM ended the two-step flow that left half-done changes).
	// Lowered to 3,622 on 2026-12-19 by the 47 bytes the cards' trim saved (3,469 to 3,422):
	// goal's description (12 on build and on rename), signature's propagate (8), check (4) and the
	// params forms in backticks, not escaped quotes (8), less uncalled's 8 more (each value says
	// what it does to the callers: all four failed runs of tk-measure passed false, read as safe),
	// and skill's tool= (11), which now points at unlisted tools only. Lowered to 3,598 on
	// 2026-12-20 by the 24 bytes uncalled's description saved (3,422 to 3,398): threading the
	// callers nothing in the workspace calls is the default, false opts out, and nothing asks.
	listingCeiling = mcptest.Ceiling{Limit: 3_598, Headroom: 200}
	// listingWithoutSignature is the default tools/list where signature is not listed (an
	// unpinned session; a project whose packs change no parameters): what it was before
	// signature joined the list. Raised from 2,599 on 2026-12-17 by the 5 bytes of usages'
	// "file:<path> (importers, anchors)" (was "(its anchors)", less "a" before "symbol id"):
	// a file's usages name its importers, which an agent moving a TypeScript file on the agent
	// bench (ts1-move, 0.73.0) grepped for instead (39k characters), set on the owner's
	// coordinator's word (JK-VH2KK). Raised to 2,612 on 2026-12-17 by the 8 bytes of rename's
	// "Rename or move": on the agent bench (r73-lad-sonnet, go020-move, +33% turns) Sonnet asked
	// skill how to move a type and moved it by hand (JK-FHSZG).
	// Lowered to 2,577 on 2026-12-19 by the 35 bytes of goal's (12 on build and on rename) and
	// skill's (11) trims (2,612 to 2,577), as at listingCeiling.
	listingWithoutSignature = 2_577
	// loopDescription is a default card's description.
	loopDescription = mcptest.Ceiling{Limit: 160, Headroom: 4}
	// everyTool is the whole extended tools/list, which a host never asks for, but
	// [mcp.Options.AllTools] sends on every turn. Raised from 15,000 at wave D's
	// integration for call (the route to off-list tools that write, so skill can be
	// read-only) and the read-only marks; the default list fell by 287 bytes with it.
	// Lowered to the cards' wording (14,711 bytes). Raised to 15,587 for signature (476 bytes),
	// set by the owner's coordinator on its one-call result against 9 turns and 137-183k tokens
	// of the agent bench's ts1-signature (series t2). Raised to 15,604 by the 17 bytes of " (1 is
	// the first)" on signature's positions, so none is read as counted from 0 (JK-TYQ90). Raised
	// to 15,757 by the 155 bytes of signature's several addresses, "...", "a else b", propagate and
	// the opt-in check (15,202 to 15,357 bytes): on the agent bench's wp-logstore-ctx they make the
	// change one call where agents made 3 to 9 and finished none (JK-51V6Y). Raised to 15,858 by
	// the 101 bytes of signature's rest form (77) and move's "A file moves by rename." (24)
	// (15,357 to 15,458 bytes): on the agent bench's t8, signature through MCP succeeded in 2 of
	// 10 calls, each refused guess a rest parameter's form, and file moves were made by hand
	// (JK-R4V5D). Raised to 15,862 on 2026-12-17 by the 4 bytes past the headroom of rename's
	// "Rename or move" (8; 15,454 to 15,462 bytes): on the agent bench (r73-lad-sonnet, go020-move)
	// Sonnet asked skill how to move a type, never called rename, and moved it by hand (JK-FHSZG).
	// Raised to 15,919 on 2026-12-19 by the 60 bytes of signature's propagate levels (43: its
	// description, 31, and its type, boolean or integer, 12) and its positions' " (1 is the
	// first)" (17) (15,459 to 15,519 bytes): on the agent bench (tks-base,
	// lad-ts500-signature and lad-java500-signature, Sonnet) the agent passed propagate, which
	// threaded nothing, then made 75 signature calls, one per caller, and scripted the rest;
	// propagate now threads the stated argument through the callers in one call (JK-KMJDM).
	// Raised to 16,024 on 2026-12-19 by the same 105 bytes of signature's uncalled (15,519 to
	// 15,624 bytes), for the reason given at listingCeiling, and to 16,031 by its 7 more (15,631),
	// and to 16,069 by the 38 bytes of "before editing" on signature's card (15,669), for the reason
	// given at listingCeiling, and to 16,092 by the 23 of uncalled's three states (15,692).
	// Lowered to 16,009 on 2026-12-19 by the 83 bytes of the cards' trim (15,692 to 15,609): goal's
	// description on every tool that takes it, and signature's and skill's, as at listingCeiling.
	// Lowered to 15,985 on 2026-12-20 by uncalled's 24 bytes (15,609 to 15,585), as at
	// listingCeiling.
	everyTool = mcptest.Ceiling{Limit: 15_985, Headroom: 400}
)

func TestBudgets(t *testing.T) {
	set := New(everyBackend())
	s, err := mcp.NewServer(mcp.Options{Catalog: set, Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	for _, pinned := range []bool{false, true} {
		listingCeiling.Check(t, fmt.Sprintf("default tools/list reply (pinned %v)", pinned), len(s.Listing(false, pinned)))
		everyTool.Check(t, fmt.Sprintf("extended tools/list reply (pinned %v)", pinned), len(s.Listing(true, pinned)))
	}
	// A project whose packs change no function's parameters, and an unpinned session, are not
	// listed signature: they pay what they paid before it was listed anywhere.
	b := everyBackend()
	b.Signatures = func(string) bool { return false }
	without, _ := mcp.NewServer(mcp.Options{Catalog: New(b), Version: "t"})
	for _, pinned := range []bool{false, true} {
		for _, srv := range []*mcp.Server{s, without} {
			if n := len(srv.Listing(false, pinned)); (srv == without || !pinned) && n > listingWithoutSignature {
				t.Errorf("default tools/list without signature (pinned %v) is %d bytes, more than %d", pinned, n, listingWithoutSignature)
			}
		}
	}
	if !strings.Contains(string(s.Listing(false, true)), `"name":"signature"`) || strings.Contains(string(s.Listing(false, false)), `"name":"signature"`) ||
		strings.Contains(string(without.Listing(false, true)), `"name":"signature"`) {
		t.Errorf("signature must be listed to a session pinned to a project whose packs change parameters, and only there")
	}
	for _, name := range Default {
		d := set.Tool(name).Spec().Description
		loopDescription.Check(t, "default card "+name+"'s description", len(d))
		if !strings.HasSuffix(d, ".") {
			t.Errorf("default card %s must end with a period: %q", name, d)
		}
	}
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		card := mcp.MustMarshal(sp.Card(false))
		_, hasGoal := sp.Input.Prop(goalArg)
		if ceiling, ok := cardCeilings[sp.Name]; ok {
			ceiling.Check(t, sp.Name+" card", len(card))
			if !hasGoal || !slices.Contains(sp.Input.Required, goalArg) {
				t.Errorf("%s starts work and must require goal", sp.Name)
			}
		} else {
			anyCard.Check(t, sp.Name+" card", len(card))
			if hasGoal {
				t.Errorf("%s does not start work and must not take goal", sp.Name)
			}
		}
		if bytes.Contains(card, []byte("jk_")) {
			t.Errorf("%s card carries a jk_ prefix", sp.Name)
		}
	}
}

// The AGENTS.md section is three sentences (agents.Section) and initialize sends no instructions:
// what they taught that still matters is on the skill's pages, which skill() and `jk skill` serve.
func TestSkillCarriesWhatTheSectionDropped(t *testing.T) {
	core := DefaultSkills{}.Core()
	code, _ := DefaultSkills{}.Topic("code")
	for _, c := range []struct{ page, text, want string }{
		{"core", core, "Run, read the verdict, edit, rerun."},
		{"core", core, "`passed before on identical inputs` is verified"},
		{"core", core, "`build(tests=[\"T\"])`"},
		{"core", core, "move a file or directory"},
		{"code", code, "`signature(address=X, params=[…])`"},
		{"code", code, "move a type to `pkg.T`"},
		{"code", code, "Call it first, no `usages` before it"},
		{"code", code, "A complete answer is final"},
	} {
		if !strings.Contains(c.text, c.want) {
			t.Errorf("the %s page lacks %q", c.page, c.want)
		}
	}
	if d := New(everyBackend()).Tool("skill").Spec().Description; !strings.Contains(d, "tool= an unlisted tool's card") {
		t.Errorf("the skill card must give the route to off-list tools: %s", d)
	}
}

func TestDefaultAndExtendedLists(t *testing.T) {
	set := New(everyBackend())
	var names []string
	for _, tl := range set.Tools() {
		names = append(names, tl.Spec().Name)
	}
	want := []string{"skill", "call", "status", "cancel", "bind", "project", "history", "flaky", "slowest", "diagnostics", "details", "build", "run",
		"publish", "why", "outdated", "update", "graph", "deps", "workspace", "config", "toolchain", "usages", "rename", "query", "read", "find", "delete",
		"move", "pull_up", "extract_interface", "signature", "code"}
	if !slices.Equal(names, want) {
		t.Errorf("tools %v", names)
	}
	if !slices.Equal(set.Default("/pinned"), []string{"build", "usages", "rename", "signature", "skill", "call"}) {
		t.Errorf("default %v", set.Default("/pinned"))
	}
	if !slices.Equal(set.Default(""), []string{"build", "usages", "rename", "skill", "call"}) {
		t.Errorf("unpinned default %v", set.Default(""))
	}
	for _, name := range []string{"rename", "delete", "move", "pull_up", "extract_interface", "deps", "update", "build", "toolchain"} {
		if set.Tool(name).Spec().ReadOnly {
			t.Errorf("%s writes and must not be read-only", name)
		}
	}
	// skill shows every card and runs only read-only tools, so a host may run it unasked; call runs
	// the ones that write, and must not tell a host it is safe to run unasked.
	if !set.Tool("skill").Spec().ReadOnly {
		t.Errorf("skill must be read-only: it runs no tool that writes")
	}
	if set.Tool("call").Spec().ReadOnly {
		t.Errorf("call runs tools that write and must not be read-only")
	}
	for _, name := range []string{"usages", "find", "read", "query", "diagnostics", "why", "outdated", "graph", "slowest"} {
		if !set.Tool(name).Spec().ReadOnly {
			t.Errorf("%s must be read-only", name)
		}
	}
}

func TestCardsGolden(t *testing.T) {
	set := New(everyBackend())
	s, _ := mcp.NewServer(mcp.Options{Catalog: set, Version: "t"})
	var b bytes.Buffer
	if err := json.Indent(&b, s.Listing(true, false), "", "  "); err != nil {
		t.Fatal(err)
	}
	golden(t, "cards.json", b.String()+"\n")
	nb := everyBackend()
	nb.Signatures = func(string) bool { return false }
	without, _ := mcp.NewServer(mcp.Options{Catalog: New(nb), Version: "t"})
	var sizes strings.Builder
	fmt.Fprintf(&sizes, "default tools/list with signature (pinned to a project whose packs change parameters) %d bytes; without it %d bytes (pinned %d)\n",
		len(s.Listing(false, true)), len(s.Listing(false, false)), len(without.Listing(false, true)))
	fmt.Fprintf(&sizes, "every tool %d bytes; build and code %d bytes (pinned %d)\n",
		len(s.Listing(true, false)), len(s.ListingOf([]string{"build", "code"}, false, false)), len(s.ListingOf([]string{"build", "code"}, false, true)))
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		mark := " "
		if slices.Contains(Default, sp.Name) {
			mark = "*"
		}
		fmt.Fprintf(&sizes, "%s %-18s card %4d  description %3d\n", mark, sp.Name, len(mcp.MustMarshal(sp.Card(false))), len(sp.Description))
	}
	served := New(Backends{Jobs: newFakeJobs(&fakeJournal{}), Journal: &fakeJournal{}, Deps: &fakeDeps{}, Refactor: wiredRefactor{}})
	ss, _ := mcp.NewServer(mcp.Options{Catalog: served, Version: "t"})
	var servedNames []string
	for _, tl := range served.Tools() {
		servedNames = append(servedNames, tl.Spec().Name)
	}
	fmt.Fprintf(&sizes, "as jkd wires it (no app backend; rename, delete, move, pull_up, signature): %d tools (%s)\n", len(servedNames), strings.Join(servedNames, ", "))
	fmt.Fprintf(&sizes, "as jkd wires it: default tools/list %d bytes (pinned %d), every tool %d bytes\n",
		len(ss.Listing(false, false)), len(ss.Listing(false, true)), len(ss.Listing(true, false)))
	fmt.Fprintf(&sizes, "as jkd wires it, listing build and code (jk mcp --tools build,code): tools/list %d bytes (pinned %d)\n",
		len(ss.ListingOf([]string{"build", "code"}, false, false)), len(ss.ListingOf([]string{"build", "code"}, false, true)))
	golden(t, "sizes.txt", sizes.String())
}

// everyBackend serves every tool, for the tests that read every card.
func everyBackend() Backends {
	return Backends{Jobs: newFakeJobs(&fakeJournal{}), Deps: &fakeDeps{}, Apps: &fakeApps{}, Refactor: everyRefactor{}, Signatures: func(string) bool { return true }}
}

// wiredRefactor offers what internal/refactor makes (refactor.Engine.Available): rename, delete,
// move, pull up and signature.
type wiredRefactor struct{ NoRefactor }

func (wiredRefactor) Available(op string) bool {
	return op == "rename" || op == "delete" || op == "move" || op == "pull-up" || op == "signature"
}

// everyRefactor offers every refactoring.
type everyRefactor struct{ NoRefactor }

func (everyRefactor) Available(string) bool { return true }

// A tool whose backend the daemon lacks is neither listed nor named by a
// playbook: it would only answer "not available" while its card costs every turn (D2).
func TestUnservedToolsAreNotListed(t *testing.T) {
	set := New(Backends{})
	var names []string
	for _, tl := range set.Tools() {
		names = append(names, tl.Spec().Name)
	}
	for _, gone := range []string{"deps", "why", "outdated", "run", "publish", "rename", "delete", "move", "pull_up", "extract_interface"} {
		if slices.Contains(names, gone) || set.Tool(gone) != nil {
			t.Errorf("%s is listed with no backend", gone)
		}
	}
	if !slices.Equal(set.Default("/pinned"), []string{"build", "usages", "skill", "call"}) {
		t.Errorf("default %v", set.Default("/pinned"))
	}
	for _, p := range set.Prompts() {
		if strings.Contains(p.Text, "deps") {
			t.Errorf("playbook %s goes through deps", p.Name)
		}
	}
	full, _ := mcp.NewServer(mcp.Options{Catalog: New(everyBackend()), Version: "t"})
	s, _ := mcp.NewServer(mcp.Options{Catalog: set, Version: "t"})
	if a, b := len(s.Listing(false, false)), len(full.Listing(false, false)); a >= b-500 {
		t.Errorf("default tools/list %d bytes, with every backend %d", a, b)
	}
}

// --- build ---

func TestBuildVerdicts(t *testing.T) {
	both(t, func(t *testing.T, tr string) {
		r := newRig(t)
		c, _ := r.client(t, tr, nil)
		res := c.Tool("build", map[string]any{"goal": "fix the build", "dir": r.dir, "members": "api, web", "tests": []any{"ShopTest"}, "suites": []any{"unit"}})
		if res.IsError || res.Text != "OK test "+filepath.Base(r.dir)+" · 2 tests · 900ms\n" {
			t.Fatalf("verdict: %+v", res)
		}
		spec := r.jobs.last()
		if spec.Kind != "test" || spec.Dir != r.dir || !slices.Equal(spec.Members, []string{"api", "web"}) ||
			!slices.Equal(spec.Tests, []string{"ShopTest"}) || spec.Goal != "fix the build" || !strings.HasPrefix(spec.Session, "mcptest ") {
			t.Errorf("spec %+v", spec)
		}
		// The bind carries the next call.
		r.jobs.status = "failed"
		res = c.Tool("build", map[string]any{"kind": "build"})
		if !strings.HasPrefix(res.Text, "FAIL build ") || !strings.Contains(res.Text, "E src/app/main.x:3:8") {
			t.Errorf("failed verdict: %+v", res)
		}
		buildTakes := "build takes goal, kind, dir, members, tests, suites, jid, id, decision (also check, include_tags, exclude_tags, skip_tests, wait, timeout_s).\n"
		for _, tc := range []struct {
			args map[string]any
			want string
		}{
			// The kinds are the backend's (one list, the pipeline's): gate is not one (D1).
			{map[string]any{"kind": "gate"}, "kind=gate is not a job this jkd runs; build takes test, build, compile, check, vet, lint, package, dist\n"},
			{map[string]any{"kind": "bogus"}, "kind=bogus is not a job this jkd runs; build takes test, build, compile, check, vet, lint, package, dist\n"},
			{map[string]any{"modules": []any{"api"}}, "build: modules: unknown argument; did you mean members? " + buildTakes},
			{map[string]any{"classes": []any{"ShopTest"}}, "build: classes: unknown argument; did you mean tests? " + buildTakes},
			{map[string]any{"aot_cache": true}, "build: aot_cache: unknown argument. " + buildTakes},
			{map[string]any{"x": 1, "y": 2}, "build: x, y: unknown arguments. " + buildTakes},
			{map[string]any{"members": 3}, `build: members: expected a list of strings, as "members": ["…"]; got 3.` + "\n"},
			{map[string]any{"skip_tests": "maybe"}, `build: skip_tests: expected true or false, as "skip_tests": true; got "maybe".` + "\n"},
			// Nothing this jkd serves stands behind affected or deadline_s: they are no arguments.
			{map[string]any{"affected": true}, "build: affected: unknown argument. " + buildTakes},
			{map[string]any{"deadline_s": 60}, "build: deadline_s: unknown argument. " + buildTakes},
		} {
			if res := c.Tool("build", tc.args); !res.IsError || res.Text != tc.want {
				t.Errorf("build %v: %+v, want %q", tc.args, res, tc.want)
			}
		}
		r.jobs.refuse = "the daemon is draining"
		if res := c.Tool("build", nil); !res.IsError || res.Text != "the daemon is draining\n" {
			t.Errorf("refused submit: %+v", res)
		}
	})
}

func TestBuildWithoutDirIsRefused(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	if res := c.Tool("build", nil); !res.IsError || !strings.Contains(res.Text, "requires arguments.dir") {
		t.Fatalf("%+v", res)
	}
}

func TestBuildDetachTimeoutAndResume(t *testing.T) {
	r := newRig(t)
	r.jobs.hold = true
	c, _ := r.client(t, "http", nil)
	res := c.Tool("build", map[string]any{"dir": r.dir, "wait": false})
	if res.Text != "RUNNING test jid=42\nbuild(jid=42)\n" {
		t.Fatalf("detached: %+v", res)
	}
	// A duplicate build waits on the same job: one number per job.
	res = c.Tool("build", map[string]any{"dir": r.dir, "timeout_s": 1})
	if res.Text != "TIMEOUT test jid=42\nbuild(jid=42)\n" {
		t.Fatalf("timeout: %+v", res)
	}
	p := c.Go("tools/call", map[string]any{"name": "build", "arguments": map[string]any{"jid": 42}})
	time.Sleep(10 * time.Millisecond)
	r.jobs.settle(42, "succeeded")
	if res := mcptest.ToolResultOf(p.Wait(t)); !strings.HasPrefix(res.Text, "OK test ") {
		t.Fatalf("resume: %+v", res)
	}
	// id=N of a live job waits on it; id=latest rereads the newest verdict.
	if res := c.Tool("build", map[string]any{"id": "latest"}); !strings.HasPrefix(res.Text, "OK test ") {
		t.Errorf("id=latest: %+v", res)
	}
	if res := c.Tool("build", map[string]any{"id": "999"}); !res.IsError || res.Text != "no matching build\n" {
		t.Errorf("id=999: %+v", res)
	}
	if res := c.Tool("build", map[string]any{"jid": 7}); res.Text != "FAIL build jid=7\nno run record\n" {
		t.Errorf("unknown jid: %+v", res)
	}
}

func TestBuildProgressAndCancel(t *testing.T) {
	both(t, func(t *testing.T, tr string) {
		r := newRig(t)
		// Seconds at their length: the call's own wait (240 s) must outlast the steps below on any
		// load, so that what ends it is the client's cancel.
		r.b.Timing.Second = time.Second
		r.jobs.hold = true
		c, _ := r.client(t, tr, nil)
		p := c.GoTool("build", map[string]any{"dir": r.dir, "goal": "g"}, "tok")
		// Wait for the job, then make it report a step.
		waitUntil(t, "live build job", func() bool { return len(r.jobs.Live()) > 0 })
		r.jobs.setProgress(42, JobProgress{Kind: "test", Step: "api: compile", Percent: 45})
		n := c.NextNote(t, "notifications/progress", hungAfter)
		if n.Params["message"] != "api: compile · 45%" || n.Params["total"] != float64(100) || n.Params["progressToken"] != "tok" {
			t.Fatalf("progress: %s", n.Raw)
		}
		r.jobs.setProgress(42, JobProgress{Kind: "test", Held: true, HeldMs: 3000, NeedBytes: 2 << 30, FreeBytes: 512 << 20, Percent: 45})
		for {
			n = c.NextNote(t, "notifications/progress", hungAfter)
			if strings.HasPrefix(n.Params["message"].(string), waiting) {
				break
			}
		}
		if n.Params["message"] != waiting+" (need 2.0 GiB, free 512 MiB)" {
			t.Errorf("hold: %v", n.Params["message"])
		}
		r.jobs.setProgress(42, JobProgress{Kind: "test", TotalHeldMs: 3000, Percent: 50})
		for {
			n = c.NextNote(t, "notifications/progress", hungAfter)
			if strings.HasPrefix(n.Params["message"].(string), "Resumed") {
				break
			}
		}
		// The client cancels the call: the job is cancelled and the call
		// answers with its verdict.
		c.Notify("notifications/cancelled", map[string]any{"requestId": p.ID, "reason": "user pressed escape"})
		res := mcptest.ToolResultOf(p.Wait(t))
		if !strings.HasPrefix(res.Text, "FAIL test ") || !strings.Contains(res.Text, "cancelled") || !strings.HasSuffix(res.Text, "on hold for memory 3s in all\n") {
			t.Fatalf("cancelled verdict: %q", res.Text)
		}
	})
}

func TestShortClientsParkUnderTheirTimeout(t *testing.T) {
	c := &mcp.Call{}
	if clientWaitS(c) != defaultWaitS {
		t.Error("default wait")
	}
	// Cursor gives up at 60 s.
	r := newRig(t)
	r.jobs.hold = true
	r.b.Timing.Second = time.Millisecond
	cl, _ := r.client(t, "http", map[string]any{"clientInfo": map[string]any{"name": "Cursor"}})
	start := time.Now()
	res := cl.Tool("build", map[string]any{"dir": r.dir})
	if !strings.HasPrefix(res.Text, "TIMEOUT") || time.Since(start) > 2*time.Second {
		t.Fatalf("%+v after %v", res, time.Since(start))
	}
}

// --- journal tools ---

func TestJournalTools(t *testing.T) {
	r := newRig(t)
	for i := range 12 {
		st := "succeeded"
		if i%3 == 0 {
			st = "failed"
		}
		r.journal.add(Run{Dir: r.dir, Kind: "test", Status: st, Job: int64(100 + i), DurationMs: 10})
	}
	for i := range 30 {
		r.journal.events = append(r.journal.events, json.RawMessage(fmt.Sprintf(`{"type":"diagnostic","seq":%d,"pad":"%s"}`, i, strings.Repeat("x", 2000))))
	}
	c, _ := r.client(t, "http", nil)
	if res := c.Tool("diagnostics", map[string]any{"dir": r.dir}); res.Text != "E src/app/main.x:3:8 undefined: handler (run 12, at most 200)\n" {
		t.Errorf("diagnostics: %q", res.Text)
	}
	if res := c.Tool("diagnostics", map[string]any{"file": "src/x.go", "limit": 5000}); res.Text != "E src/x.go:3:8 undefined: handler (at most 200)\n" {
		t.Errorf("diagnostics file: %q", res.Text)
	}
	if res := c.Tool("diagnostics", map[string]any{"dir": filepath.Join(r.dir, "elsewhere")}); res.Text != "0 diagnostics\n" {
		t.Errorf("no run: %q", res.Text)
	}
	// details: the newest events within the byte budget, then the cursor pages back.
	res := c.Tool("details", nil)
	var env struct {
		Type      string            `json:"type"`
		Truncated bool              `json:"truncated"`
		Next      *int              `json:"next"`
		Run       string            `json:"run"`
		Count     int               `json:"count"`
		Events    []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(res.Structured, &env); err != nil {
		t.Fatal(err)
	}
	if env.Type != "details" || env.Run != "10" || !env.Truncated || env.Next == nil || len(env.Events) == 0 || len(env.Events) == 30 {
		t.Fatalf("details page: run %s truncated %v next %v events %d", env.Run, env.Truncated, env.Next, len(env.Events))
	}
	total := len(env.Events)
	for env.Truncated {
		res = c.Tool("details", map[string]any{"next": *env.Next})
		env.Next, env.Events, env.Truncated = nil, nil, false
		if err := json.Unmarshal(res.Structured, &env); err != nil {
			t.Fatal(err)
		}
		total += len(env.Events)
	}
	if total != 30 {
		t.Errorf("paging saw %d of 30 events", total)
	}
	// history: a page, then next.
	res = c.Tool("history", map[string]any{"limit": 5})
	var hist struct {
		Truncated bool              `json:"truncated"`
		Next      int               `json:"next"`
		Hint      string            `json:"hint"`
		Records   []json.RawMessage `json:"records"`
	}
	_ = json.Unmarshal(res.Structured, &hist)
	if !hist.Truncated || hist.Next != 5 || hist.Hint != "history next=5" || len(hist.Records) != 5 || res.Text != "5 runs, more with next" {
		t.Errorf("history: %s / %s", res.Text, res.Structured)
	}
	res = c.Tool("history", map[string]any{"limit": 5, "next": 10})
	if res.Text != "2 runs" {
		t.Errorf("last page: %s", res.Text)
	}
	if res := c.Tool("history", map[string]any{"success": false}); res.Text != "4 runs" {
		t.Errorf("failed only: %s", res.Text)
	}
	// flaky
	if res := c.Tool("flaky", nil); res.IsError || !strings.Contains(string(res.Structured), `"flakes":3`) {
		t.Errorf("flaky list: %+v", res)
	}
	if res := c.Tool("flaky", map[string]any{"action": "release"}); !res.IsError || !strings.Contains(res.Text, "release requires test") {
		t.Errorf("flaky release without test: %+v", res)
	}
	if res := c.Tool("flaky", map[string]any{"action": "issue", "test": "ShopTest"}); !res.IsError || !strings.Contains(res.Text, "issue requires issue") {
		t.Errorf("flaky issue: %+v", res)
	}
	if res := c.Tool("flaky", map[string]any{"action": "show", "test": "ShopTest"}); res.IsError || r.journal.flaky[len(r.journal.flaky)-1].Test != "ShopTest" {
		t.Errorf("flaky show: %+v", res)
	}
}

// --- graph tools ---

func TestGraphTools(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	c.Tool("project", map[string]any{"dir": r.dir})
	var answers strings.Builder
	record := func(name string, args map[string]any) mcptest.ToolResult {
		res := c.Tool(name, args)
		b, _ := json.Marshal(args)
		fmt.Fprintf(&answers, "== %s %s (isError %v)\n%s\n", name, b, res.IsError, res.Text)
		return res
	}
	if res := record("usages", map[string]any{"address": "Shop.total"}); !strings.HasPrefix(res.Text, "Usages of Shop.total() (2 overloads): 2 sites in 1 file (all verified); 1 holder: 1 in main sources, 0 in tests.\nNot complete:") {
		t.Errorf("usages: %q", res.Text)
	}
	record("usages", map[string]any{"address": "Shop.total", "transitive": true})
	if res := record("usages", map[string]any{"address": "env:TOKEN"}); !strings.Contains(res.Text, "defined:") {
		t.Errorf("anchor: %q", res.Text)
	}
	record("usages", map[string]any{"address": "env:*"})
	record("usages", map[string]any{"address": "file:a/Cart.x:7"})
	record("usages", map[string]any{"address": "Nope.nothing"})
	res := record("usages", map[string]any{"address": "Shop", "token_budget": 1})
	if !strings.Contains(res.Text, "Usages of Shop") {
		t.Errorf("tiny budget: %q", res.Text)
	}
	record("find", map[string]any{"name": "*", "kind": "method"})
	if res := record("find", map[string]any{"extends": "Base"}); !strings.Contains(res.Text, "Shop  a/Shop.x") || strings.Contains(res.Text, "Cart  a/Cart.x") {
		t.Errorf("find extends: %q", res.Text)
	}
	record("find", map[string]any{"name": "s*", "visibility": "public"})
	if res := record("read", map[string]any{"address": "Shop.total"}); !strings.Contains(res.Text, "3| ") || !strings.Contains(res.Text, "6| ") {
		t.Errorf("read content: %q", res.Text)
	}
	// The structure view is the old engine's: source order, line numbers, the type's range once.
	if res := record("read", map[string]any{"address": "Shop", "view": "structure"}); !strings.HasPrefix(res.Text, "1| public class Shop extends Base  a/Shop.x:1-12\n3|   int total()\n6|   int total(int)\n9|   field items\nsha a/Shop.x@") {
		t.Errorf("read structure: %q", res.Text)
	}
	record("read", map[string]any{"address": "Shop.*"})
	record("read", map[string]any{"address": "a/Cart.x#line=2,4"})
	record("read", map[string]any{"address": "a/Cart.x"})
	if res := record("read", map[string]any{"address": "Shop", "token_budget": 100, "view": "content"}); len(res.Text) > 700 {
		t.Errorf("read over budget: %d bytes", len(res.Text))
	}
	record("query", map[string]any{"question": "who calls Shop.total and what does Cart use?"})
	record("query", map[string]any{"question": "what is the meaning of it all"})
	if res := record("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum"}); !res.IsError || !strings.HasPrefix(res.Text, "rename is not available yet in this jk: nothing was edited. Edit these by hand:") {
		t.Errorf("rename unavailable: %q", res.Text)
	}
	record("extract_interface", map[string]any{"address": "Shop", "to": "Totals"})
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"rename", map[string]any{"address": "Shop.total"}, `rename: to: required, as "to": "…". rename takes goal, address, to, also, check, base_sha, dir.` + "\n"},
		{"rename", map[string]any{"address": "Shop.total", "to": "sum", "also": "everything"}, "also takes ids (c1,c3), ranges (c2-c5), declared, inferred, strings, comments or all\n"},
		{"delete", map[string]any{"address": "Shop.total", "kind": "package"}, `delete: kind: expected one of method, field, type, as "kind": "method"; got "package".` + "\n"},
		{"move", map[string]any{"address": "Shop.total"}, `move: to: required, as "to": "…". move takes address, to, via, base_sha, dir (also goal).` + "\n"},
		{"usages", map[string]any{}, `usages: address: required, as "address": "…" (` + addressDescription + `). usages takes address, transitive, max_hops, token_budget, fresh, dir (also goal).` + "\n"},
		{"read", map[string]any{"address": "Shop", "view": "all"}, `read: view: expected one of content, structure, headline, as "view": "content"; got "all".` + "\n"},
		{"query", map[string]any{}, `query: question: required, as "question": "…". query takes question, token_budget, fresh, dir (also goal).` + "\n"},
	} {
		if res := c.Tool(tc.name, tc.args); !res.IsError || res.Text != tc.want {
			t.Errorf("%s %v: %+v, want %q", tc.name, tc.args, res, tc.want)
		}
	}
	golden(t, "graph_answers.txt", answers.String())
}

func TestGraphCompleteOnlyWhenEveryFileIsExact(t *testing.T) {
	r := newRig(t)
	r.b.Graphs = fakeGraphs{fixtureGraph(t, true)}
	c, _ := r.client(t, "http", nil)
	res := c.Tool("usages", map[string]any{"address": "Shop.total", "dir": r.dir})
	if !strings.Contains(res.Text, "\nComplete: a type checker read every file") {
		t.Errorf("exact graph: %q", res.Text)
	}
	r2 := newRig(t)
	c2, _ := r2.client(t, "http", nil)
	if res := c2.Tool("usages", map[string]any{"address": "Shop.total", "dir": r2.dir}); strings.Contains(res.Text, "\nComplete:") {
		t.Errorf("syntactic graph claimed completeness: %q", res.Text)
	}
}

func TestRefactorPassesThrough(t *testing.T) {
	r := newRig(t)
	f := &fakeRefactor{}
	r.b.Refactor = f
	c, _ := r.client(t, "http", nil)
	res := c.Tool("rename", map[string]any{"goal": "rename total", "address": "Shop.total", "to": "sum", "also": "c1,c3", "dir": r.dir})
	if res.IsError || !strings.HasSuffix(res.Text, "The task is done.\n") {
		t.Fatalf("%+v", res)
	}
	// The compile proves a rename: tests run only when asked (or while uses matched by name remain).
	if got := f.reqs[0]; got.Op != "rename" || got.Also != "c1,c3" || got.Check || got.Goal != "rename total" || got.Dir != r.dir {
		t.Errorf("request %+v", got)
	}
	c.Tool("rename", map[string]any{"goal": "rename total", "address": "Shop.total", "to": "sum", "check": true, "dir": r.dir})
	if got := f.reqs[len(f.reqs)-1]; !got.Check {
		t.Errorf("check=true not passed: %+v", got)
	}
	// signature takes the new parameters as a list, each item whole (a type may hold commas).
	for _, tc := range []struct {
		params any
		want   []string
		bad    bool
	}{
		{[]any{"1", "alias: string[] <- [alias]", "opts?: { a?: Map<string, number> }"}, []string{"1", "alias: string[] <- [alias]", "opts?: { a?: Map<string, number> }"}, false},
		{[]any{}, []string{""}, false},
		{"a, b", nil, true},
		{[]any{1}, nil, true},
	} {
		n := len(f.reqs)
		res := c.Tool("signature", map[string]any{"address": "Shop.total", "params": tc.params, "dir": r.dir})
		if tc.bad {
			if !res.IsError || !strings.Contains(res.Text, "params is a list of strings") && !strings.HasPrefix(res.Text, "signature: params: expected a list of strings") {
				t.Errorf("signature params %v: %+v", tc.params, res)
			}
			continue
		}
		if res.IsError || len(f.reqs) != n+1 {
			t.Fatalf("signature params %v: %+v", tc.params, res)
		}
		if got := f.reqs[n]; got.Op != "signature" || !slices.Equal(got.Params, tc.want) || got.Check || got.Propagate != 0 || got.Address != "Shop.total" {
			t.Errorf("signature request %+v", got)
		}
	}
	// propagate: true is the direct callers, a number of 1 or more that many levels up, false or
	// absent none; a string, 0 or a negative is refused, saying what it takes (JK-KMJDM).
	for _, tc := range []struct {
		v    any
		want int
		bad  bool
	}{{true, 1, false}, {false, 0, false}, {2, 2, false}, {nil, 0, false}, {json.Number("3"), 3, false},
		{"true", 0, true}, {"2", 0, true}, {0, 0, true}, {-1, 0, true}, {1.5, 0, true}} {
		n := len(f.reqs)
		args := map[string]any{"address": "Shop.total", "params": []any{"..."}, "dir": r.dir}
		if tc.v != nil {
			args["propagate"] = tc.v
		}
		res := c.Tool("signature", args)
		if tc.bad {
			if !res.IsError || len(f.reqs) != n || !strings.Contains(res.Text, "propagate") || !strings.Contains(res.Text, "true, false or a") {
				t.Errorf("signature propagate %v: %+v, want a refusal saying what it takes", tc.v, res)
			}
			continue
		}
		if res.IsError || len(f.reqs) != n+1 {
			t.Fatalf("signature propagate %v: %+v", tc.v, res)
		}
		if got := f.reqs[n].Propagate; got != tc.want {
			t.Errorf("signature propagate %v: %d levels, want %d", tc.v, got, tc.want)
		}
	}
	// uncalled threads the callers nothing in the workspace calls unless it is false: not said is
	// true, the default.
	for _, tc := range []struct {
		v    any
		keep bool
	}{{true, false}, {false, true}, {nil, false}, {"false", true}} {
		n := len(f.reqs)
		args := map[string]any{"address": "Shop.total", "params": []any{"..."}, "propagate": true, "dir": r.dir}
		if tc.v != nil {
			args["uncalled"] = tc.v
		}
		if res := c.Tool("signature", args); res.IsError || len(f.reqs) != n+1 {
			t.Fatalf("signature uncalled %v: %+v", tc.v, res)
		}
		if got := f.reqs[n].KeepUncalled; got != tc.keep {
			t.Errorf("signature uncalled %v: KeepUncalled %v, want %v", tc.v, got, tc.keep)
		}
	}
	// delete has no engine in the fake: it is not served at all (D2).
	if res := c.Tool("delete", map[string]any{"address": "Shop.items"}); res.Err == nil || !strings.Contains(res.Err.Message, "unknown tool: delete") {
		t.Errorf("delete: %+v", res)
	}
}

// Every refactoring takes goal, on its card (rename) or quietly: an agent passes it by habit to
// every tool that edits, and a refusal of it costs a turn (signature refused it in 2 of 3 runs of
// the agent bench's r73-wp-sonnet, JK-8BDKN).
func TestRefactorsTakeGoal(t *testing.T) {
	r := newRig(t)
	f := &everyRecorded{}
	r.b.Refactor = f
	c, _ := r.client(t, "http", nil)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"rename", map[string]any{"address": "Shop.total", "to": "sum"}},
		{"signature", map[string]any{"address": "Shop.total", "params": []any{"..."}}},
		{"delete", map[string]any{"address": "Shop.items"}},
		{"move", map[string]any{"address": "Shop.total", "to": "Base"}},
		{"pull_up", map[string]any{"address": "Shop.total"}},
		{"extract_interface", map[string]any{"address": "Shop", "to": "Totals"}},
	} {
		tc.args["goal"], tc.args["dir"] = "tidy the shop", r.dir
		n := len(f.reqs)
		res := c.Tool(tc.tool, tc.args)
		if res.IsError || res.Err != nil || len(f.reqs) != n+1 {
			t.Errorf("%s with goal: %+v", tc.tool, res)
			continue
		}
		if got := f.reqs[n]; got.Goal != "tidy the shop" {
			t.Errorf("%s: goal not passed: %+v", tc.tool, got)
		}
	}
}

// The graph's reads take goal quietly, as the refactorings do: agents pass it by habit to the
// usages they call before a change (usages refused it on the agent bench, a turn spent). Nothing
// reads it; their cards do not grow.
func TestReadsTakeGoal(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"usages", map[string]any{"address": "Shop.total"}},
		{"find", map[string]any{"name": "Shop"}},
		{"read", map[string]any{"address": "Shop.total"}},
		{"query", map[string]any{"question": "who calls Shop.total"}},
	} {
		tc.args["goal"], tc.args["dir"] = "tidy the shop", r.dir
		res := c.Tool(tc.tool, tc.args)
		if res.Err != nil || strings.Contains(res.Text, "unknown argument") {
			t.Errorf("%s with goal: %+v", tc.tool, res)
		}
		if spec := New(r.b).Tool(tc.tool).Spec(); slices.ContainsFunc(spec.Input.Properties, func(p mcp.Prop) bool { return p.Name == "goal" }) {
			t.Errorf("%s: goal is on its card", tc.tool)
		}
	}
}

// The calls the skill names for a tool off the default list are made as written: each one the
// move answer and the code page write out, pasted with its placeholders, reaches its tool (no
// refusal of the call's form), and the move answer names rename, on the list, for a file and a
// type (an agent told only "move is an MCP tool: call(…)" moved the file by hand, JK-FHSZG).
func TestSkillCallsWorkPasted(t *testing.T) {
	r := newRig(t)
	f := &everyRecorded{}
	r.b.Refactor = f
	r.b.Signatures = func(string) bool { return true }
	c, _ := r.client(t, "http", nil)
	c.Tool("bind", map[string]any{"dir": r.dir})
	moved := c.Tool("skill", map[string]any{"topic": "move"}).Text
	for _, topic := range []string{"mv", "move file", "relocate"} {
		if got := c.Tool("skill", map[string]any{"topic": topic}).Text; got != moved {
			t.Errorf("topic %q: %q, want the move answer", topic, got)
		}
	}
	for _, want := range []string{`rename(address="file:<path>", to="<new path or package>")`, `rename(address="Type", to="pkg.Type")`,
		`call(tool="move", args={"address": "Type.member", "to": "Other"})`} {
		if !strings.Contains(moved, want) {
			t.Errorf("move answer lacks %s:\n%s", want, moved)
		}
	}
	code := c.Tool("skill", map[string]any{"topic": "code"}).Text
	pasted := regexp.MustCompile(`\b(rename|call|skill)\((?:tool="([a-z_]+)", args=\{([^}]*)\}|address="([^"]*)", to="([^"]*)")\)`)
	key := regexp.MustCompile(`"?([a-z_]+)"?:\s*("[^"]*"|[A-Za-z]+)`)
	calls := pasted.FindAllStringSubmatch(moved+code, -1)
	if len(calls) < 7 {
		t.Fatalf("%d calls in the move answer and the code page: %q", len(calls), calls)
	}
	for _, m := range calls {
		tool, args := m[2], map[string]any{}
		if m[1] == "rename" {
			tool, args["address"], args["to"] = "rename", m[4], m[5]
		}
		for _, kv := range key.FindAllStringSubmatch(m[3], -1) {
			args[kv[1]] = strings.Trim(kv[2], `"`)
		}
		n := len(f.reqs)
		var res mcptest.ToolResult
		switch m[1] {
		case "rename":
			res = c.Tool("rename", args)
		default:
			res = c.Tool(m[1], map[string]any{"tool": tool, "args": args})
		}
		if res.Err != nil || strings.Contains(res.Text, "unknown argument") || strings.Contains(res.Text, ": required") || strings.Contains(res.Text, "no tool") {
			t.Errorf("%s as pasted: %+v", m[0], res)
			continue
		}
		if t2 := New(r.b).Tool(tool); t2 != nil && !t2.Spec().ReadOnly && len(f.reqs) != n+1 {
			t.Errorf("%s as pasted did not reach %s: %+v", m[0], tool, res)
		}
	}
}

// everyRecorded is fakeRefactor serving every refactoring.
type everyRecorded struct{ fakeRefactor }

func (*everyRecorded) Available(string) bool { return true }

// --- project, config, toolchain, status ---

func TestProjectAndMachineTools(t *testing.T) {
	r := newRig(t)
	r.journal.add(Run{Dir: r.dir, Kind: "test", Status: "succeeded"})
	c, _ := r.client(t, "http", nil)
	res := c.Tool("bind", map[string]any{"dir": r.dir})
	if res.Text != "bound shop" || !strings.Contains(string(res.Structured), `"lastRun":{"id":"1"`) {
		t.Errorf("bind: %+v", res)
	}
	if res := c.Tool("project", nil); res.Text != "shop" || !strings.Contains(string(res.Structured), `"toolchains":["toolchain:lang:1.0"]`) {
		t.Errorf("project: %+v", res)
	}
	if res := c.Tool("workspace", map[string]any{"path": "web", "apply": true}); res.Text != "workspace applied" || !strings.Contains(string(res.Structured), `"hint":"deps(action=lock) relocks"`) {
		t.Errorf("workspace: %+v", res)
	}
	if res := c.Tool("workspace", map[string]any{"path": "web", "action": "rename"}); !res.IsError {
		t.Errorf("workspace bad action: %+v", res)
	}
	if res := c.Tool("config", nil); res.Text != "config" || !strings.Contains(string(res.Structured), `"nerd-font":false`) {
		t.Errorf("config get: %+v", res)
	}
	if res := c.Tool("config", map[string]any{"preset": "ci"}); res.Text != "config" {
		t.Errorf("get with preset must be a read: %+v", res)
	}
	if res := c.Tool("config", map[string]any{"action": "apply_preset"}); res.Text != "ci preset" {
		t.Errorf("preset: %+v", res)
	}
	if res := c.Tool("config", map[string]any{"action": "set", "key": "bogus", "value": "1"}); !res.IsError || !strings.Contains(res.Text, "unknown key bogus") {
		t.Errorf("config set bogus: %+v", res)
	}
	res = c.Tool("status", nil)
	if res.Text != "daemon 0.1.0-test pid 4242" || !strings.Contains(string(res.Structured), `"mcpLoadedConnections":1`) || !strings.Contains(string(res.Structured), `"jobs":[]`) {
		t.Errorf("status: %+v", res)
	}
	if res := c.Tool("toolchain", nil); res.IsError || res.Text != "toolchain list" {
		t.Errorf("toolchain list: %+v", res)
	}
	if res := c.Tool("toolchain", map[string]any{"action": "install", "kind": "ruby", "spec": "3"}); !res.IsError || !strings.Contains(res.Text, "unknown toolchain kind ruby; kinds here: jdk, node, go") {
		t.Errorf("toolchain kind: %+v", res)
	}
	if res := c.Tool("toolchain", map[string]any{"action": "install", "kind": "go"}); !res.IsError || res.Text != "install requires spec\n" {
		t.Errorf("toolchain spec: %+v", res)
	}
	if res := c.Tool("toolchain", map[string]any{"action": "uninstall", "kind": "go", "spec": "1.26"}); !res.IsError || !strings.Contains(res.Text, "confirm=true") {
		t.Errorf("toolchain uninstall without confirm: %+v", res)
	}
	// This client cannot be asked: confirm=true is its word.
	if res := c.Tool("toolchain", map[string]any{"action": "uninstall", "kind": "go", "spec": "1.26", "confirm": true}); res.IsError {
		t.Errorf("toolchain uninstall: %+v", res)
	}
	r.jobs.hold = true
	c.Tool("build", map[string]any{"wait": false})
	if res := c.Tool("cancel", map[string]any{"jid": 42}); res.Text != "cancelled 42\n" {
		t.Errorf("cancel: %+v", res)
	}
	if res := c.Tool("cancel", map[string]any{"jid": 42}); !res.IsError || res.Text != "jid 42 not cancelled: unknown or already finished jid\n" {
		t.Errorf("cancel again: %+v", res)
	}
	c.Tool("build", map[string]any{"wait": false})
	if res := c.Tool("cancel", map[string]any{"dir": r.dir}); res.Text != "cancelled 1 job(s)" {
		t.Errorf("cancel dir: %+v", res)
	}
	if res := c.Tool("cancel", nil); !res.IsError {
		t.Errorf("cancel nothing: %+v", res)
	}
}

func TestToolchainUninstallAsksTheHuman(t *testing.T) {
	init := map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{}}}
	uninstall := map[string]any{"action": "uninstall", "kind": "go", "spec": "1.26", "confirm": true, "dir": "/w"}
	t.Run("accepted", func(t *testing.T) {
		r := newRig(t)
		c, _ := r.client(t, "http", init)
		c.Answer = func(m mcptest.Message) (any, bool) {
			return map[string]any{"action": "accept", "content": map[string]any{"confirm": true}}, true
		}
		if res := c.Tool("toolchain", uninstall); res.IsError || res.Text != "toolchain uninstall" {
			t.Fatalf("%+v", res)
		}
		if calls := r.tools.calls(); len(calls) != 1 || !calls[0].Confirm {
			t.Errorf("calls %+v", calls)
		}
	})
	t.Run("declined", func(t *testing.T) {
		r := newRig(t)
		c, _ := r.client(t, "stdio", init)
		c.Answer = func(mcptest.Message) (any, bool) { return map[string]any{"action": "decline"}, true }
		res := c.Tool("toolchain", uninstall)
		if res.Text != "DECLINED Uninstall go 1.26?\nby host-form\nnothing changed\n" || len(r.tools.calls()) != 0 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("unanswered then decided elsewhere", func(t *testing.T) {
		r := newRig(t)
		r.b.Timing.Second = time.Millisecond // a wait of 240 ms
		c, _ := r.client(t, "http", init)
		res := c.Tool("toolchain", uninstall)
		if !strings.HasPrefix(res.Text, "NEEDS-YOU Uninstall go 1.26?\nthe user answers it: jk decide d") {
			t.Fatalf("%+v", res)
		}
		id := strings.TrimSuffix(strings.TrimPrefix(res.Text[strings.Index(res.Text, "build(decision="):], "build(decision="), ")\n")
		if !r.queue.Answer(id, true, "dashboard") {
			t.Fatalf("decision %q not open", id)
		}
		if res := c.Tool("build", map[string]any{"decision": id}); res.IsError || res.Text != "toolchain uninstall" {
			t.Fatalf("resume: %+v", res)
		}
		if calls := r.tools.calls(); len(calls) != 1 {
			t.Errorf("calls %+v", calls)
		}
		// Spent: the decision does not run twice.
		if res := c.Tool("build", map[string]any{"decision": id}); !strings.Contains(res.Text, "already") {
			t.Errorf("second resume: %+v", res)
		}
		if res := c.Tool("build", map[string]any{"decision": "dnope"}); !strings.HasPrefix(res.Text, "ASK-AGAIN decision dnope is gone") {
			t.Errorf("unknown decision: %+v", res)
		}
	})
}

// publish is a dry run unless upload=true (as the old tool), and build never starts one.
func TestPublishIsADryRunUnlessUpload(t *testing.T) {
	both(t, func(t *testing.T, tr string) {
		r := newRig(t)
		c, _ := r.client(t, tr, nil)
		if res := c.Tool("publish", map[string]any{"goal": "ship", "dir": r.dir}); res.IsError {
			t.Fatalf("publish: %+v", res)
		}
		if spec := r.jobs.last(); spec.Kind != "publish" || spec.Publish == nil || spec.Publish.Upload {
			t.Errorf("publish without upload: %+v, want a dry run", spec)
		}
		if res := c.Tool("publish", map[string]any{"goal": "ship", "dir": r.dir, "upload": true, "skip_tests": true}); res.IsError {
			t.Fatalf("publish upload: %+v", res)
		}
		if spec := r.jobs.last(); spec.Publish == nil || !spec.Publish.Upload || !spec.SkipTests {
			t.Errorf("publish upload=true skip_tests=true: %+v", spec)
		}
		if res := c.Tool("publish", map[string]any{"goal": "ship", "dir": r.dir, "repository": "x"}); !res.IsError {
			t.Errorf("publish took an unknown argument: %+v", res)
		}
	})
}

// --- deps ---

func TestDepsTools(t *testing.T) {
	both(t, func(t *testing.T, tr string) {
		r := newRig(t)
		c, _ := r.client(t, tr, nil)
		// An edit names what it declared, then relocks through a lock job and answers its verdict.
		res := c.Tool("deps", map[string]any{"goal": "g", "packages": []any{"maven:g:a"}, "dir": r.dir})
		if res.IsError || !strings.HasPrefix(res.Text, "added maven:g:a 1.0\nOK lock ") || r.jobs.last().Kind != "lock" {
			t.Fatalf("deps add: %+v", res)
		}
		// The name goes to the pack as the agent spelled it: no ecosystem is required.
		if e := r.deps.edits[0]; e.Action != "add" || e.Packages[0] != "maven:g:a" {
			t.Errorf("edit %+v", e)
		}
		if res := c.Tool("deps", map[string]any{"packages": []any{"commons-lang3"}}); res.IsError || r.deps.edits[1].Packages[0] != "commons-lang3" {
			t.Errorf("a bare name: %+v %+v", res, r.deps.edits)
		}
		n := len(r.jobs.all())
		if res := c.Tool("deps", map[string]any{"packages": []any{"g:a"}, "preview": true}); res.Text != "added maven:g:a 1.0\npreview\n" || len(r.jobs.all()) != n {
			t.Errorf("preview, no relock: %+v", res)
		}
		if res := c.Tool("deps", map[string]any{"action": "pin", "packages": []any{"g:a"}}); !res.IsError || !strings.Contains(res.Text, "name@version") {
			t.Errorf("pin without a version: %+v", res)
		}
		if res := c.Tool("deps", map[string]any{"action": "bump", "packages": []any{"m"}}); !res.IsError {
			t.Errorf("bad action: %+v", res)
		}
		r.deps.res = DepsResult{Notes: []string{"unchanged"}}
		if res := c.Tool("deps", map[string]any{"packages": []any{"g:a"}}); res.Text != "unchanged\n" || len(r.jobs.all()) != n {
			t.Errorf("nothing changed, no relock: %+v", res)
		}
		r.deps.res = DepsResult{Error: "maven:g:a: no repository serves it"}
		if res := c.Tool("deps", map[string]any{"packages": []any{"maven:g:a"}}); !res.IsError || res.Text != "maven:g:a: no repository serves it\n" {
			t.Errorf("refusal: %+v", res)
		}
		// action=lock runs the lock job and waits as build does.
		if res := c.Tool("deps", map[string]any{"action": "lock", "goal": "relock"}); !strings.HasPrefix(res.Text, "OK lock ") || r.jobs.last().Kind != "lock" {
			t.Errorf("lock: %+v", res)
		}
		if res := c.Tool("deps", map[string]any{"action": "lock", "packages": []any{"x"}}); !res.IsError || !strings.Contains(res.Text, "does not take packages") {
			t.Errorf("lock with packages: %+v", res)
		}
		// why is capped at five lines, as the earlier server's.
		if res := c.Tool("why", map[string]any{"package": "org.slf4j:slf4j-api"}); res.Text != "org.slf4j:slf4j-api 2.0.13\n  picked by jk.toml\n  a\n  b\n+2 more\n" {
			t.Errorf("why: %q", res.Text)
		}
		if res := c.Tool("why", nil); !res.IsError {
			t.Errorf("why without package: %+v", res)
		}
		if res := c.Tool("outdated", nil); res.Text != "outdated 1" {
			t.Errorf("outdated: %+v", res)
		}
		// update previews by default; apply relocks moving what it rewrote and what was named.
		r.deps.plan = DepsUpdatePlan{Notes: []string{"app: g:a = \"1.1\""}, Moved: []string{"maven:g:a"}}
		n = len(r.jobs.all())
		if res := c.Tool("update", map[string]any{"goal": "g"}); res.Text != "app: g:a = \"1.1\"\npreview\n" || !r.deps.updates[0].Preview || len(r.jobs.all()) != n {
			t.Errorf("update preview: %+v", res)
		}
		res = c.Tool("update", map[string]any{"goal": "g", "apply": true, "deps": []any{"g:b"}, "major": true})
		if u := r.deps.updates[1]; u.Preview || !u.Major || !slices.Equal(u.Packages, []string{"g:b"}) {
			t.Errorf("update apply: %+v", u)
		}
		if j := r.jobs.last(); j.Kind != "lock" || !j.Freshen || !slices.Equal(j.Update, []string{"g:b", "maven:g:a"}) || !strings.Contains(res.Text, "OK lock ") {
			t.Errorf("update relock %+v: %+v", j, res)
		}
		if res := c.Tool("graph", nil); res.Text != "app:\n  g:a 1.0 [main]\n" {
			t.Errorf("graph: %q", res.Text)
		}
		if res := c.Tool("graph", map[string]any{"transitive": true}); !strings.Contains(res.Text, "    g:b 2.0") {
			t.Errorf("graph transitive: %q", res.Text)
		}
	})
}

func TestSlowestAndFlakyActions(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	if res := c.Tool("slowest", map[string]any{"dir": r.dir}); res.Text != "slowest 2" || !strings.Contains(string(res.Structured), "ShopTest#buys") {
		t.Errorf("slowest: %+v", res)
	}
	if res := c.Tool("slowest", map[string]any{"steps": true}); res.Text != "slowest 1" {
		t.Errorf("slowest steps: %+v", res)
	}
	// A journal that quarantines nothing lists only what it answers.
	set := New(Backends{Journal: listOnly{r.journal}})
	card := string(mcp.MustMarshal(set.Tool("flaky").Spec().Card(false)))
	if strings.Contains(card, "release") || strings.Contains(card, "issue") || !strings.Contains(card, "list | show") {
		t.Errorf("flaky card advertises quarantine it does not serve: %s", card)
	}
}

type listOnly struct{ *fakeJournal }

func (listOnly) FlakyActions() []string { return []string{"list", "show"} }

// --- skill, run, resources, prompts, pinning, missing backends ---

// A host lets the model call only what tools/list returned, and no host lets the model send
// extended: skill(tool=X) is X's card and skill(tool=X, args={…}) calls X on the same session, so
// every tool is reachable in-band (Gortex's capabilities idea, without list promotion).
func TestSkillReachesOffListTools(t *testing.T) {
	both(t, func(t *testing.T, transport string) {
		r := newRig(t)
		r.journal.add(Run{Dir: r.dir, Kind: "test", Status: "succeeded", Job: 77})
		c, _ := r.client(t, transport, nil)
		listed := string(c.Request("tools/list", nil).Raw)
		if strings.Contains(listed, `"name":"history"`) || !strings.Contains(listed, `"name":"skill"`) {
			t.Fatalf("default list: %s", listed)
		}
		card := c.Tool("skill", map[string]any{"tool": "history"})
		if card.IsError || !strings.HasPrefix(card.Text, "Card of `history`; skill(tool=\"history\", args={}) runs it") ||
			!strings.Contains(card.Text, `"name":"history"`) || !strings.Contains(card.Text, `"inputSchema":{"type":"object"`) {
			t.Errorf("card: %+v", card)
		}
		// A listed tool's card is the one the host shows already: one line, no card again.
		if res := c.Tool("skill", map[string]any{"tool": "build"}); res.Text != "`build` is on your tool list: call it directly; its card there is all of it.\n" {
			t.Errorf("a listed tool's card: %q", res.Text)
		}
		// The call binds an unbound session by its dir, as a direct call would.
		via := c.Tool("skill", map[string]any{"tool": "history", "args": map[string]any{"dir": r.dir, "limit": 1}})
		if via.IsError || !strings.Contains(string(via.Msg.Result), `"jid":77`) {
			t.Fatalf("history through skill: %+v", via)
		}
		direct := c.Tool("history", map[string]any{"limit": 1})
		if string(direct.Msg.Result) != string(via.Msg.Result) {
			t.Errorf("through skill %s, direct %s", via.Msg.Result, direct.Msg.Result)
		}
		m := c.Request("resources/read", map[string]any{"uri": "jk://session"})
		// The resource's text is JSON inside the JSON reply: the dir is escaped twice.
		if !strings.Contains(string(m.Raw), jsonEscape(jsonEscape(r.dir))) {
			t.Errorf("the delegated call did not bind the session: %s", m.Raw)
		}
		// A tool that writes: its card names call, skill runs nothing, call runs it.
		if res := c.Tool("skill", map[string]any{"tool": "cancel"}); !strings.HasPrefix(res.Text, "Card of `cancel`; call(tool=\"cancel\", args={}) runs it") {
			t.Errorf("a writing tool's card: %.120q", res.Text)
		}
		if res := c.Tool("skill", map[string]any{"tool": "cancel", "args": map[string]any{"jid": 77}}); res.IsError || !strings.Contains(res.Text, "Nothing ran.") {
			t.Errorf("skill ran a tool that writes: %+v", res)
		}
		if res := c.Tool("call", map[string]any{"tool": "history", "args": map[string]any{"limit": 1}}); res.IsError || string(res.Msg.Result) != string(direct.Msg.Result) {
			t.Errorf("call history: %+v", res)
		}
		if res := c.Tool("call", map[string]any{"tool": "skill"}); !res.IsError {
			t.Errorf("call of skill: %+v", res)
		}
		// Models often send an object argument as JSON text.
		if res := c.Tool("skill", map[string]any{"tool": "history", "args": `{"limit": 1}`}); string(res.Msg.Result) != string(direct.Msg.Result) {
			t.Errorf("args as text: %+v", res)
		}
		if res := c.Tool("skill", map[string]any{"tool": "history", "args": []any{1}}); !res.IsError || !strings.HasPrefix(res.Text, `skill: args: expected an object, as "args": {…}; got [1].`) {
			t.Errorf("args not an object: %+v", res)
		}
		if res := c.Tool("skill", map[string]any{"tool": "nope"}); !res.IsError || !strings.Contains(res.Text, "no tool nope; tools: skill, call, status, cancel") {
			t.Errorf("unknown tool: %+v", res)
		}
		// A refused argument of the tool reached is the model's to correct, as on a direct call.
		if res := c.Tool("call", map[string]any{"tool": "pull-up", "args": map[string]any{}}); !res.IsError {
			t.Errorf("pull_up without address: %+v", res)
		}
	})
}

func TestSkill(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	if res := c.Tool("skill", nil); !strings.HasPrefix(res.Text, "---\nname: jk\n") {
		t.Errorf("core: %.80q", res.Text)
	}
	if res := c.Tool("skill", map[string]any{"topic": "code"}); !strings.HasPrefix(res.Text, "# Code") {
		t.Errorf("code: %.80q", res.Text)
	}
	for _, topic := range []string{"rename", "extract interface", "pull-up", "extract"} {
		if res := c.Tool("skill", map[string]any{"topic": topic}); !strings.Contains(res.Text, "Its page, topic code:\n\n# Code") {
			t.Errorf("topic %q: %.120q", topic, res.Text)
		}
	}
	if res := c.Tool("skill", map[string]any{"topic": "history"}); !strings.HasPrefix(res.Text, "`history` is an MCP tool, not a topic: skill(tool=\"history\", args={}) runs it.") {
		t.Errorf("tool topic: %.120q", res.Text)
	}
	if res := c.Tool("skill", map[string]any{"topic": "cooking"}); res.Text != "No skill topic `cooking`. Topics: code, dependencies, tests, workspaces, lockfile, daemon; no topic gives the core.\n" || res.IsError {
		t.Errorf("unknown topic: %+v", res)
	}
	if res := c.Tool("skill", map[string]any{"topic": "daemon"}); !strings.HasPrefix(res.Text, "# Daemon") {
		t.Errorf("alias: %.80q", res.Text)
	}
}

// The skill's ceilings, with their headroom: SKILL.md and code are paid when an agent reads
// them; a topic page ([mcptest.SkillTopic], which the agents package also holds packs' pages to).
var (
	skillCore = mcptest.Ceiling{Limit: 2_816, Headroom: 128}
	// code: raised from 2,000 to 2,112 for the signature row (the page went 1,961 -> 2,080 bytes),
	// and to 2,140 for the 31 bytes that say rename moves a file: (2,077 -> 2,108), which agents on
	// the bench's t8 never found and moved files by hand (JK-R4V5D). Raised to 2,212 on 2026-12-17
	// (2,107 -> 2,180 bytes): each tool off the default list is written as the call that runs it
	// (call(tool=…, args=…), skill for read and find) in place of a footnote sending the agent to
	// its card, and the rename row says a type moves to pkg.T; an agent sent to a card for move
	// moved by hand on the agent bench (r73-lad-sonnet, go020-move, JK-FHSZG). Raised to 2,251 on
	// 2026-12-19 by 39 bytes (2,180 -> 2,219): the signature row says to change parameters before
	// editing the body, then use the new one; on the agent bench (tks-r1) all five Java agents
	// edited the body first and were refused, a workspace that does not build having no exact
	// facts, two turns every run (JK-KMJDM).
	codeTopic = mcptest.Ceiling{Limit: 2_251, Headroom: 32}
)

// The earlier system's ceilings (JkSkillTest): SKILL.md at most 2,816 bytes with a one-line
// description, each topic at most 1,664; LF only. A pack's part counts with the page it joins.
func TestSkillPagesBudgetsAndPacks(t *testing.T) {
	sk := WithPackPages(DefaultSkills{}, []PackPage{
		{Pack: "lang", Topic: "dependencies", Text: "## Lang\n\nNames are `g:a`.\n"},
		{Pack: "lang", Topic: "layout", Text: "# Layout\n"},
	})
	skillCore.Check(t, "SKILL.md", len(sk.Core()))
	if strings.Contains(sk.Core(), "\r") {
		t.Errorf("SKILL.md holds a CR")
	}
	if !slices.Equal(sk.Topics(), []string{"code", "dependencies", "tests", "workspaces", "lockfile", "daemon", "layout"}) {
		t.Errorf("topics %v", sk.Topics())
	}
	for _, name := range sk.Topics() {
		text, ok := sk.Topic(name)
		// code was 1,993 bytes before these pages moved to files: the five refactorings' rows.
		// It is held there; served without the refactoring tools it is 1,208.
		ceiling, own := map[string]mcptest.Ceiling{"code": codeTopic}[name]
		if !own {
			ceiling = mcptest.SkillTopic
		}
		ceiling.Check(t, "topic "+name, len(text))
		if !ok || strings.Contains(text, "\r") {
			t.Errorf("topic %s: %v, or it holds a CR", name, ok)
		}
		if low := strings.ToLower(text); name != "layout" && name != "dependencies" && (strings.Contains(low, "java") || strings.Contains(low, "maven")) {
			t.Errorf("neutral topic %s names a language", name)
		}
	}
	if d, _ := sk.Topic("deps"); !strings.Contains(d, "# Dependencies") || !strings.HasSuffix(d, "## Lang\n\nNames are `g:a`.\n") {
		t.Errorf("an appended part: %q", d)
	}
	// A page names only tools the set serves.
	set := New(Backends{Skills: sk})
	core := set.served(sk.Core())
	if strings.Contains(core, "rename(") || strings.Contains(core, "why(") || !strings.Contains(core, "usages(") {
		t.Errorf("core names unserved tools:\n%s", core)
	}
	code, _ := sk.Topic("code")
	if c := set.served(code); strings.Contains(c, "rename") || strings.Contains(c, "delete(") || !strings.Contains(c, "usages(address=X)") {
		t.Errorf("code page names unserved tools:\n%s", c)
	}
	if all := New(everyBackend()); all.served(code) != code {
		t.Error("a set serving every tool must keep every line")
	}
}

func TestRunTool(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"kind": "test"}, "run: kind: unknown argument; run starts the app; builds and tests are build(kind=…). run takes action, dir, port, args, request, lines, log (also timeout_s, goal).\n"},
		{map[string]any{"action": "start", "verbose": true}, "run: verbose: unknown argument. run takes action, dir, port, args, request, lines, log (also timeout_s, goal).\n"},
		{map[string]any{}, `run: action: required, as "action": "start". run takes action, dir, port, args, request, lines, log (also timeout_s, goal).` + "\n"},
		{map[string]any{"action": "restart"}, `run: action: expected one of start, logs, stop, as "action": "start"; got "restart".` + "\n"},
	} {
		if res := c.Tool("run", tc.args); !res.IsError || res.Text != tc.want {
			t.Errorf("run %v: %+v", tc.args, res)
		}
	}
	res := c.Tool("run", map[string]any{"action": "start", "dir": r.dir, "port": 8080, "goal": "habit"})
	if res.IsError || !strings.HasPrefix(res.Text, "READY app shop") || r.apps.reqs[0].Port != 8080 || r.apps.reqs[0].Lines != 60 {
		t.Errorf("start: %+v %+v", res, r.apps.reqs)
	}
}

func TestResourcesAndPrompts(t *testing.T) {
	r := newRig(t)
	r.journal.add(Run{Dir: r.dir, Kind: "test", Status: "failed", Job: 9})
	c, _ := r.client(t, "http", nil)
	read := func(uri string) string {
		m := c.Request("resources/read", map[string]any{"uri": uri})
		if m.Error != nil {
			return "error: " + m.Error.Message
		}
		var res struct {
			Contents []struct{ Text string } `json:"contents"`
		}
		_ = json.Unmarshal(m.Result, &res)
		return res.Contents[0].Text
	}
	if got := read("jk://project"); got != `{"error":"bind first"}` {
		t.Errorf("unbound project: %s", got)
	}
	c.Tool("bind", map[string]any{"dir": r.dir})
	if got := read("jk://runs/latest/results"); !strings.HasPrefix(got, "FAIL test ") {
		t.Errorf("results: %s", got)
	}
	if got := read("jk://runs/latest"); !strings.Contains(got, `"jid":9`) {
		t.Errorf("latest: %s", got)
	}
	if got := read("jk://skill/code"); !strings.HasPrefix(got, "# Code") {
		t.Errorf("skill topic: %.40s", got)
	}
	if got := read("jk://skill/nope"); got != "error: unknown skill topic: nope" {
		t.Errorf("unknown topic: %s", got)
	}
	if got := read("jk://session"); !strings.Contains(got, `"boundDir":"`+jsonEscape(r.dir)+`"`) {
		t.Errorf("session: %s", got)
	}
	if got := read("jk://config"); got != `{"nerd-font":false}` {
		t.Errorf("config: %s", got)
	}
	m := c.Request("prompts/list", nil)
	if !strings.Contains(string(m.Raw), `"setup-ci","description":"config apply_preset=ci (config: off the default tool list; skill(tool=…) is its card and says how to run it)"`) {
		t.Errorf("prompts: %s", m.Raw)
	}
	if m := c.Request("prompts/get", map[string]any{"name": "learn-jumpkick"}); !strings.Contains(string(m.Raw), "skill then follow that playbook") {
		t.Errorf("prompt: %s", m.Raw)
	}
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return strings.Trim(string(b), `"`)
}

func TestPinnedSessionBuildsThere(t *testing.T) {
	r := newRig(t)
	s := r.server(t)
	c, h := mcptest.NewHTTP(t, s)
	h.Project = r.dir
	c.Initialize(nil)
	if list := string(c.Request("tools/list", nil).Raw); strings.Contains(list, `"dir"`) {
		t.Errorf("pinned list carries dir")
	}
	if res := c.Tool("build", nil); !strings.HasPrefix(res.Text, "OK test ") || r.jobs.last().Dir != r.dir {
		t.Errorf("pinned build: %+v dir %s", res, r.jobs.last().Dir)
	}
}

func TestMissingBackendsSaySo(t *testing.T) {
	s, err := mcp.NewServer(mcp.Options{Catalog: New(Backends{}), Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := mcptest.NewHTTP(t, s)
	c.Initialize(nil)
	for name, args := range map[string]map[string]any{
		"build":       {"dir": "/w"},
		"diagnostics": {},
		"usages":      {"address": "X", "dir": "/w"},
		"toolchain":   {},
	} {
		if res := c.Tool(name, args); !res.IsError || !strings.Contains(res.Text, "not available in this jk daemon") {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if res := c.Tool("status", nil); res.IsError || !strings.Contains(string(res.Structured), `"jobs":[]`) {
		t.Errorf("status without a daemon: %+v", res)
	}
	// With no dependency or app backend, deps and run are not served at all.
	for name, args := range map[string]map[string]any{"deps": {"packages": []any{"go:m"}, "dir": "/w"}, "run": {"action": "start", "dir": "/w"}} {
		if res := c.Tool(name, args); res.Err == nil || !strings.Contains(res.Err.Message, "unknown tool") {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

func TestDecisionQueueExpires(t *testing.T) {
	now := time.Unix(100, 0)
	q := NewDecisionQueue(DecisionOptions{TTL: time.Minute, Now: func() time.Time { return now }})
	d := q.open("k", "Q?", "yes", "s", "/p", "toolchain", map[string]any{"a": 1})
	if again := q.open("k", "Q?", "yes", "s", "/p", "toolchain", map[string]any{"a": 1}); again.ID != d.ID {
		t.Error("the same call asks once")
	}
	now = now.Add(2 * time.Minute)
	if got, _ := q.Get(d.ID); got.State != DecisionExpired {
		t.Errorf("state %s", got.State)
	}
	if q.Answer(d.ID, true, "cli") {
		t.Error("an expired decision cannot be answered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if got := q.await(ctx, d.ID); got.State != DecisionExpired {
		t.Errorf("await %s", got.State)
	}
}

func TestGraphAnswersAreCutToTheBudget(t *testing.T) {
	v := fixtureGraph(t, false)
	many := frag("a/Many.x", graph.Syntactic, "code")
	for i := range 300 {
		sym := fmt.Sprintf("lang . . . a/Many#caller%03d().", i)
		many.Decls = append(many.Decls, graph.Decl{Symbol: sym, Kind: graph.KindMethod, Name: fmt.Sprintf("caller%03d", i), Span: graph.SpanOn(i+1, 1, 5)})
		many.Mentions = append(many.Mentions, graph.Mention{From: sym, Kind: graph.MentionMember, Text: "a.Shop#run", Span: graph.SpanOn(i+1, 7, 10)})
	}
	r := newRig(t)
	r.b.Graphs = fakeGraphs{GraphView{Graph: mergeGraph(t, many), Root: v.Root}}
	c, _ := r.client(t, "http", nil)
	res := c.Tool("usages", map[string]any{"address": "Base.run", "dir": r.dir, "token_budget": 100})
	// Cut, it names every file with its count of sites, and the call that gives all of it.
	if !strings.HasPrefix(res.Text, "[!] CUT to the ~100-token budget: every file is listed; left out: ") ||
		!strings.Contains(res.Text, `All of it, ~3381 tokens: usages(address="Base.run", token_budget=3381)`) ||
		!strings.Contains(res.Text, "\n  a/Cart.x  1 site") || !strings.Contains(res.Text, "\n  a/Many.x  300 sites") || len(res.Text) > 900 {
		t.Errorf("cut: %d bytes\n%s", len(res.Text), res.Text)
	}
	// A larger ask than the ceiling is clamped, never refused.
	res = c.Tool("usages", map[string]any{"address": "Base.run", "token_budget": 10_000_000})
	if strings.HasPrefix(res.Text, "[!] CUT") || !strings.Contains(res.Text, "caller299") {
		t.Errorf("full answer: %.200q", res.Text)
	}
	golden(t, "usages_cut.txt", c.Tool("usages", map[string]any{"address": "Base.run", "token_budget": 100}).Text+"\n")
}

// mergeGraph links the fixture's fragments again with extra ones.
func mergeGraph(t *testing.T, extra ...*graph.Fragment) *graph.Graph {
	t.Helper()
	base := fixtureFragments()
	l := graph.NewLinker("merged")
	for _, f := range append(base, extra...) {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return l.Graph()
}

func TestLoopAnswersGolden(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	var b strings.Builder
	rec := func(name string, args map[string]any) {
		res := c.Tool(name, args)
		a, _ := json.Marshal(args)
		text := strings.ReplaceAll(res.Text, filepath.Base(r.dir), "<dir>")
		fmt.Fprintf(&b, "== %s %s (isError %v)\n%s", name, a, res.IsError, text)
		if res.Structured != nil {
			var pretty bytes.Buffer
			_ = json.Indent(&pretty, res.Structured, "", "  ")
			fmt.Fprintf(&b, "\n%s", strings.ReplaceAll(pretty.String(), jsonEscape(r.dir), "<dir>"))
		}
		b.WriteString("\n")
	}
	c.Tool("bind", map[string]any{"dir": r.dir})
	rec("build", map[string]any{"goal": "make it pass"})
	r.jobs.status = "failed"
	rec("build", map[string]any{"kind": "build"})
	r.jobs.hold = true
	rec("build", map[string]any{"kind": "check", "wait": false})
	rec("build", map[string]any{"kind": "check", "timeout_s": 1})
	rec("build", map[string]any{"kind": "update"})
	rec("diagnostics", nil)
	r.jobs.hold, r.jobs.status = false, "succeeded"
	rec("deps", map[string]any{"goal": "add logging", "packages": []any{"maven:g:a"}})
	rec("deps", map[string]any{"packages": []any{"g:a"}})
	rec("history", map[string]any{"limit": 1})
	rec("skill", map[string]any{"topic": "move"})
	golden(t, "loop_answers.txt", b.String())
}

func TestToolchainUninstallByLink(t *testing.T) {
	init := map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{"url": map[string]any{}}}}
	uninstall := map[string]any{"action": "uninstall", "kind": "go", "spec": "1.26", "confirm": true, "dir": "/w"}
	newLinkRig := func(t *testing.T) *rig {
		r := newRig(t)
		r.queue = NewDecisionQueue(DecisionOptions{Link: func(id string) string { return "http://127.0.0.1:1/decide/" + id }})
		r.b.Decisions = r.queue
		return r
	}
	t.Run("answered in the dashboard", func(t *testing.T) {
		r := newLinkRig(t)
		c, _ := r.client(t, "http", init)
		c.Answer = func(m mcptest.Message) (any, bool) {
			id, _ := m.Params["elicitationId"].(string)
			if m.Params["mode"] != "url" || !strings.HasSuffix(m.Params["url"].(string), "/decide/"+id) {
				t.Errorf("request %s", m.Raw)
			}
			go func() {
				time.Sleep(10 * time.Millisecond)
				r.queue.Answer(id, true, "dashboard")
			}()
			return map[string]any{"action": "accept"}, true
		}
		if res := c.Tool("toolchain", uninstall); res.IsError || res.Text != "toolchain uninstall" {
			t.Fatalf("%+v", res)
		}
		n := c.NextNote(t, "notifications/elicitation/complete", hungAfter)
		if !strings.HasPrefix(fmt.Sprint(n.Params["elicitationId"]), "d") {
			t.Errorf("complete: %s", n.Raw)
		}
	})
	t.Run("a call that cannot carry the question", func(t *testing.T) {
		r := newLinkRig(t)
		_, h := r.client(t, "http", init)
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call",
			"params": map[string]any{"name": "toolchain", "arguments": uninstall}})
		status, _, text := h.Post(string(body), map[string]string{mcp.SessionHeader: h.Session(), "Accept": "application/json"})
		if status != 200 || !strings.Contains(text, `"code":-32042`) || !strings.Contains(text, `"mode":"url"`) || !strings.Contains(text, "/decide/d") {
			t.Fatalf("%d %s", status, text)
		}
		if len(r.tools.calls()) != 0 {
			t.Error("uninstalled without an answer")
		}
	})
}

// A file's usages lead with what the last edit of it left under an old name, as `jk code usages
// file:` and the earlier server's usages(address="file:…") do: the verdict's +N more call lands
// on them.
func TestFileUsagesLeadWithStaleAnchors(t *testing.T) {
	r := newRig(t)
	v := fixtureGraph(t, false)
	var asked []string
	v.Stale = func(file string) string {
		asked = append(asked, file)
		return "Your edit changed these names; these places still use the old one:\n  env:TOKEN, now API_TOKEN: deploy.sh:4"
	}
	r.b.Graphs = fakeGraphs{v}
	c, _ := r.client(t, "http", nil)
	res := c.Tool("usages", map[string]any{"address": "file:a/Cart.x:7", "dir": r.dir})
	if !strings.HasPrefix(res.Text, "Your edit changed these names; these places still use the old one:\n  env:TOKEN, now API_TOKEN: deploy.sh:4\n") {
		t.Errorf("file usages: %q", res.Text)
	}
	if !slices.Equal(asked, []string{"a/Cart.x"}) {
		t.Errorf("asked for %v", asked)
	}
	if res := c.Tool("usages", map[string]any{"address": "Shop.total"}); strings.Contains(res.Text, "API_TOKEN") {
		t.Errorf("a symbol's usages carry a file's stale lines: %q", res.Text)
	}
}

// skill(tool=X) answers one line only for a tool on the list this client was given: the tools it
// chose (Jk-Tools, `jk mcp --tools`), else the default; a tool not on it gets its card.
func TestSkillCardByTheClientsList(t *testing.T) {
	for _, tc := range []struct {
		name, tools, tool string
		card              bool
	}{
		{"default list, a listed tool: one line", "", "build", false},
		{"default list, an unlisted tool: its card", "", "history", true},
		{"the client chose build and code: rename's card", "build,code", "rename", true},
		{"the client chose build and code: build in one line", "build,code", "build", false},
		{"the client chose history: one line for it", "history,skill", "history", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			_, h := mcptest.NewHTTP(t, r.server(t))
			headers := map[string]string{"Accept": "application/json"}
			if tc.tools != "" {
				headers[mcp.ToolsHeader] = tc.tools
			}
			_, hdr, body := h.Post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, headers)
			headers[mcp.SessionHeader] = hdr.Get(mcp.SessionHeader)
			_, _, body = h.Post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"skill","arguments":{"tool":"`+tc.tool+`"}}}`, headers)
			if got := strings.Contains(body, `inputSchema`); got != tc.card {
				t.Errorf("card %v, want %v: %s", got, tc.card, body)
			}
			if !tc.card && !strings.Contains(body, "is on your tool list") {
				t.Errorf("not the one line: %s", body)
			}
		})
	}
}
