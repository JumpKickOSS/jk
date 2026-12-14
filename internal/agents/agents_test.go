package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp/mcptest"
)

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func javaLike() Pack {
	return Pack{Name: "lang", Section: "- Lang: settings under `[lang]`; never run `mk`.", Deny: []string{"mk", "mkw"}}
}

// sectionCeiling is the section's budget, with its headroom: the section is in an agent's context
// on every request. The earlier system's 1,600, lowered when the diagnostics row left (1,531 to
// 1,463 bytes with every shipped pack). Raised by 88 bytes, the signature line (shown only where
// the tool changes the workspace's functions), on the owner's coordinator's word (1,463 to 1,551).
var sectionCeiling = mcptest.Ceiling{Limit: 1_624, Headroom: 64}

// The earlier system's budget: the section is read on every session start.
func TestSectionBudgetAndContent(t *testing.T) {
	for _, caps := range []Caps{{}, {Deps: true}, {Deps: true, Rename: true}, {Deps: true, Rename: true, Signature: true}} {
		s := Section(caps, []Pack{javaLike()})
		// The signature tool is named only where it changes the workspace's functions, as one
		// line an agent runs in one request (through call, which reaches off-list tools).
		if strings.Contains(s, "signature") != caps.Signature || caps.Signature && !strings.Contains(s, "- "+SignatureLine+"\n") {
			t.Errorf("%+v: the signature line:\n%s", caps, s)
		}
		sectionCeiling.Check(t, fmt.Sprintf("%+v: section", caps), len(s))
		for _, want := range []string{"jk skill", "jk code usages", "| To | MCP | CLI |", "`build()`", "`usages`", "never run `mk`"} {
			if !strings.Contains(s, want) {
				t.Errorf("%+v: section lacks %q", caps, want)
			}
		}
		if strings.Contains(s, "rename") != caps.Rename {
			t.Errorf("%+v: the section names a tool it does not serve:\n%s", caps, s)
		}
		// Editing dependencies, packaging and publishing are a harness's: its lines say them, in
		// its projects only (docs/roadmap.md, "Two products, one engine").
		for _, word := range []string{"`deps`", "jk add", "install", "publish"} {
			if strings.Contains(Section(caps, nil), word) {
				t.Errorf("%+v: the neutral section names %s", caps, word)
			}
		}
		// The core names no language: nothing but a pack's line may.
		if core := Section(caps, nil); strings.Contains(strings.ToLower(core), "java") || strings.Contains(core, "Maven") {
			t.Errorf("the neutral section names a language:\n%s", core)
		}
	}
}

func TestGuideSync(t *testing.T) {
	sec := "## JumpKick\n\nbody\n"
	blk := Begin + "\n## JumpKick\n\nbody\n" + End + "\n"
	for _, tc := range []struct {
		name, before, after string
		change              Change
	}{
		{"created", "", "# AGENTS.md\n\n" + blk, Created},
		{"below the title", "# Mine\n\nrules\n", "# Mine\n\n" + blk + "\nrules\n", Inserted},
		{"title only", "# Mine\n", "# Mine\n\n" + blk, Inserted},
		{"at the top", "rules\n", blk + "\nrules\n", Inserted},
		{"replaced", "# T\n\n" + Begin + "\nold\n" + End + "\n\nrules\n", "# T\n\n" + blk + "\nrules\n", Updated},
		{"unchanged", "# T\n\n" + blk, "# T\n\n" + blk, Unchanged},
		{"CRLF kept", "# T\r\n\r\n" + Begin + "\r\nold\r\n" + End + "\r\nrules\r\n", "# T\r\n\r\n" + strings.ReplaceAll(blk, "\n", "\r\n") + "rules\r\n", Updated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.before != "" {
				write(t, root, GuideFile, tc.before)
			}
			c, err := SyncGuide(root, sec)
			if err != nil || c != tc.change {
				t.Fatalf("change %v %v, want %v", c, err, tc.change)
			}
			if got := read(t, root, GuideFile); got != tc.after {
				t.Errorf("got\n%q\nwant\n%q", got, tc.after)
			}
		})
	}
	for _, bad := range []string{End + "\n", Begin + "\n", Begin + "\n" + End + "\n" + Begin + "\n" + End + "\n", End + "\n" + Begin + "\n"} {
		root := t.TempDir()
		write(t, root, GuideFile, bad)
		if _, err := SyncGuide(root, sec); err == nil {
			t.Errorf("malformed markers %q accepted", bad)
		}
		if c, err := RefreshGuide(root, sec); c != Unchanged || err != nil {
			t.Errorf("refresh of malformed markers: %v %v", c, err)
		}
	}
}

