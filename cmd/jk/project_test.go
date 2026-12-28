package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// The requests that are no job (project/*, deps/*, ide/model) carry the caller's environment: jkd starts the pack's host with it (the
// toolchain it names, the release site the pack is fetched from).
func TestRequestsCarryTheEnvironment(t *testing.T) {
	src := filepath.Join(t.TempDir(), "pom.xml")
	if err := os.WriteFile(src, []byte("<project/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	for method, argv := range map[string][]string{
		"project/new":       {"new", "demo"},
		"project/templates": {"template", "list"},
		"project/lint":      {"template", "lint"},
		"project/import":    {"import", src},
		"project/export":    {"export", "maven"},
		"deps/outdated":     {"outdated"},
		"deps/edit":         {"add", "x"},
		"deps/sync":         {"sync"},
		"ide/model":         {"ide"},
	} {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{}
		h.c.environ = func() []string { return []string{"JK_RELEASES_URL=http://mirror.test"} }
		h.run(argv...)
		var p struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(h.d.asked[method], &p); err != nil || p.Env["JK_RELEASES_URL"] != "http://mirror.test" {
			t.Errorf("%s: params %s (%v), stderr %q", method, h.d.asked[method], err, h.err.String())
		}
	}
	for _, argv := range [][]string{{"deps"}, {"why", "x"}} { // the harness answers these two itself
		h := newHarness(t, nil)
		h.c.environ = func() []string { return []string{"JK_RELEASES_URL=http://mirror.test"} }
		h.run(argv...)
		if len(h.d.deps) != 1 || h.d.deps[0].Env["JK_RELEASES_URL"] != "http://mirror.test" {
			t.Errorf("%v: params %+v, stderr %q", argv, h.d.deps, h.err.String())
		}
	}
}

// Every dependency is called current only when every registry answered; jk update asks for the
// packages it was named, and stops before an edit over an error.
func TestOutdatedOverARegistryThatDidNotAnswer(t *testing.T) {
	const newest = "every dependency is at its newest version"
	silent := func(s protocol.Severity) protocol.DepsResult {
		return protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "."}},
			Diagnostics: []protocol.Diagnostic{{Severity: s, Code: "fake:unanswered", Message: "registry corp could not be asked"}}}
	}
	for _, c := range []struct {
		name   string
		r      protocol.DepsResult
		newest bool
		code   int
	}{
		{"all answered", protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "."}}}, true, 0},
		{"another warning", protocol.DepsResult{Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityWarning, Code: "core:lock", Message: "a lock"}}}, true, 0},
		{"another copy answered", silent(protocol.SeverityWarning), false, 0},
		{"none answered", silent(protocol.SeverityError), false, 1},
	} {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{"deps/outdated": c.r}
		code := h.run("outdated")
		if code != c.code || strings.Contains(h.out.String(), newest) != c.newest {
			t.Errorf("%s: exit %d, stdout %q", c.name, code, h.out.String())
		}
		if len(c.r.Diagnostics) > 0 && !strings.Contains(h.out.String()+h.err.String(), c.r.Diagnostics[0].Message) {
			t.Errorf("%s: not said: %q", c.name, h.err.String())
		}
	}
	h := newHarness(t, nil)
	h.d.answers = map[string]any{"deps/outdated": silent(protocol.SeverityError)}
	code := h.run("update", "one")
	var p protocol.DepsParams
	if err := json.Unmarshal(h.d.asked["deps/outdated"], &p); err != nil || !slices.Equal(p.Packages, []string{"one"}) {
		t.Errorf("jk update one asked %+v (%v)", p, err)
	}
	if code != 1 || h.d.asked["deps/edit"] != nil {
		t.Errorf("jk update over it: exit %d, edit %s", code, h.d.asked["deps/edit"])
	}
	if said := h.out.String() + h.err.String(); strings.Contains(said, "name the packages") {
		t.Errorf("the hint to one who named them: %s", said)
	}
	h = newHarness(t, nil)
	h.d.answers = map[string]any{"deps/outdated": silent(protocol.SeverityError)}
	h.run("update")
	if said := h.out.String() + h.err.String(); strings.Count(said, "note:") != 1 || !strings.Contains(said, "name the packages to update") {
		t.Errorf("jk update's one hint: %s", said)
	}
}

