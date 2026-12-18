package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// The code tool answers each verb with the faced tool's text, byte for byte, and refuses what
// its card does not take, then what the verb's tool does not.
func TestCodeToolFacesTheGraphTools(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "http", nil)
	tests := []struct {
		name string
		verb string
		args map[string]any
	}{
		{"usages", "usages", map[string]any{"address": "Shop.total", "dir": r.dir}},
		{"usages under a budget, the call a cut answer names", "usages", map[string]any{"address": "Shop.total", "dir": r.dir, "token_budget": 5000}},
		{"an anchor's usages", "usages", map[string]any{"address": "env:TOKEN", "dir": r.dir}},
		{"find", "find", map[string]any{"name": "Shop*", "dir": r.dir}},
		{"read", "read", map[string]any{"address": "Shop", "dir": r.dir}},
		{"rename with no engine behind it", "rename", map[string]any{"address": "Shop.total", "to": "sum", "dir": r.dir}},
		{"signature with no engine behind it", "signature", map[string]any{"address": "Shop.total", "params": []any{"b", "a"}, "dir": r.dir}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := c.Tool(tc.verb, tc.args)
			args := map[string]any{"verb": tc.verb}
			for k, v := range tc.args {
				args[k] = v
			}
			got := c.Tool("code", args)
			if got.Text != want.Text || got.IsError != want.IsError || want.Text == "" {
				t.Errorf("code(verb=%s):\n%q (error %v)\nwant %s's:\n%q (error %v)", tc.verb, got.Text, got.IsError, tc.verb, want.Text, want.IsError)
			}
		})
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"verb": "delete", "address": "Shop"}, `code: verb: expected one of usages, find, read, rename, signature`},
		// A file moves by rename: the verbs agents ask it by answer with that call, built from theirs.
		{map[string]any{"verb": "move", "address": "src/util/DateUtils.ts", "to": "src/util/date/DateUtils.ts"},
			"code: verb: no verb move; a file moves, its imports fixed, by rename: " +
				`code(verb="rename", address="file:src/util/DateUtils.ts", to="src/util/date/DateUtils.ts").` + "\n"},
		{map[string]any{"verb": "mv", "address": "file:a.go"}, `code: verb: no verb mv; a file moves, its imports fixed, by rename: code(verb="rename", address="file:a.go", to="<new path or package>").`},
		{map[string]any{"verb": "move", "address": "DateUtils"}, `code(verb="rename", address="file:<path>", to="<new path or package>")`},
		{map[string]any{"address": "Shop"}, `code: verb: required`},
		{map[string]any{"verb": "usages", "address": "Shop", "transitive": true}, "code: transitive: unknown argument. code takes verb, address, name, to, also, params, dir (also token_budget)."},
		{map[string]any{"verb": "find", "name": "Shop*", "to": "x"}, "code: to: not an argument of verb find; code with verb find takes name, dir, token_budget.\n"},
		{map[string]any{"verb": "usages", "address": "Shop", "params": []any{"a"}, "to": "x"}, "code: params, to: not an argument of verb usages; code with verb usages takes address, dir, token_budget.\n"},
		{map[string]any{"verb": "rename", "address": "Shop", "name": "x"}, "code: name: not an argument of verb rename; code with verb rename takes address, to, also, dir.\n"},
	} {
		if res := c.Tool("code", tc.args); !res.IsError || !strings.Contains(res.Text, tc.want) {
			t.Errorf("code(%v): %+v, want %q", tc.args, res, tc.want)
		}
	}
}