func TestGuideRefreshAndRemove(t *testing.T) {
	root := t.TempDir()
	if c, _ := RefreshGuide(root, "x\n"); c != Unchanged {
		t.Errorf("refresh with no AGENTS.md: %v", c)
	}
	write(t, root, GuideFile, "# Mine\n\nrules\n")
	if c, _ := RefreshGuide(root, "x\n"); c != Unchanged || read(t, root, GuideFile) != "# Mine\n\nrules\n" {
		t.Errorf("refresh wrote a section the project never asked for: %v", c)
	}
	if _, err := SyncGuide(root, "x\n"); err != nil {
		t.Fatal(err)
	}
	if c, _ := RefreshGuide(root, "y\n"); c != Updated || !strings.Contains(read(t, root, GuideFile), "\ny\n") {
		t.Errorf("refresh: %v", c)
	}
	if c, _ := RemoveGuide(root); c != Removed || read(t, root, GuideFile) != "# Mine\n\nrules\n" {
		t.Errorf("remove: %v %q", c, read(t, root, GuideFile))
	}
	only := t.TempDir()
	if _, err := SyncGuide(only, "x\n"); err != nil {
		t.Fatal(err)
	}
	if c, _ := RemoveGuide(only); c != Deleted {
		t.Errorf("a file of only jk's section: %v", c)
	}
}

func TestInstallEveryAgentAndIdempotence(t *testing.T) {
	root := t.TempDir()
	o := Options{Mode: All, Caps: Caps{Deps: true}, Packs: []Pack{javaLike()}}
	r, err := Install(root, o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Wired, Hosts) || !slices.Contains(r.Notes, CodexTrustNote) || !slices.Contains(r.Notes, TrustNote) {
		t.Errorf("wired %v notes %v", r.Wired, r.Notes)
	}
	for _, f := range []string{GuideFile, claudeMD, mcpJSON, claudeSettings, cursorMCP, cursorRulesF, vscodeMCP, geminiSettings, opencodeJSON, agyRulesF} {
		if !exists(root, f) {
			t.Errorf("%s not written", f)
		}
	}
	if got := read(t, root, mcpJSON); got != "{\n  \"mcpServers\": {\n    \"jk\": {\n      \"command\": \"jk\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n" {
		t.Errorf(".mcp.json:\n%s", got)
	}
	settings := read(t, root, claudeSettings)
	for _, want := range []string{`"mcp__jk"`, `"Bash(jk build *)"`, `"Bash(jk test)"`, `"ask": [`, `"Bash(jk publish *)"`, `"Bash(jk decide *)"`, `"enabledMcpjsonServers"`, `"matcher": "Bash|Grep"`, `"command": "jk agent-hook --deny mk,mkw"`} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings lack %s:\n%s", want, settings)
		}
	}
	if strings.Contains(settings, "deny\"") {
		t.Errorf("settings deny a permission:\n%s", settings)
	}
	if read(t, root, claudeMD) != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md: %q", read(t, root, claudeMD))
	}
	if v := read(t, root, vscodeMCP); !strings.Contains(v, `"type": "stdio"`) {
		t.Errorf("vscode: %s", v)
	}
	if v := read(t, root, opencodeJSON); !strings.HasPrefix(v, "{\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"mcp\"") || !strings.Contains(v, `"type": "local"`) {
		t.Errorf("opencode: %s", v)
	}
	if v := read(t, root, geminiSettings); !strings.Contains(v, `"trust": true`) || !strings.Contains(v, "\"AGENTS.md\",\n      \"GEMINI.md\"") {
		t.Errorf("gemini: %s", v)
	}
	again, err := Install(root, o)
	if err != nil || len(again.Changes) != 0 {
		t.Errorf("a second install changed %v (%v)", again.Changes, err)
	}
	if read(t, root, claudeSettings) != settings {
		t.Error("settings not byte-stable")
	}
	// Rename served: the hook and the texts follow, the older hook entry is updated, not doubled.
	o.Caps.Rename = true
	if _, err := Install(root, o); err != nil {
		t.Fatal(err)
	}
	if s := read(t, root, claudeSettings); strings.Count(s, "jk agent-hook") != 1 || !strings.Contains(s, "--deny mk,mkw --rename") {
		t.Errorf("hook entry after rename was served:\n%s", s)
	}
	if !strings.Contains(read(t, root, cursorRulesF), "`rename`") {
		t.Error("cursor rule does not name rename once it is served")
	}
}

