package agents

import (
	"bytes"
	"jumpkick.build/jk/internal/release"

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
// on every request. The earlier system's 1,600, lowered when the diagnostics row left, raised to
// 1,624 for the signature line. Lowered to 1,156 on 2026-12-17 (1,558 to 1,092 bytes with every
// shipped pack, 772 to 540 with none): the agent bench's ablation (r74b, JK-SW4M0) found the
// length cost little but two of the old lines cost turns, so the section is three sentences and
// the skill's pages carry the rest. Raised to 1,298 on 2026-12-19 by the 142 bytes that named
// signature beside rename and said both find the uses themselves, no usages first; lowered to
// 1,217 the same day by the 81 of that clause, taken out (18 of 20 signature runs still called
// usages first, tk-answers): the 61 naming signature stay, where it is served (Caps.Signature).
// The 9 bytes of the comment around the rewrite line (2026-12-19) fit the headroom: Claude Code
// strips the comment, 21 tokens fewer on every request (tk-knobs).
var sectionCeiling = mcptest.Ceiling{Limit: 1_217, Headroom: 64}

func TestSectionBudgetAndContent(t *testing.T) {
	for _, caps := range []Caps{{}, {Rename: true}, {Rename: true, Signature: true}} {
		s := Section(caps, []Pack{javaLike()})
		sectionCeiling.Check(t, fmt.Sprintf("%+v: section", caps), len(s))
		// The two sentences the bench measured: a small project is read as usual with the tests
		// run once beside the last edit, and a rename that succeeded is done. Each tool carries
		// the shell's verb for an agent with no MCP, and the line on rewriting stays, as a comment.
		for _, want := range []string{"On a project of a few files, read and edit as usual", "(`jk test`)", "`usages` (`jk code usages`)",
			"where grep would be slow or unsure", rewriteComment, "never run `mk`"} {
			if !strings.Contains(s, want) {
				t.Errorf("%+v: section lacks %q", caps, want)
			}
		}
		// signature is named beside rename only where it is served.
		if strings.Contains(s, "rename") != caps.Rename || caps.Rename && (!strings.Contains(s, RenameDone) || !strings.Contains(s, "`rename` (`jk code rename T.m new`)")) ||
			strings.Contains(s, "`signature` (`jk code signature`) to add or drop parameters") != caps.Signature || strings.Contains(s, "no `usages` first") {
			t.Errorf("%+v: the rename and signature lines follow the tools:\n%s", caps, s)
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
	// A rename proves by compiling and runs tests only when asked: the sentence promises no more,
	// and says how to ask.
	if !strings.Contains(RenameDone, "compiled") || !strings.Contains(RenameDone, "for tests, pass `check`") {
		t.Errorf("the rename sentence must say what rename proves: %s", RenameDone)
	}
}

// groupSectionCeiling is what the section at a group root may cost, on every request of a session
// there: three sentences, no longer than the core's own section.
var groupSectionCeiling = mcptest.Ceiling{Limit: 770, Headroom: 64}

// At a group root jk agents writes the group's section, whatever packs and tools there are: work in
// one member, the verbs that run over them. None of a project's lines, whose tools answer only in a
// member, and no language.
func TestGroupSection(t *testing.T) {
	root := t.TempDir()
	o := Options{Mode: None, Caps: Caps{Rename: true, Signature: true}, Packs: []Pack{javaLike()}, Group: true}
	if _, err := Install(root, o); err != nil {
		t.Fatal(err)
	}
	s := GroupSection()
	if got := read(t, root, GuideFile); !strings.Contains(got, "\n"+s+End) {
		t.Errorf("AGENTS.md at a group root:\n%s", got)
	}
	groupSectionCeiling.Check(t, "group section", len(s))
	for _, want := range []string{"`cd <member>`", "`dir` is its absolute path", "`-m <member>`", "-p <profile>", rewriteComment} {
		if !strings.Contains(s, want) {
			t.Errorf("the group section lacks %q", want)
		}
	}
	for _, not := range []string{"builds and tests this project", "`rename`", "never run `mk`", "java", "Java"} {
		if strings.Contains(s, not) {
			t.Errorf("the group section says %q", not)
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
	o := Options{Mode: All, Packs: []Pack{javaLike()}}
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
	for _, want := range []string{`"mcp__jk"`, `"Bash(jk build *)"`, `"Bash(jk test)"`, `"enabledMcpjsonServers"`, `"matcher": "Bash"`, `"command": "jk agent-hook --deny mk,mkw"`} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings lack %s:\n%s", want, settings)
		}
	}
	if strings.Contains(settings, "deny\"") || strings.Contains(settings, "ask\"") {
		t.Errorf("settings deny or ask about a permission:\n%s", settings)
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
	// Rename served: the texts follow; the hook's command does not depend on it.
	o.Caps.Rename = true
	if _, err := Install(root, o); err != nil {
		t.Fatal(err)
	}
	if read(t, root, claudeSettings) != settings {
		t.Errorf("serving rename changed the hook entry:\n%s", read(t, root, claudeSettings))
	}
	if !strings.Contains(read(t, root, cursorRulesF), "`rename`") {
		t.Error("cursor rule does not name rename once it is served")
	}
}

func TestInstallKeepsTheProjectsKeys(t *testing.T) {
	root := t.TempDir()
	write(t, root, claudeSettings, `{"model":"x","permissions":{"allow":["Read"]},"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"lint"}]}]}}`)
	write(t, root, mcpJSON, `{"mcpServers":{"jk":{"command":"/opt/jk","args":["serve"],"env":{"X":"1"}},"other":{"command":"o"}}}`)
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
	// Of the jk entry only the arguments are jk's: stale ones are brought to this jk's; its command
	// (a person's path to a jk) and its env stay, and so does every other server.
	if m := read(t, root, mcpJSON); !strings.Contains(m, `"command": "/opt/jk"`) || strings.Contains(m, `"serve"`) || !strings.Contains(m, `"X": "1"`) ||
		!strings.Contains(m, "\"args\": [\n        \"mcp\"\n      ]") || !strings.Contains(m, `"other"`) {
		t.Errorf("jk's entry, the other server:\n%s", m)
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
	o := Options{Mode: All, Packs: []Pack{javaLike()}}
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

// A file jk cannot read (one with comments) that spells nothing of jk's has nothing to take out; one
// that spells jk's server is still said, for the person to edit.
func TestRemoveLeavesACommentedFileAlone(t *testing.T) {
	for _, c := range []struct {
		name, text string
		fails      bool
	}{
		{"never jk's", "{\n  // the project's servers\n  \"servers\": {\"other\": {\"command\": \"o\"}}\n}\n", false},
		{"jk's among them", "{\n  // the project's servers\n  \"servers\": {\"jk\": {\"command\": \"jk\", \"args\": [\"mcp\"]}}\n}\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, vscodeMCP, c.text)
			r, err := Remove(root, Caps{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if failed := len(r.errs) > 0; failed != c.fails {
				t.Errorf("errors %v, want some: %v", r.errs, c.fails)
			}
			if read(t, root, vscodeMCP) != c.text {
				t.Error("the file was changed")
			}
		})
	}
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
	s := Section(Caps{Rename: true}, packs)
	sectionCeiling.Check(t, "section with every shipped pack", len(s))
	t.Logf("section with every shipped pack: %d bytes; hook: %s", len(s), HookCommand(packs))
}

func TestClaudePermissionsAreNarrow(t *testing.T) {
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
	// jk adds no ask rule: Claude Code's ask rules win over the user's own allow rules.
	if !slices.Equal(ask, []string{"Bash(rm *)"}) {
		t.Errorf("ask is not the project's own: %v", ask)
	}
	if _, err := Remove(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, claudeSettings); got != "{\n  \"permissions\": {\n    \"allow\": [\n      \"Bash(jk *)\",\n      \"Bash(npm test)\"\n    ],\n    \"ask\": [\n      \"Bash(rm *)\"\n    ]\n  }\n}\n" {
		t.Errorf("after remove:\n%s", got)
	}
}

// Form 1 wrote ask rules over the user's own; leaving it, jk takes its own out and no other. At this
// form an ask rule is the user's, one naming a jk verb too.
func TestForm1AskRulesGo(t *testing.T) {
	settings := `{"permissions":{"ask":["Bash(rm *)","Bash(jk publish)","Bash(jk publish *)","Bash(jk decide *)"]}}`
	for _, tc := range []struct {
		form int
		run  func(root string) error
		want string
	}{
		{1, func(root string) error { _, err := Install(root, Options{Mode: All}); return err }, `["Bash(rm *)"]`},
		{1, func(root string) error { _, err := Regenerate(root, Caps{}, nil); return err }, `["Bash(rm *)"]`},
		{1, func(root string) error { _, err := Remove(root, Caps{}, nil); return err }, `["Bash(rm *)"]`},
		{release.Form, func(root string) error { _, err := Install(root, Options{Mode: All}); return err },
			`["Bash(rm *)","Bash(jk publish)","Bash(jk publish *)","Bash(jk decide *)"]`},
	} {
		root := t.TempDir()
		if _, err := Install(root, Options{Mode: All}); err != nil {
			t.Fatal(err)
		}
		guide := read(t, root, GuideFile)
		write(t, root, GuideFile, strings.Replace(guide, fmt.Sprintf("form=%d", release.Form), fmt.Sprintf("form=%d", tc.form), 1))
		var doc map[string]any
		if err := json.Unmarshal([]byte(read(t, root, claudeSettings)), &doc); err != nil {
			t.Fatal(err)
		}
		var ask map[string]map[string]any
		_ = json.Unmarshal([]byte(settings), &ask)
		doc["permissions"].(map[string]any)["ask"] = ask["permissions"]["ask"]
		b, _ := json.Marshal(doc)
		write(t, root, claudeSettings, string(b))
		if err := tc.run(root); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Permissions struct{ Ask json.RawMessage }
		}
		_ = json.Unmarshal([]byte(read(t, root, claudeSettings)), &got)
		var c bytes.Buffer
		_ = json.Compact(&c, got.Permissions.Ask)
		if c.String() != tc.want {
			t.Errorf("form %d: ask %s, want %s", tc.form, c.String(), tc.want)
		}
	}
}

// The begin marker names the wiring's form; one without a form is of none, and any form's marker is
// jk's section: SyncGuide rewrites it to this jk's, and RefreshGuide (a build's) only a section
// already of this jk's form.
func TestGuideForm(t *testing.T) {
	for _, c := range []struct {
		text  string
		form  int
		wired bool
	}{
		{"# x\n\n" + Begin + "\n" + End + "\n", release.Form, true},
		{"<!-- BEGIN:jumpkick -->\n" + End, 0, true},
		{"<!-- BEGIN:jumpkick form=7 -->\r\n" + End, 7, true},
		{"<!-- BEGIN:jumpkick form=x -->", -1, true},
		{"<!-- BEGIN:jumpkick form= -->", -1, true},
		{"<!-- BEGIN:jumpkick form=-3 -->", -1, true},
		{"<!-- BEGIN:jumpkick form=2.1 -->", -1, true},
		{"<!-- BEGIN:jumpkick form=01 -->", -1, true},
		{"<!-- BEGIN:jumpkick form=0 -->", 0, true},
		{"<!-- BEGIN:jumpkickers -->", 0, false},
		{"<!-- BEGIN:jumpkick form=3", 0, false},
		{"# no marker\n", 0, false},
	} {
		if form, wired := GuideForm(c.text); form != c.form || wired != c.wired {
			t.Errorf("GuideForm(%q) = %d, %v; want %d, %v", c.text, form, wired, c.form, c.wired)
		}
	}
	root := t.TempDir()
	old := "# x\n\n<!-- BEGIN:jumpkick -->\nold\n" + End + "\n\nmine\n"
	if err := os.WriteFile(filepath.Join(root, GuideFile), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := RefreshGuide(root, "new\n"); err != nil || c != Unchanged {
		t.Fatalf("RefreshGuide of an older form: %v %v", c, err)
	}
	if c, err := SyncGuide(root, "new\n"); err != nil || c != Updated {
		t.Fatalf("SyncGuide of an older form: %v %v", c, err)
	}
	b, _ := os.ReadFile(filepath.Join(root, GuideFile))
	if want := "# x\n\n" + Begin + "\nnew\n" + End + "\n\nmine\n"; string(b) != want {
		t.Fatalf("got\n%s\nwant\n%s", b, want)
	}
	if form, _ := ReadGuideForm(root); form != release.Form {
		t.Fatalf("form %d after SyncGuide", form)
	}
	if c, err := RefreshGuide(root, "newer\n"); err != nil || c != Updated {
		t.Fatalf("RefreshGuide of this form: %v %v", c, err)
	}
}

// Regenerate rewrites only what is jk's already (docs/design/project-form.md): the section, and
// every file of an agent one of whose files holds jk's entry, a deleted one written again, a
// person's own entries kept; a directory or a file of another agent with nothing of jk's in it is
// no consent; a file that cannot be written leaves every file as it was.
func TestRegenerate(t *testing.T) {
	root := t.TempDir()
	if _, err := Install(root, Options{Mode: None, Caps: Caps{Rename: true}}); err != nil {
		t.Fatal(err)
	}
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	guide, _ := os.ReadFile(filepath.Join(root, GuideFile))
	write(GuideFile, reBegin(string(guide), BeginPrefix+" -->")+"my own note\n")
	write(claudeMD, "@AGENTS.md\n")
	write(mcpJSON, `{"mcpServers": {"other": {"command": "x"}}}`+"\n") // jk's entry deleted, a person's kept
	if err := os.Remove(filepath.Join(root, claudeSettings)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	write(".vscode/settings.json", "{}\n")
	write(".cursor/rules/mine.mdc", "mine\n")
	if got := WiredHosts(root); !slices.Equal(got, []string{Claude}) {
		t.Fatalf("WiredHosts = %v, want claude alone", got)
	}
	r, err := Regenerate(root, Caps{Rename: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, c := range r.Changes {
		files = append(files, c.File)
	}
	if !slices.Equal(files, []string{GuideFile, claudeMD}) && !slices.Equal(files, []string{GuideFile}) {
		t.Errorf("changes %v, want AGENTS.md (and CLAUDE.md) alone", files)
	}
	// What holds nothing of jk's is not jk's to write: a file whose entry a person took out, a
	// deleted file, another agent's directory. jk agents writes them.
	for _, not := range []string{vscodeMCP, cursorMCP, cursorRulesF, claudeSettings} {
		if exists(root, not) {
			t.Errorf("%s was created", not)
		}
	}
	b, _ := os.ReadFile(filepath.Join(root, mcpJSON))
	if string(b) != `{"mcpServers": {"other": {"command": "x"}}}`+"\n" {
		t.Errorf(".mcp.json was written:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(root, GuideFile))
	if form, _ := GuideForm(string(b)); form != release.Form || !strings.Contains(string(b), "my own note") {
		t.Errorf("AGENTS.md:\n%s", b)
	}

	// A read-only AGENTS.md: an error naming it, nothing written.
	write(GuideFile, reBegin(string(b), BeginPrefix+" -->"))
	if err := os.Remove(filepath.Join(root, mcpJSON)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, GuideFile), 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(root, GuideFile), 0o644)
	if fh, err := os.OpenFile(filepath.Join(root, GuideFile), os.O_WRONLY, 0); err == nil {
		fh.Close()
		t.Skip("this user writes read-only files (an administrator)")
	}
	if _, err := Regenerate(root, Caps{Rename: true}, nil); err == nil || !strings.Contains(err.Error(), GuideFile) {
		t.Fatalf("read-only AGENTS.md: %v", err)
	}
	if exists(root, mcpJSON) {
		t.Errorf(".mcp.json was written beside a read-only AGENTS.md")
	}

	// No section of jk's: nothing is jk's to rewrite.
	bare := t.TempDir()
	if err := os.WriteFile(filepath.Join(bare, GuideFile), []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := Regenerate(bare, Caps{}, nil); err != nil || len(r.Changes) > 0 {
		t.Fatalf("a bare AGENTS.md: %+v %v", r.Changes, err)
	}
}

// BenchmarkReadGuideForm is the cost a job pays in a root with no lock and no jk.toml to learn
// whether its wiring is of an older form (pipeline's settleLock): one read of AGENTS.md, of a
// wired file of the section's size and of a root with none.
func BenchmarkReadGuideForm(b *testing.B) {
	wired := b.TempDir()
	text := "# AGENTS.md\n\n" + block("", Section(Caps{Rename: true, Signature: true}, nil)) + "\n" + strings.Repeat("A project rule of the person's own.\n", 40)
	if err := os.WriteFile(filepath.Join(wired, GuideFile), []byte(text), 0o644); err != nil {
		b.Fatal(err)
	}
	for _, c := range []struct{ name, root string }{{"wired", wired}, {"none", b.TempDir()}} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				ReadGuideForm(c.root)
			}
		})
	}
}
