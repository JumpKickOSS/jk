package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/callform"
)

// bashCall is Claude Code's pre-tool input for a shell command, in session (none when "").
func bashCall(cmd, session string) []byte {
	b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": "/w", "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]string{"command": cmd}})
	return b
}

// grepCall is Claude Code's pre-tool input for its Grep tool.
func grepCall(pattern string, ignoreCase bool, session string) []byte {
	in := map[string]any{"pattern": pattern}
	if ignoreCase {
		in["-i"] = true
	}
	b, _ := json.Marshal(map[string]any{"session_id": session, "cwd": "/w", "hook_event_name": "PreToolUse", "tool_name": "Grep", "tool_input": in})
	return b
}

// nudgedNames is the names a reply nudges, read from the calls it names.
func nudgedNames(t *testing.T, reply string) []string {
	t.Helper()
	if reply == "" {
		return nil
	}
	var r struct {
		Out struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(reply), &r); err != nil || r.Out.Event != "PreToolUse" || r.Out.Context == "" {
		t.Fatalf("not a nudge: %s", reply)
	}
	var names []string
	for _, part := range strings.Split(r.Out.Context, `usages(address="`)[1:] {
		names = append(names, part[:strings.IndexByte(part, '"')])
	}
	return names
}

// declaredIn is a Declared that knows names.
func declaredIn(names ...string) func(string, []string) (map[string]bool, bool) {
	return func(_ string, asked []string) (map[string]bool, bool) {
		out := map[string]bool{}
		for _, n := range asked {
			out[n] = slices.Contains(names, n)
		}
		return out, true
	}
}

// The Grep and Bash calls Claude Sonnet made in the agent bench's Woodpecker tasks (mp-wp6-sonnet,
// the jk-full arm: 21 runs, 169 calls), each read alone: every call the hook before this rule set
// nudged (old: the name it nudged), every Grep call and every shell search for an alternation,
// with the names the hook nudges now. The workspace declares what the replay over the real graph
// found declared: the parts of the names nudged.
func TestHookRecordedCalls(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "hookcalls.json"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []struct {
		ID, Tool, Input, Old, Class string
		IgnoreCase                  bool `json:"ignore_case"`
		Want                        []string
	}
	if err := json.Unmarshal(b, &calls); err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, c := range calls {
		for _, n := range c.Want {
			declared = append(declared, strings.Split(n, ".")...)
		}
	}
	o := HookOptions{Declared: declaredIn(declared...)}
	classes := map[string]int{}
	for _, c := range calls {
		t.Run(c.ID, func(t *testing.T) {
			in := bashCall(c.Input, "")
			if c.Tool == "Grep" {
				in = grepCall(c.Input, c.IgnoreCase, "")
			}
			if got := nudgedNames(t, Decide(in, o)); !slices.Equal(got, c.Want) {
				t.Errorf("%s (%s, the old hook nudged %q): nudged %q, want %q\n%s", c.ID, c.Class, c.Old, got, c.Want, c.Input)
			}
		})
		if c.Old != "" {
			classes[c.Class]++
		}
	}
	// The old hook's 32 nudges: 7 file names or exclusions, 4 edits, 6 library names (Sync is
	// xorm's here), 15 searches of the workspace's own symbols.
	if want := map[string]int{"file name or exclusion": 7, "edit": 4, "library": 6, "symbol": 15}; !maps(classes, want) {
		t.Errorf("the recorded nudges by class: %v, want %v", classes, want)
	}
}