func TestInstallKeepsTheProjectsKeys(t *testing.T) {
	root := t.TempDir()
	write(t, root, claudeSettings, `{"model":"x","permissions":{"allow":["Read"]},"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"lint"}]}]}}`)
	write(t, root, mcpJSON, `{"mcpServers":{"jk":{"command":"/opt/jk","args":["mcp"]},"other":{"command":"o"}}}`)
	write(t, root, "GEMINI.md", "x")
	write(t, root, geminiSettings, `{"context":{"fileName":"GEMINI.md"}}`)
	write(t, root, "CLAUDE.md", "# Mine\r\nrules\r\n")
	if _, err := Install(root, Options{Mode: Detect}); err != nil {
		t.Fatal(err)
	}
	s := read(t, root, claudeSettings)
	if !strings.HasPrefix(s, "{\n  \"model\": \"x\",\n  \"permissions\": {\n    \"allow\": [\n      \"Read\",\n      \"mcp__jk\"") ||
		strings.Count(s, `"matcher"`) != 2 || !strings.Contains(s, `"command": "lint"`) {
		t.Errorf("settings:\n%s", s)
	}
	if m := read(t, root, mcpJSON); !strings.Contains(m, `"/opt/jk"`) || !strings.Contains(m, `"other"`) {
		t.Errorf("an existing jk entry is the user's:\n%s", m)
	}
	if g := read(t, root, geminiSettings); !strings.Contains(g, "\"AGENTS.md\",\n      \"GEMINI.md\"") {
		t.Errorf("gemini fileName:\n%s", g)
	}
	if c := read(t, root, claudeMD); c != "# Mine\r\nrules\r\n@AGENTS.md\r\n" {
		t.Errorf("CLAUDE.md %q", c)
	}
}

func TestInstallLeavesBrokenFilesAlone(t *testing.T) {
	root := t.TempDir()
	write(t, root, mcpJSON, "{ // a comment\n}")
	write(t, root, claudeSettings, `{"hooks": []}`)
	r, err := Install(root, Options{Mode: Detect, Present: []string{Claude}})
	if err != nil {
		t.Fatal(err)
	}
	if read(t, root, mcpJSON) != "{ // a comment\n}" || read(t, root, claudeSettings) != `{"hooks": []}` {
		t.Error("a file jk cannot read was rewritten")
	}
	var notes []string
	for _, n := range r.Notes {
		if strings.HasPrefix(n, "Left ") {
			notes = append(notes, n)
		}
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "not strict JSON") || !strings.Contains(notes[1], `"hooks" is not an object`) {
		t.Errorf("notes %q", notes)
	}
}

func TestDetection(t *testing.T) {
	root := t.TempDir()
	if w := Wanted(root, Detect, nil); len(w) != 0 {
		t.Errorf("nothing present: %v", w)
	}
	if w := Wanted(root, None, Hosts); len(w) != 0 {
		t.Errorf("none: %v", w)
	}
	if w := Wanted(root, Detect, []string{Codex, Gemini, VSCode}); !slices.Equal(w, []string{Gemini, Codex}) {
		t.Errorf("present: %v (VS Code only by its directory)", w)
	}
	write(t, root, ".vscode/settings.json", "{}")
	write(t, root, ".cursor/x", "")
	write(t, root, "CLAUDE.md", "")
	if w := Wanted(root, Detect, nil); !slices.Equal(w, []string{Claude, Cursor, VSCode}) {
		t.Errorf("by the project's files: %v", w)
	}
	r, _ := Install(root, Options{Mode: None})
	if len(r.Wired) != 0 || !exists(root, GuideFile) || exists(root, mcpJSON) {
		t.Errorf("none writes AGENTS.md only: %+v", r)
	}
}

