package agents

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInstallNewHosts(t *testing.T) {
	root := t.TempDir()
	o := Options{Mode: All, Packs: []Pack{javaLike()}}
	r, err := Install(root, o)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{Codex, Copilot, Windsurf, Zed, Cline, Kilo, Continue, Kiro} {
		if !slices.Contains(r.Wired, h) {
			t.Errorf("%s not wired: %v", h, r.Wired)
		}
	}
	for _, tc := range []struct {
		file string
		want []string
	}{
		{codexConfig, []string{"[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n"}},
		{codexHooks, []string{`"PreToolUse"`, `"matcher": "Bash"`, `"command": "jk agent-hook --deny mk,mkw"`}},
		{copilotHooks, []string{"{\n  \"version\": 1,\n  \"hooks\": {\n    \"preToolUse\"", `"bash": "jk agent-hook --host copilot --deny mk,mkw"`,
			`"powershell": "jk agent-hook --host copilot --deny mk,mkw"`, `"matcher": "bash|powershell"`, `"timeoutSec": 10`}},
		{windsurfRulesF, []string{"---\ntrigger: always_on\n---\nThis project builds with JumpKick", "never with `mk`, `mkw`", "`usages` once"}},
		{zedSettings, []string{`"context_servers"`, `"source": "custom"`, `"command": "jk"`}},
		{clineRulesF, []string{"This project builds with JumpKick"}},
		{kiloMCP, []string{`"mcpServers"`, `"jk"`}},
		{kiloRulesF, []string{"`build()`"}},
		{continueMCP, []string{`"mcpServers"`}},
		{continueRulesF, []string{"---\nname: JumpKick\nalwaysApply: true\n---\n"}},
		{kiroMCP, []string{`"disabled": false`}},
		{kiroSteeringF, []string{"---\ninclusion: always\n---\n"}},
	} {
		got := read(t, root, tc.file)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s lacks %q:\n%s", tc.file, w, got)
			}
		}
		if strings.Contains(strings.ToLower(got), "java") {
			t.Errorf("%s names a language:\n%s", tc.file, got)
		}
	}
	if !slices.Contains(r.Notes, CodexTrustNote) {
		t.Errorf("notes %v", r.Notes)
	}
	if again, err := Install(root, o); err != nil || len(again.Changes) != 0 {
		t.Errorf("a second install changed %v (%v)", again.Changes, err)
	}
	// Rename served: the hooks' commands do not depend on it.
	hooks := map[string]string{codexHooks: read(t, root, codexHooks), copilotHooks: read(t, root, copilotHooks)}
	o.Caps.Rename = true
	if _, err := Install(root, o); err != nil {
		t.Fatal(err)
	}
	for f, before := range hooks {
		if s := read(t, root, f); s != before {
			t.Errorf("%s changed when rename was served:\n%s", f, s)
		}
	}
}

// An install sets the matcher of the hook entry jk wrote, whatever it was; an entry that also
// holds another hook keeps its own.
func TestInstallSetsTheHookMatcher(t *testing.T) {
	for _, tc := range []struct {
		name, file, before string
		want, gone         []string
	}{
		{"claude", claudeSettings,
			`{"hooks":{"PreToolUse":[{"matcher":"Bash|Grep","hooks":[{"type":"command","command":"jk agent-hook --deny mk"}]}]}}`,
			[]string{`"matcher": "Bash",`}, []string{`Grep`}},
		{"claude shared entry", claudeSettings,
			`{"hooks":{"PreToolUse":[{"matcher":"Bash|Grep","hooks":[{"type":"command","command":"mine"},{"type":"command","command":"jk agent-hook --deny mk"}]}]}}`,
			[]string{`"matcher": "Bash|Grep"`, `"command": "mine"`}, nil},
		{"codex", codexHooks,
			`{"hooks":{"PreToolUse":[{"matcher":"Bash|Grep","hooks":[{"type":"command","command":"jk agent-hook --deny mk"}]}]}}`,
			[]string{`"matcher": "Bash",`}, []string{`Grep`}},
		{"copilot", copilotHooks,
			`{"version":1,"hooks":{"preToolUse":[{"type":"command","bash":"jk agent-hook --host copilot --deny mk","powershell":"jk agent-hook --host copilot --deny mk","matcher":"bash|powershell|grep|rg","timeoutSec":10}]}}`,
			[]string{`"matcher": "bash|powershell",`}, []string{`grep`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, tc.file, tc.before)
			if _, err := Install(root, Options{Mode: All, Packs: []Pack{javaLike()}}); err != nil {
				t.Fatal(err)
			}
			got := read(t, root, tc.file)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%s lacks %q:\n%s", tc.file, w, got)
				}
			}
			for _, w := range tc.gone {
				if strings.Contains(got, w) {
					t.Errorf("%s still has %q:\n%s", tc.file, w, got)
				}
			}
		})
	}
}