// The code card lists the verbs this daemon serves: no refactoring backend, no rename or
// signature, and none of their arguments.
func TestCodeCardFollowsTheBackends(t *testing.T) {
	for _, tc := range []struct {
		refac Refactor
		verbs []string
	}{
		{NoRefactor{}, []string{"usages", "find", "read"}},
		{everyRefactor{}, []string{"usages", "find", "read", "rename", "signature"}},
	} {
		card := mcp.MustMarshal(New(Backends{Refactor: tc.refac}).Tool("code").Spec().Card(true))
		var c struct {
			InputSchema struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"inputSchema"`
		}
		if err := json.Unmarshal(card, &c); err != nil {
			t.Fatal(err)
		}
		if got := c.InputSchema.Properties["verb"].Enum; !slices.Equal(got, tc.verbs) {
			t.Errorf("verbs %v, want %v", got, tc.verbs)
		}
		_, to := c.InputSchema.Properties["to"]
		_, params := c.InputSchema.Properties["params"]
		if want := len(tc.verbs) == 5; to != want || params != want {
			t.Errorf("verbs %v: to %v, params %v", tc.verbs, to, params)
		}
	}
}

// codeListing is the tools/list a client naming build and code gets (`jk mcp --tools
// build,code`, the agent bench's jk-mcp-min arm), paid on every turn.
var codeListing = mcptest.Ceiling{Limit: 2_000, Headroom: 40}

// A client that names its tools gets those, in its order; the code tool is on no other list.
func TestToolsHeader(t *testing.T) {
	r := newRig(t)
	s := r.server(t)
	for _, pinned := range []bool{false, true} {
		codeListing.Check(t, "tools/list of build and code", len(s.ListingOf([]string{"build", "code"}, false, pinned)))
		for _, extended := range []bool{false, true} {
			if strings.Contains(string(s.Listing(extended, pinned)), `"name":"code"`) {
				t.Errorf("the code tool is on the catalog's list (extended %v, pinned %v)", extended, pinned)
			}
		}
	}
	c, h := mcptest.NewHTTP(t, s)
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	status, hdr, body := h.Post(init, map[string]string{mcp.ToolsHeader: "code, build", "Accept": "application/json"})
	if status != 200 || strings.Contains(body, `"instructions"`) {
		t.Fatalf("initialize with %s: %d %s", mcp.ToolsHeader, status, body)
	}
	session := hdr.Get(mcp.SessionHeader)
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
	_, _, body = h.Post(list, map[string]string{mcp.ToolsHeader: "code, build", mcp.SessionHeader: session, "Accept": "application/json"})
	var reply struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	var names []string
	for _, tl := range reply.Result.Tools {
		names = append(names, tl.Name)
	}
	if !slices.Equal(names, []string{"code", "build"}) {
		t.Errorf("tools/list named %v", names)
	}
	// No initialize sends instructions: AGENTS.md's section and the cards say what an agent needs.
	if m := c.Initialize(nil); strings.Contains(string(m.Raw), `"instructions"`) || !strings.Contains(string(m.Raw), `"serverInfo"`) {
		t.Errorf("initialize without %s: %s", mcp.ToolsHeader, m.Raw)
	}
	for _, tc := range []struct{ bad, says string }{
		{"build,zzq", "no tool zzq; tools: "},
		{"bulid,code", "no tool bulid (did you mean build?); tools: "},
		{"build,build", "build is named twice"},
	} {
		if status, _, body := h.Post(init, map[string]string{mcp.ToolsHeader: tc.bad}); status != 400 ||
			!strings.Contains(body, mcp.ToolsHeader) || !strings.Contains(body, tc.says) {
			t.Errorf("%s: %s: %d %s, want %q", mcp.ToolsHeader, tc.bad, status, body, tc.says)
		}
	}
	if status, _, body := h.Post(init, map[string]string{mcp.CallsHeader: "shell"}); status != 400 || !strings.Contains(body, mcp.CallsHeader) {
		t.Errorf("%s: shell: %d %s", mcp.CallsHeader, status, body)
	}
}

// listingRefactor answers a rename that left two uses: a string and a mention in prose.
type listingRefactor struct{ NoRefactor }

func (listingRefactor) Available(op string) bool { return op == "rename" }
func (listingRefactor) Refactor(context.Context, RefactorRequest) (RefactorResult, error) {
	return RefactorResult{Text: "Renamed Shop.total to sum.\nLeft as written: 1 mention in a comment or doc (c2: README.md:12).", Listed: []RefactorListed{
		{ID: "c1", Path: "a/Shop.x", Line: 3, Col: 9, Where: "string", Grade: "inferred", Text: `say("Shop.total")`},
		{ID: "c2", Path: "README.md", Line: 12, Col: 1, Where: "comment", Grade: "inferred", Text: "Shop.total adds it up"},
	}}, nil
}

// A rename's every candidate reaches the command line's record (-O jsonl), the prose the text
// gives one line included, with the line each read; an agent's MCP answer is the text alone (a
// host shown structuredContent in place of the text loses the answer).
func TestRefactorRecordCarriesEveryCandidate(t *testing.T) {
	r := newRig(t)
	r.b.Refactor = listingRefactor{}
	_, h := mcptest.NewHTTP(t, r.server(t))
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"rename","arguments":{"address":"Shop.total","to":"sum","dir":` + strconv.Quote(r.dir) + `}}}`
	for _, cli := range []bool{true, false} {
		headers := map[string]string{"Accept": "application/json"}
		if cli {
			headers[mcp.CallsHeader] = "cli"
		}
		status, hdr, body := h.Post(init, headers)
		if status != 200 {
			t.Fatalf("initialize: %d %s", status, body)
		}
		headers[mcp.SessionHeader] = hdr.Get(mcp.SessionHeader)
		_, _, body = h.Post(call, headers)
		var reply struct {
			Result struct {
				Structured *struct {
					Text       string           `json:"text"`
					Candidates []RefactorListed `json:"candidates"`
				} `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(body), &reply); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		st := reply.Result.Structured
		if !cli {
			if st != nil {
				t.Errorf("an agent's answer carries structuredContent: %s", body)
			}
			continue
		}
		if st == nil || len(st.Candidates) != 2 || !strings.HasPrefix(st.Text, "Renamed Shop.total to sum.") ||
			st.Candidates[1] != (RefactorListed{ID: "c2", Path: "README.md", Line: 12, Col: 1, Where: "comment", Grade: "inferred", Text: "Shop.total adds it up"}) {
			t.Errorf("the command line's record: %s", body)
		}
	}
}