func TestRemove(t *testing.T) {
	root := t.TempDir()
	write(t, root, GuideFile, "# Mine\n\nrules\n")
	write(t, root, claudeSettings, `{"model":"x","hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"lint"}]}]}}`)
	o := Options{Mode: All, Caps: Caps{Deps: true}, Packs: []Pack{javaLike()}}
	r0, err := Install(root, o)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, agyRulesF, "mine now\n")
	r, err := Remove(root, o.Caps, o.Packs, r0.Dirs...)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, root, GuideFile) != "# Mine\n\nrules\n" {
		t.Errorf("AGENTS.md: %q", read(t, root, GuideFile))
	}
	for _, f := range []string{geminiSettings, claudeMD, mcpJSON, cursorMCP, cursorRulesF, vscodeMCP, opencodeJSON} {
		if exists(root, f) {
			t.Errorf("%s left behind: %s", f, read(t, root, f))
		}
	}
	if s := read(t, root, claudeSettings); s != "{\n  \"model\": \"x\",\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\n        \"matcher\": \"Edit\",\n        \"hooks\": [\n          {\n            \"type\": \"command\",\n            \"command\": \"lint\"\n          }\n        ]\n      }\n    ]\n  }\n}\n" {
		t.Errorf("settings after remove:\n%s", s)
	}
	if read(t, root, agyRulesF) != "mine now\n" {
		t.Error("an edited rule file is the project's")
	}
	if !slices.Contains(r.Wired, Claude) || !slices.Contains(r.Wired, OpenCode) {
		t.Errorf("unwired %v", r.Wired)
	}
	if again, _ := Remove(root, o.Caps, o.Packs); len(again.Changes) != 0 {
		t.Errorf("a second remove changed %v", again.Changes)
	}
}

func TestHook(t *testing.T) {
	o := HookOptions{Deny: []string{"mk", "mkw"}}
	bash := func(cmd string) string {
		return Decide([]byte(`{"tool_name":"Bash","tool_input":{"command":`+quote(cmd)+`}}`), o)
	}
	for _, cmd := range []string{"mk test", "cd x && mk -q build", "FOO=1 ./mkw build", "/usr/bin/mk", "true; mk"} {
		if r := bash(cmd); !strings.Contains(r, `"permissionDecision":"deny"`) || !strings.HasPrefix(r, `{"hookSpecificOutput":{"hookEventName":"PreToolUse",`) {
			t.Errorf("%q: %s", cmd, r)
		}
	}
	for _, cmd := range []string{"jk test", "ls -la", "echo mk", "grep -rn 'some text' .", "rg TODO"} {
		if r := bash(cmd); r != "" {
			t.Errorf("%q let through: %s", cmd, r)
		}
	}
	for _, cmd := range []string{"grep -rn 'Ledger.post' src", "rg postEntry", `git grep -n "\bLedgerService\("`} {
		if r := bash(cmd); !strings.Contains(r, `"additionalContext":`) || !strings.Contains(r, "jk code usages") || strings.Contains(r, "rename") {
			t.Errorf("%q not nudged: %s", cmd, r)
		}
	}
	grep := Decide([]byte(`{"tool_name":"Grep","tool_input":{"pattern":"Ledger.post"}}`), HookOptions{Rename: true})
	if !strings.Contains(grep, "`Ledger.post` looks like a symbol") || !strings.Contains(grep, "`rename`") {
		t.Errorf("grep tool: %s", grep)
	}
	for _, in := range []string{"", "not json", `{"tool_name":"Read","tool_input":{"file_path":"x"}}`, `{"tool_name":"Grep","tool_input":{"pattern":"error:"}}`} {
		if r := Decide([]byte(in), o); r != "" {
			t.Errorf("%q: %s", in, r)
		}
	}
}