func TestDetectionOfNewHosts(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	if p := PresentAt(home); len(p) != 0 {
		t.Errorf("empty home: %v", p)
	}
	for _, d := range []string{".codex", ".kiro", ".continue", editorStorage("saoudrizwan.claude-dev")[1]} {
		write(t, home, d+"/x", "")
	}
	if p := PresentAt(home); !slices.Equal(p, []string{Codex, Cline, Continue, Kiro}) {
		t.Errorf("present %v", p)
	}
	write(t, root, ".zed/settings.json", "{}")
	write(t, root, ".windsurfrules", "")
	if w := Wanted(root, Detect, []string{Kilo}); !slices.Equal(w, []string{Windsurf, Zed, Kilo}) {
		t.Errorf("wanted %v", w)
	}
}

// Whether a TOML file holds jk's table is its parser's answer, not its text's (V4).
func TestTOMLHoldsJK(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"[mcp_servers.jk]\ncommand = \"jk\"\n", true},
		{"[mcp_servers.\"jk\"]\ncommand = \"jk\"\n", true},
		{"[ mcp_servers.jk ]\ncommand = \"jk\"\n", true},
		{"[mcp_servers]\njk = { command = \"jk\" }\n", true},
		{"# [mcp_servers.jk]\n", false},
		{"notes = \"\"\"\n[mcp_servers.jk]\n\"\"\"\n", false},
		{"[mcp_servers.other]\ncommand = \"o\"\n", false},
		{"[mcp_servers.jk]\ncommand = = \"jk\"\n", true}, // does not parse: a header opens jk's table
		{"[mcp_servers.other]\na = = 1\n# [mcp_servers.jk]\n", false},
	} {
		if got := tomlHoldsJK([]byte(tc.text)); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestTOMLMerge(t *testing.T) {
	block := "[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n"
	for _, tc := range []struct {
		name, before, installed string
		change                  Change
	}{
		{"new file", "", block, Created},
		{"appended, comments kept", "# mine\nmodel = \"o3\" # pick\n\n[mcp_servers.other]\ncommand = \"o\"\n",
			"# mine\nmodel = \"o3\" # pick\n\n[mcp_servers.other]\ncommand = \"o\"\n\n" + block, Updated},
		{"no final newline", "model = \"o3\"", "model = \"o3\"\n\n" + block, Updated},
		{"CRLF", "a = 1\r\n", "a = 1\r\n\r\n" + strings.ReplaceAll(block, "\n", "\r\n"), Updated},
		{"this jk's already", "# mine\n" + block, "# mine\n" + block, Unchanged},
		{"an earlier jk's table is brought to this one in place", "# mine\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"serve\"]\n\n[other]\nx = 1\n", "# mine\n" + block + "\n[other]\nx = 1\n", Updated},
		{"stale arguments with a person's command: the command stays", "[mcp_servers.jk]\ncommand = \"/opt/jk\"\nargs = [\"serve\"]\n",
			"[mcp_servers.jk]\ncommand = \"/opt/jk\"\nargs = [\"mcp\"]\n", Updated},
		{"comments, env and quoting stay; only args changes", "[mcp_servers.jk] # mine\n# the jk I build\ncommand = '/opt/jk'\n  args = [ 'serve' ] \nstartup_timeout_sec = 30\n\n[mcp_servers.jk.env]\nX = '1'\n",
			"[mcp_servers.jk] # mine\n# the jk I build\ncommand = '/opt/jk'\n  args = [\"mcp\"]\nstartup_timeout_sec = 30\n\n[mcp_servers.jk.env]\nX = '1'\n", Updated},
		{"no args: added after the command", "[mcp_servers.jk]\ncommand = \"jk\"\n", block, Updated},
		{"no command: jk's added", "[mcp_servers.jk]\nargs = [\"x\"]\n", block, Updated},
		{"args over several lines: left", "[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\n  \"serve\",\n]\n", "[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\n  \"serve\",\n]\n", ""},
		{"a quoted table name is jk's table", "[mcp_servers.\"jk\"]\ncommand = \"jk\"\nargs = [\"serve\"]\n", "[mcp_servers.\"jk\"]\ncommand = \"jk\"\nargs = [\"mcp\"]\n", Updated},
		{"a spaced header is jk's table", "[ mcp_servers.jk ]\ncommand = \"jk\"\nargs = [\"serve\"]\n", "[ mcp_servers.jk ]\ncommand = \"jk\"\nargs = [\"mcp\"]\n", Updated},
		{"a header commented out is not jk's table", "# [mcp_servers.jk]\n# args = [\"serve\"]\n", "# [mcp_servers.jk]\n# args = [\"serve\"]\n\n" + block, Updated},
		{"a header inside a multi-line string is not jk's table", "notes = \"\"\"\n[mcp_servers.jk]\nargs = [\"x\"]\n\"\"\"\n", "notes = \"\"\"\n[mcp_servers.jk]\nargs = [\"x\"]\n\"\"\"\n\n" + block, Updated},
		{"a look-alike in a string above jk's table", "notes = '''\n[mcp_servers.jk]\n'''\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"serve\"]\n",
			"notes = '''\n[mcp_servers.jk]\n'''\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n", Updated},
		{"a header in a string inside jk's table: the table's own args are edited", "[mcp_servers.'jk']\ncommand = \"jk\"\nargs = [\"old\"]\nml = \"\"\"\n[mcp_servers.jk]\nargs = [\"in a string\"]\n\"\"\"\n",
			"[mcp_servers.'jk']\ncommand = \"jk\"\nargs = [\"mcp\"]\nml = \"\"\"\n[mcp_servers.jk]\nargs = [\"in a string\"]\n\"\"\"\n", Updated},
		{"dotted keys: left", "[mcp_servers]\njk.command = \"jk\"\njk.args = [\"serve\"]\n", "[mcp_servers]\njk.command = \"jk\"\njk.args = [\"serve\"]\n", ""},
		{"a quoted args key is the args key", "[mcp_servers.jk]\ncommand = \"jk\"\n\"args\" = [\"serve\"]\n", "[mcp_servers.jk]\ncommand = \"jk\"\n\"args\" = [\"mcp\"]\n", Updated},
		{"a literal-quoted args key is the args key", "[mcp_servers.jk]\n'command' = 'jk'\n'args' = ['serve']\n", "[mcp_servers.jk]\n'command' = 'jk'\n'args' = [\"mcp\"]\n", Updated},
		{"the args line's comment stays", "[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"a#b\"]   # mine # too\n", "[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]   # mine # too\n", Updated},
		{"a person's command with this jk's arguments is this jk's", "[mcp_servers.jk]\ncommand = \"/opt/jk\"\nargs = [\"mcp\"]\n",
			"[mcp_servers.jk]\ncommand = \"/opt/jk\"\nargs = [\"mcp\"]\n", Unchanged},
		{"inline: not jk's to edit line by line", "[mcp_servers]\njk = { command = \"jk\" }\n", "[mcp_servers]\njk = { command = \"jk\" }\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.before != "" {
				write(t, root, "c.toml", tc.before)
			}
			c, err := mergeTOMLServer(writer{}, root, "c.toml", false)
			if tc.change == "" && err != nil {
				err = nil // left: one jk cannot edit (a job stops on it, jk agents notes it)
			}
			if err != nil || c != tc.change {
				t.Fatalf("install %v %v, want %v", c, err, tc.change)
			}
			if got := read(t, root, "c.toml"); got != tc.installed {
				t.Fatalf("installed %q, want %q", got, tc.installed)
			}
			if tc.change == Unchanged || tc.change == "" || tomlHoldsJK([]byte(tc.before)) {
				return // nothing to take back out, or no round trip: the earlier table is gone
			}
			if _, err := mergeTOMLServer(writer{}, root, "c.toml", true); err != nil {
				t.Fatal(err)
			}
			if tc.before == "" {
				if exists(root, "c.toml") {
					t.Errorf("a file jk created is left: %q", read(t, root, "c.toml"))
				}
				return
			}
			// "no final newline" gains one: the only case a round trip is not byte for byte.
			want := tc.before
			if !strings.HasSuffix(want, "\n") {
				want += "\n"
			}
			if got := read(t, root, "c.toml"); got != want {
				t.Errorf("removed %q, want %q", got, want)
			}
		})
	}
	// Removal out of the middle keeps the next table's comment; sub-tables go with jk's.
	root := t.TempDir()
	write(t, root, "c.toml", "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\n\n[mcp_servers.jk.env]\nX = \"1\"\n\n# next\n[tui]\nx = 2\n")
	if c, err := mergeTOMLServer(writer{}, root, "c.toml", true); err != nil || c != Removed {
		t.Fatal(c, err)
	}
	if got := read(t, root, "c.toml"); got != "a = 1\n\n# next\n[tui]\nx = 2\n" {
		t.Errorf("middle removal %q", got)
	}
	write(t, root, "bad.toml", "a = = 1\n")
	if _, err := mergeTOMLServer(writer{}, root, "bad.toml", false); err == nil || read(t, root, "bad.toml") != "a = = 1\n" {
		t.Errorf("a file that is not TOML: %v", err)
	}
	write(t, root, "inline.toml", "[mcp_servers]\njk = { command = \"jk\" }\n")
	if _, err := mergeTOMLServer(writer{}, root, "inline.toml", true); err == nil {
		t.Error("an inline jk server is not jk's to take out")
	}
}