func maps(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// The rule set, case by case: what a search is, what a symbol is, and what is not a search.
func TestHookSymbolRules(t *testing.T) {
	o := HookOptions{Deny: []string{"mk", "mkw"}}
	for _, tc := range []struct {
		name, cmd string
		want      []string
	}{
		{"plain", "grep -rn deleteStoredLogs .", []string{"deleteStoredLogs"}},
		{"qualified", "grep -rn 'Ledger.post' src", []string{"Ledger.post"}},
		{"word boundary and call", `git grep -n "\bLedgerService\("`, []string{"LedgerService"}},
		{"member dot", `grep -rn "\.IsAdmin(" .`, []string{"IsAdmin"}},
		{"escaped dot", `grep -rn "Admins\.IsAdmin" .`, []string{"Admins.IsAdmin"}},
		{"option values skipped", "grep -A 3 -m1 --include '*.go' --exclude=x.go postEntry .", []string{"postEntry"}},
		{"rg glob value", "rg -g '!*_test.go' -t go postEntry", []string{"postEntry"}},
		{"after --", "grep -rn -- postEntry .", []string{"postEntry"}},
		{"ERE alternation", `grep -rnE "LogFind|LogAppend" .`, []string{"LogFind", "LogAppend"}},
		{"BRE alternation", `grep -rn "LogFind\|LogAppend" .`, []string{"LogFind", "LogAppend"}},
		{"-e patterns", "grep -rn -e LogFind -e LogAppend .", []string{"LogFind", "LogAppend"}},
		{"grouped alternation", `grep -rnE "\.(LogFind|LogAppend)\(" .`, []string{"LogFind", "LogAppend"}},
		{"alternation with non-code names", "rg 'oauth_host|OAuthHost'", []string{"OAuthHost"}},
		{"at most four", "rg 'AaB|BbC|CcD|DdE|EeF'", []string{"AaB", "BbC", "CcD", "DdE"}},
		{"in a substitution", `cat $(grep -rl postEntry .)`, []string{"postEntry"}},
		{"after xargs", "find . -name '*.go' | xargs grep -n postEntry", []string{"postEntry"}},
		{"each command its own search", "grep -n postEntry a; rg LedgerService", []string{"postEntry", "LedgerService"}},
		{"stderr to null", "grep -rn postEntry . 2>/dev/null | head", []string{"postEntry"}},

		{"text", "grep -rn 'some text' .", nil},
		{"lowercase word", "rg TODO", nil},
		{"a regex", `grep -rn "Admins\b.*=" .`, nil},
		{"one alternative is text", `rg "permissions\.Admins|Admins\b.*=|AdminEnv"`, nil},
		{"spellings of a word", "rg 'Enabled|enabled'", nil},
		{"ignoring case", "grep -rni postEntry .", nil},
		{"inline flags", "rg '(?i)postEntry'", nil},
		{"a file name", "grep -rn flags.go .", nil},
		{"a file name's tail", "grep _test.go list.txt", nil},
		{"a path", "grep -rn server/api/repo.go .", nil},
		{"an exclusion", `grep -rn "some text" . | grep -v "_test.go"`, nil},
		{"an inverted pattern", "grep -v postEntry list.txt", nil},
		{"a later filter", `grep -rn "some text" . | grep postEntry`, nil},
		{"a file of patterns", "grep -f names.txt -rn .", nil},

		{"sed -i", "sed -i 's/postEntry/post/' a.go; grep -n postEntry a.go", nil},
		{"sed cluster", "sed -Ei 's/a/b/' a.go && grep -n postEntry a.go", nil},
		{"perl -pi", "perl -pi -e 's/a/b/' a.go; grep -n postEntry a.go", nil},
		{"formatter -w", "gofmt -w a.go; grep -n postEntry a.go", nil},
		{"--write", "prettier --write a.ts; rg postEntry", nil},
		{"redirect into a file", "grep -rn postEntry . > hits.txt", nil},
		{"script writes", "python3 - <<'E'\np='a.go'\ns=open(p).read()\nopen(p,'w').write(s.replace('postEntry','post'))\nE\ngrep -n postEntry a.go", nil},
		{"inline script writes", `python3 -c "open('a','w').write('x')"; grep -n postEntry a.go`, nil},
		{"here-document into a file", "cat > fix.py <<'E'\nprint(1)\nE\ngrep -n postEntry a.go", nil},
		{"shell script edits", "bash <<'E'\nsed -i 's/a/b/' a.go\nE\ngrep -n postEntry a.go", nil},
		{"moves a file", "mv a.go b.go; grep -n postEntry b.go", nil},
		{"git changes the tree", "git checkout -- a.go; grep -n postEntry a.go", nil},
		{"find deletes", "find . -name '*.orig' -delete; grep -n postEntry a.go", nil},
		{"build", "go build ./... 2>&1 | grep postEntry", nil},
		{"test", "npm test; grep -rn postEntry src", nil},
		{"make", "make && grep -rn postEntry src", nil},

		{"a here-document's lines are data", "cat <<'E'\ngrep postEntry\nE", nil},
		{"find's options are not edits", "find . -iname '*.go' -print | xargs grep -n postEntry", []string{"postEntry"}},
		{"cat of a file named test", "cat test; grep -n postEntry a.go", []string{"postEntry"}},
		{"sed -n reads", "sed -n 1,20p a.go; grep -n postEntry a.go", []string{"postEntry"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nudgedNames(t, Decide(bashCall(tc.cmd, ""), o)); !slices.Equal(got, tc.want) {
				t.Errorf("%q: nudged %q, want %q", tc.cmd, got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		pattern    string
		ignoreCase bool
		want       []string
	}{
		{"Ledger.post", false, []string{"Ledger.post"}},
		{"LogFind|LogAppend|LogDelete|StepFinished", false, []string{"LogFind", "LogAppend", "LogDelete", "StepFinished"}},
		{"postEntry", true, nil},
		{"error:", false, nil},
		{"_test.go", false, nil},
	} {
		if got := nudgedNames(t, Decide(grepCall(tc.pattern, tc.ignoreCase, ""), o)); !slices.Equal(got, tc.want) {
			t.Errorf("Grep %q (-i %v): nudged %q, want %q", tc.pattern, tc.ignoreCase, got, tc.want)
		}
	}
}

// Denials are as before, edits or not, and every other tool passes.
func TestHookDenies(t *testing.T) {
	o := HookOptions{Deny: []string{"mk", "mkw"}}
	for _, cmd := range []string{"mk test", "cd x && mk -q build", "FOO=1 ./mkw build", "/usr/bin/mk", "true; mk", "sed -i s/a/b/ x; mk build", "(cd x && mk)", `C:\tools\mk.exe build`} {
		if r := Decide(bashCall(cmd, ""), o); !strings.Contains(r, `"permissionDecision":"deny"`) || !strings.HasPrefix(r, `{"hookSpecificOutput":{"hookEventName":"PreToolUse",`) {
			t.Errorf("%q: %s", cmd, r)
		}
	}
	for _, cmd := range []string{"jk test", "ls -la", "echo mk", "cat <<'E'\nmk build\nE"} {
		if r := Decide(bashCall(cmd, ""), o); r != "" {
			t.Errorf("%q let through: %s", cmd, r)
		}
	}
	for _, in := range []string{"", "not json", `{"tool_name":"Read","tool_input":{"file_path":"x"}}`} {
		if r := Decide([]byte(in), o); r != "" {
			t.Errorf("%q: %s", in, r)
		}
	}
}

// A name is nudged once per agent session; a call with no session, or a hook with no state
// directory, is nudged each time; a session's first record clears the records of sessions long
// idle.
func TestHookSession(t *testing.T) {
	dir := t.TempDir()
	o := HookOptions{State: dir}
	stale := filepath.Join(dir, "0123456789abcdef")
	if err := os.WriteFile(stale, []byte("Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-2 * sessionKeep)
	if err := os.Chtimes(stale, long, long); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		in   []byte
		want []string
	}{
		{grepCall("deleteStoredLogs", false, "s1"), []string{"deleteStoredLogs"}},
		{bashCall("grep -rn deleteStoredLogs .", "s1"), nil},
		{bashCall("grep -rn deleteStoredLogs --include=*.go .", "s1"), nil},
		{grepCall("deleteStoredLogs|LogFind", false, "s1"), []string{"LogFind"}},
		{grepCall("deleteStoredLogs", false, "s2"), []string{"deleteStoredLogs"}},
		{grepCall("deleteStoredLogs", false, ""), []string{"deleteStoredLogs"}},
		{grepCall("deleteStoredLogs", false, ""), []string{"deleteStoredLogs"}},
	}
	for i, s := range steps {
		if got := nudgedNames(t, Decide(s.in, o)); !slices.Equal(got, s.want) {
			t.Errorf("step %d: nudged %q, want %q", i, got, s.want)
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a long idle session's record was kept: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("records %v, want one per session", entries)
	}
	if got := nudgedNames(t, Decide(grepCall("deleteStoredLogs", false, "s1"), HookOptions{})); len(got) != 1 {
		t.Errorf("no state directory: nudged %q", got)
	}
}

// Names the workspace does not declare are a library's: not nudged. Where nothing is known (no
// graph state, no cwd in the input), every symbol is.
func TestHookDeclared(t *testing.T) {
	o := HookOptions{Declared: declaredIn("deleteStoredLogs", "Admins", "IsAdmin", "New")}
	for _, tc := range []struct {
		in   []byte
		o    HookOptions
		want []string
	}{
		{grepCall("deleteStoredLogs|ContextWithFallback", false, ""), o, []string{"deleteStoredLogs"}},
		{grepCall("ContextWithFallback", false, ""), o, nil},
		{grepCall("Admins.IsAdmin", false, ""), o, []string{"Admins.IsAdmin"}},
		{bashCall(`grep -rn "gin.New()" .`, ""), o, nil},
		{grepCall("ContextWithFallback", false, ""), HookOptions{Declared: func(string, []string) (map[string]bool, bool) { return nil, false }}, []string{"ContextWithFallback"}},
		{[]byte(`{"tool_name":"Grep","tool_input":{"pattern":"ContextWithFallback"}}`), o, []string{"ContextWithFallback"}},
	} {
		if got := nudgedNames(t, Decide(tc.in, tc.o)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: nudged %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The nudge is one line naming the call to copy, in MCP's form, with the address filled in.
func TestHookNudgeText(t *testing.T) {
	one := nudge([]string{"deleteStoredLogs"})
	if want := "jk: " + callform.MCP.Usages("deleteStoredLogs") + " lists every use the compiler binds, in one call."; one != want {
		t.Errorf("one name: %q, want %q", one, want)
	}
	four := nudge([]string{"LogFind", "LogAppend", "LogDelete", "StepFinished"})
	for _, s := range []string{one, four} {
		if strings.Contains(s, "\n") {
			t.Errorf("not one line: %q", s)
		}
	}
	t.Logf("nudge bytes: one name %d, four names %d", len(one), len(four))
}

// Copilot CLI's reply has no place for a nudge: its searches pass unremarked.
func TestHookCopilotTakesNoNudge(t *testing.T) {
	o := HookOptions{Host: Copilot, State: t.TempDir()}
	if r := Decide([]byte(`{"toolName":"bash","toolArgs":{"command":"grep -rn postEntry ."}}`), o); r != "" {
		t.Errorf("copilot nudged: %s", r)
	}
}