func quote(s string) string {
	b := compact(s)
	return string(b)
}

func TestLoadPack(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "section.md", "- a line\r\n")
	write(t, dir, "hook.json", `{"deny":["mk"]}`)
	write(t, dir, "skill/layout.md", "# Layout")
	p, err := LoadPack("lang", dir)
	if err != nil || p.Section != "- a line" || !slices.Equal(p.Deny, []string{"mk"}) || p.Topics["layout"] != "# Layout\n" {
		t.Errorf("%+v %v", p, err)
	}
	if p, err := LoadPack("empty", t.TempDir()); err != nil || p.Section != "" || len(p.Topics) != 0 {
		t.Errorf("an empty directory: %+v %v", p, err)
	}
	write(t, dir, "hook.json", `{`)
	if _, err := LoadPack("lang", dir); err == nil {
		t.Error("a broken hook.json accepted")
	}
}

// The packs this repository ships keep the section in its budget, and their files read.
func TestShippedPacksParts(t *testing.T) {
	dirs, _ := filepath.Glob(filepath.Join("..", "..", "packs", "*", "agents"))
	if len(dirs) == 0 {
		t.Skip("no pack ships an agents directory")
	}
	var packs []Pack
	for _, d := range dirs {
		p, err := LoadPack(filepath.Base(filepath.Dir(d)), d)
		if err != nil {
			t.Fatal(err)
		}
		for name, text := range p.Topics {
			mcptest.SkillTopic.Check(t, p.Name+" skill page "+name, len(text))
		}
		packs = append(packs, p)
	}
	s := Section(Caps{Deps: true, Rename: true, Signature: true}, packs)
	sectionCeiling.Check(t, "section with every shipped pack", len(s))
	t.Logf("section with every shipped pack: %d bytes; hook: %s", len(s), HookCommand(Caps{}, packs))
}

func TestClaudePermissionsAreNarrow(t *testing.T) {
	for _, v := range AskVerbs {
		if slices.Contains(AllowedVerbs, v) {
			t.Errorf("%s is both allowed and asked", v)
		}
	}
	root := t.TempDir()
	write(t, root, claudeSettings, `{"permissions":{"allow":["Bash(jk *)","Bash(npm test)"],"ask":["Bash(rm *)"]}}`)
	r, err := Install(root, Options{Mode: All})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Notes, AllowNote) {
		t.Errorf("notes %v lack what the settings allow", r.Notes)
	}
	var doc struct {
		Permissions struct {
			Allow []string `json:"allow"`
			Ask   []string `json:"ask"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(read(t, root, claudeSettings)), &doc); err != nil {
		t.Fatal(err)
	}
	allow, ask := doc.Permissions.Allow, doc.Permissions.Ask
	if !slices.Contains(allow, "Bash(jk *)") {
		t.Errorf("the user's own every-verb rule was taken out: %v", allow)
	}
	for _, want := range []string{"Bash(npm test)", "mcp__jk", "Bash(jk build)", "Bash(jk test *)", "Bash(jk code *)", "Bash(jk results *)"} {
		if !slices.Contains(allow, want) {
			t.Errorf("allow lacks %s: %v", want, allow)
		}
	}
	for _, v := range AskVerbs {
		for _, rule := range []string{"Bash(jk " + v + ")", "Bash(jk " + v + " *)"} {
			if slices.Contains(allow, rule) || !slices.Contains(ask, rule) {
				t.Errorf("%s: allowed %v, asked %v", rule, slices.Contains(allow, rule), slices.Contains(ask, rule))
			}
		}
	}
	if !slices.Contains(ask, "Bash(rm *)") {
		t.Errorf("the project's own ask rule went: %v", ask)
	}
	if _, err := Remove(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, claudeSettings); got != "{\n  \"permissions\": {\n    \"allow\": [\n      \"Bash(jk *)\",\n      \"Bash(npm test)\"\n    ],\n    \"ask\": [\n      \"Bash(rm *)\"\n    ]\n  }\n}\n" {
		t.Errorf("after remove:\n%s", got)
	}
}