func TestHookHosts(t *testing.T) {
	o := HookOptions{Deny: []string{"mk"}}
	cp := HookOptions{Deny: []string{"mk"}, Host: Copilot}
	const copilotDeny = `{"permissionDecision":"deny","permissionDecisionReason":`
	for _, tc := range []struct {
		name, in string
		o        HookOptions
		prefix   string // "" means no reply
	}{
		{"codex shell denied", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"mk test"}}`, o, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny"`},
		{"codex symbol grep passes", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"rg Ledger.post"}}`, o, ""},
		{"codex patch passes", `{"tool_name":"apply_patch","tool_input":{"command":"mk"}}`, o, ""},
		{"copilot args as a string", `{"toolName":"bash","toolArgs":"{\"command\":\"cd x && mk build\"}"}`, cp, copilotDeny},
		{"copilot args as an object", `{"toolName":"powershell","toolArgs":{"command":"mk build"}}`, cp, copilotDeny},
		{"copilot snake case", `{"hook_event_name":"PreToolUse","tool_name":"bash","tool_input":{"command":"mk"}}`, cp, copilotDeny},
		{"copilot rg passes", `{"toolName":"rg","toolArgs":{"pattern":"Ledger.post"}}`, cp, ""},
		{"copilot view passes", `{"toolName":"view","toolArgs":{"path":"mk"}}`, cp, ""},
		{"copilot edit passes", `{"toolName":"edit","toolArgs":{"command":"mk"}}`, cp, ""},
		{"copilot junk", `[1]`, cp, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Decide([]byte(tc.in), tc.o)
			if tc.prefix == "" {
				if r != "" {
					t.Errorf("reply %s", r)
				}
				return
			}
			if !strings.HasPrefix(r, tc.prefix) {
				t.Errorf("reply %s, want %s…", r, tc.prefix)
			}
		})
	}
}

func TestProbes(t *testing.T) {
	root := t.TempDir()
	for _, packs := range [][]Pack{{javaLike()}, nil} {
		if _, err := Install(root, Options{Mode: All, Packs: packs}); err != nil {
			t.Fatal(err)
		}
		for _, h := range HookedHosts {
			cmd, err := InstalledHook(root, h.Host, h.File)
			if err != nil || !strings.HasPrefix(cmd, HookPrefix) {
				t.Fatalf("%s: hook %q %v", h.Host, cmd, err)
			}
			opts := ParseHook(cmd)
			if (h.Host == Copilot) != (opts.Host == Copilot) || len(opts.Deny) != len(Deny(packs)) {
				t.Errorf("%s: parsed %+v from %q", h.Host, opts, cmd)
			}
			p := NewProbe(h.Host, opts)
			if err := p.Check([]byte(Decide(p.Input, opts))); err != nil {
				t.Errorf("%s (%s): %v", h.Host, p.What, err)
			}
			// A hook that answers nothing (or Claude's format to Copilot) is broken, unless
			// nothing was asked of it.
			if len(opts.Deny) > 0 {
				if p.Check(nil) == nil {
					t.Errorf("%s: an empty reply passes %s", h.Host, p.What)
				}
			}
			if h.Host == Copilot && len(opts.Deny) > 0 {
				if p.Check([]byte(Decide(p.Input, HookOptions{Deny: opts.Deny}))) == nil {
					t.Error("copilot: a reply in Claude Code's format passes")
				}
			}
		}
	}
	if cmd, err := InstalledHook(t.TempDir(), Claude, claudeSettings); cmd != "" || err != nil {
		t.Errorf("not wired: %q %v", cmd, err)
	}
	broken := t.TempDir()
	write(t, broken, codexHooks, "{")
	if _, err := InstalledHook(broken, Codex, codexHooks); err == nil {
		t.Error("a broken hooks file reads")
	}
}

func TestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home", RecordFile)
	r, err := LoadRecord(path)
	if err != nil || len(r.Projects) != 0 {
		t.Fatal(r, err)
	}
	r.Note(false, "/p", Detect, []string{".codex"})
	r.Note(false, "/p", All, []string{".kiro/settings", ".codex"})
	r.Note(true, "/h", Detect, nil)
	if err := r.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := LoadRecord(path)
	if err != nil || back.Projects["/p"].Mode != All || !slices.Equal(back.Projects["/p"].Dirs, []string{".codex", ".kiro/settings"}) {
		t.Fatalf("%+v %v", back, err)
	}
	if w := back.Forget(false, "/p"); len(w.Dirs) != 2 {
		t.Errorf("forgot %+v", w)
	}
	back.Forget(true, "/h")
	if err := back.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("an empty record is not removed")
	}
}

func TestInstallGlobal(t *testing.T) {
	home := t.TempDir()
	write(t, home, ".codex/config.toml", "model = \"o3\"\n")
	write(t, home, editorStorage("kilocode.kilo")[1]+"/other.json", "{}")
	r, err := InstallGlobal(home, GlobalOptions{Mode: Detect, Present: PresentAt(home)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Wired, []string{Codex, Kilo}) {
		t.Errorf("wired %v", r.Wired)
	}
	if got := read(t, home, ".codex/config.toml"); got != "model = \"o3\"\n\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n" {
		t.Errorf("codex %q", got)
	}
	if !exists(home, editorStorage("kilocode.kilo")[1]+"/mcp_settings.json") {
		t.Error("kilo code's settings not written")
	}
	r, err = InstallGlobal(home, GlobalOptions{Mode: All})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, home, ".copilot/mcp-config.json"); !strings.Contains(got, `"type": "local"`) || !strings.Contains(got, `"tools": [`) {
		t.Errorf("copilot %s", got)
	}
	for _, f := range []string{".cursor/mcp.json", ".gemini/settings.json", ".config/opencode/opencode.json", ".codeium/mcp_config.json", zedHomeDir() + "/settings.json", ".kiro/settings/mcp.json"} {
		if !exists(home, f) {
			t.Errorf("%s not written", f)
		}
	}
	if !slices.Contains(r.Notes, ClaudeUserNote) || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, Cline+": no editor") }) {
		t.Errorf("notes %v", r.Notes)
	}
	if _, err := InstallGlobal("", GlobalOptions{Mode: All}); err == nil {
		t.Error("no home")
	}
}

// snapshot is every file (with its bytes) and directory under root.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for k, v := range before {
		if a, ok := after[k]; !ok {
			t.Errorf("%s: %s is gone", what, k)
		} else if a != v {
			t.Errorf("%s: %s changed:\n%q\nwas\n%q", what, k, a, v)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			t.Errorf("%s: %s is left behind: %q", what, k, after[k])
		}
	}
}

// Every host, project and home: installing then removing leaves both trees as they were, byte
// for byte (the project's JSON files are in the two-space form agents write).
func TestRemoveRestoresTheTree(t *testing.T) {
	root := t.TempDir()
	write(t, root, GuideFile, "# Mine\n\nrules\n")
	write(t, root, claudeMD, "# Mine\nrules\n")
	write(t, root, claudeSettings, "{\n  \"model\": \"x\",\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\n        \"matcher\": \"Edit\",\n        \"hooks\": [\n          {\n            \"type\": \"command\",\n            \"command\": \"lint\"\n          }\n        ]\n      }\n    ]\n  }\n}\n")
	write(t, root, codexConfig, "# my codex\nmodel = \"o3\"\n\n[mcp_servers.docs]\ncommand = \"docs\" # mine\n")
	write(t, root, zedSettings, "{\n  \"tab_size\": 2\n}\n")
	write(t, root, ".github/workflows/ci.yml", "on: push\n")
	write(t, root, geminiSettings, "{\n  \"context\": {\n    \"fileName\": \"NOTES.md\"\n  }\n}\n")
	if err := os.MkdirAll(filepath.Join(root, ".kiro"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)
	o := Options{Mode: All, Caps: Caps{Rename: true}, Packs: []Pack{javaLike()}}
	r, err := Install(root, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Wired) != len(Hosts) {
		t.Fatalf("wired %v", r.Wired)
	}
	for _, d := range []string{".cursor", ".github/hooks", ".kiro/steering", ".continue/mcpServers"} {
		if !slices.Contains(r.Dirs, d) {
			t.Errorf("created dirs %v lack %s", r.Dirs, d)
		}
	}
	if slices.Contains(r.Dirs, ".kiro") || slices.Contains(r.Dirs, ".github") {
		t.Errorf("dirs that were there are not jk's: %v", r.Dirs)
	}
	if _, err := Remove(root, o.Caps, o.Packs, r.Dirs...); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "project", before, snapshot(t, root))

	home := t.TempDir()
	write(t, home, ".codex/config.toml", "model = \"o3\"\n")
	write(t, home, ".cursor/mcp.json", "{\n  \"mcpServers\": {\n    \"other\": {\n      \"command\": \"o\"\n    }\n  }\n}\n")
	if err := os.MkdirAll(filepath.Join(home, editorStorage("saoudrizwan.claude-dev")[1]), 0o755); err != nil {
		t.Fatal(err)
	}
	before = snapshot(t, home)
	g, err := InstallGlobal(home, GlobalOptions{Mode: All})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(g.Wired, Cline) || !slices.Contains(g.Dirs, ".copilot") {
		t.Errorf("global wired %v dirs %v", g.Wired, g.Dirs)
	}
	if _, err := RemoveGlobal(home, g.Dirs...); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "home", before, snapshot(t, home))
}