// jk update moves the members it was asked for, wherever it runs, and has what each edit says it
// reaches relocked beside them; jk add's job has its directory's scope.
func TestUpdateRelocksWhatItsEditsReach(t *testing.T) {
	for _, c := range []struct {
		args    []string
		members []string
	}{
		{[]string{"update"}, nil},
		{[]string{"update", "-m", "lib"}, []string{"lib"}},
		{[]string{"add", "-m", "lib", "one@2"}, nil},
	} {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{
			"deps/outdated": protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "lib", Updates: []protocol.DepUpdate{
				{Package: "x:one", Current: "1", Selector: "1", Latest: "2", Compatible: "2", Direct: true}}}}},
			"deps/edit": protocol.DepsEditResult{Edits: []protocol.FileEdit{{File: "/w/lib/jk.toml"}}, Declared: []string{"one 2"}, Relock: []string{"lib", "app"}},
		}
		var got *protocol.BuildRequest
		h.d.submit = func(_ context.Context, _ *rpc.Request, p protocol.SubmitParams) (any, error) {
			got = p.Build
			return protocol.JobOutcome{Status: protocol.JobSucceeded}, nil
		}
		h.run(c.args...)
		if got == nil || !slices.Equal(got.Members, c.members) || !slices.Equal(got.LockMembers, []string{"lib", "app"}) {
			t.Errorf("jk %v: the lock job is %+v: %s", c.args, got, h.err.String())
		}
	}
}

// A package a member has at two versions is told of twice, each line with what it is resolved for; one
// it has once is told of by its name alone.
func TestOutdatedTellsTwoVersionsApart(t *testing.T) {
	h := newHarness(t, nil)
	h.d.answers = map[string]any{"deps/outdated": protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "app", Updates: []protocol.DepUpdate{
		{Package: "x:one", Current: "1", Latest: "3", Scope: "main"},
		{Package: "x:one", Current: "2", Latest: "3", Scope: "processor"},
		{Package: "x:two", Current: "1", Latest: "2", Scope: "main"},
	}}}}}
	h.run("outdated")
	for _, want := range []string{"app: x:one [main] 1 -> 3\n", "app: x:one [processor] 2 -> 3\n", "app: x:two 1 -> 2\n"} {
		if !strings.Contains(h.out.String(), want) {
			t.Errorf("no %q in\n%s", want, h.out.String())
		}
	}
}

// The members jk update moves are one edit, and one that fails has no lock job after it.
func TestUpdateIsOneEdit(t *testing.T) {
	one := []protocol.DepUpdate{{Package: "x:one", Current: "1", Selector: "1", Latest: "2", Compatible: "2", Direct: true}}
	h := newHarness(t, nil)
	h.d.answers = map[string]any{
		"deps/outdated": protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "app", Updates: one}, {Member: "lib", Updates: one}}},
		"deps/edit":     protocol.DepsEditResult{Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "x:edit", Message: "no table to write"}}},
	}
	h.d.submit = func(context.Context, *rpc.Request, protocol.SubmitParams) (any, error) {
		t.Error("a lock job after an edit that failed")
		return protocol.JobOutcome{Status: protocol.JobSucceeded}, nil
	}
	code := h.run("update")
	var asked protocol.DepsEditParams
	if err := json.Unmarshal(h.d.asked["deps/edit"], &asked); err != nil || len(asked.Members) != 2 {
		t.Errorf("asked %s: %v", h.d.asked["deps/edit"], err)
	}
	if said := h.out.String() + h.err.String(); code != 1 || !strings.Contains(said, "no table to write") {
		t.Errorf("exit %d: %s", code, said)
	}
}

// What jk update reports moved, and has the lock move by name, is what the edits changed: a pin at
// its version already, as a shared one another member's edit moved is, is neither. A line two
// members' edits share is said once.
func TestUpdateMovesWhatItsEditsChanged(t *testing.T) {
	for _, c := range []struct {
		name string
		edit protocol.DepsEditResult
		want []string
	}{
		{"moved", protocol.DepsEditResult{Edits: []protocol.FileEdit{{File: "/w/jk.toml"}}, Declared: []string{"one = 2, shared"}, Changed: []string{"x:one"}}, []string{"one", "x:one"}},
		{"nothing changed", protocol.DepsEditResult{}, []string{"one"}},
	} {
		h := newHarness(t, nil)
		one := []protocol.DepUpdate{{Package: "x:one", Current: "1", Selector: "1", Latest: "2", Compatible: "2", Direct: true}}
		h.d.answers = map[string]any{
			"deps/outdated": protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "app", Updates: one}, {Member: "lib", Updates: one}}},
			"deps/edit":     c.edit,
		}
		var got *protocol.BuildRequest
		h.d.submit = func(_ context.Context, _ *rpc.Request, p protocol.SubmitParams) (any, error) {
			got = p.Build
			return protocol.JobOutcome{Status: protocol.JobSucceeded}, nil
		}
		h.run("update", "one")
		if got == nil || !slices.Equal(got.Update, c.want) {
			t.Errorf("%s: the lock job is %+v, want it to move %v: %s", c.name, got, c.want, h.err.String())
		}
		if n := strings.Count(h.out.String(), "one = 2, shared"); n != len(c.edit.Declared) {
			t.Errorf("%s: said %d times: %s", c.name, n, h.out.String())
		}
	}
}
