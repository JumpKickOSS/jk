package agents

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile/osfiletest"
)

// symlink makes root/rel a link to target (relative to the link's directory), skipping where the
// platform will not (Windows without the privilege).
func symlink(t *testing.T, root, target, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.FromSlash(target), p); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
}

func isLink(t *testing.T, root, rel, target string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	got, err := os.Readlink(p)
	if err != nil {
		t.Errorf("%s is no longer a symlink: %v", rel, err)
		return
	}
	if filepath.ToSlash(got) != target {
		t.Errorf("%s -> %s, want -> %s", rel, got, target)
	}
}

// A repository that links its agents files to one another (sentry-go commits CLAUDE.md ->
// AGENTS.md) keeps the links: jk writes through a link to its target once and never copies the
// guide into a second file.
func TestInstallKeepsAgentsSymlinks(t *testing.T) {
	o := Options{Mode: All, Packs: []Pack{javaLike()}}
	for _, tc := range []struct {
		name       string
		file, link string // the regular file, and the link to it
	}{
		{"CLAUDE.md -> AGENTS.md", GuideFile, claudeMD},
		{"AGENTS.md -> CLAUDE.md", claudeMD, GuideFile},
		{"GEMINI.md -> AGENTS.md", GuideFile, "GEMINI.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, tc.file, "# Mine\n\nrules\n")
			symlink(t, root, tc.file, tc.link)
			r, err := Install(root, o)
			if err != nil {
				t.Fatal(err)
			}
			isLink(t, root, tc.link, tc.file)
			text := read(t, root, tc.file)
			if strings.Count(text, BeginPrefix) != 1 || !strings.Contains(text, "rules\n") {
				t.Errorf("%s:\n%s", tc.file, text)
			}
			if strings.Contains(text, importLine) {
				t.Errorf("the guide imports itself:\n%s", text)
			}
			if tc.link == "GEMINI.md" {
				if g := read(t, root, geminiSettings); strings.Contains(g, `"AGENTS.md"`) {
					t.Errorf("Gemini would read the guide twice (GEMINI.md is AGENTS.md):\n%s", g)
				}
			}
			for _, n := range r.Notes {
				if strings.HasPrefix(n, "Left ") {
					t.Errorf("note: %s", n)
				}
			}
			if again, err := Install(root, o); err != nil || len(again.Changes) != 0 {
				t.Errorf("a second install changed %v (%v)", again.Changes, err)
			}
			if _, err := Remove(root, o.Caps, o.Packs); err != nil {
				t.Fatal(err)
			}
			isLink(t, root, tc.link, tc.file)
			if got := read(t, root, tc.file); got != "# Mine\n\nrules\n" {
				t.Errorf("%s after remove: %q", tc.file, got)
			}
		})
	}
}

// A merged file (an MCP registration, a host's settings) that is a link, as a dotfiles checkout
// makes them, is edited in its target; a removal that leaves it empty keeps the link.
func TestMergedFileThroughSymlink(t *testing.T) {
	root := t.TempDir()
	write(t, root, "shared/mcp.json", `{"mcpServers":{"other":{"command":"o"}}}`)
	symlink(t, root, "shared/mcp.json", mcpJSON)
	write(t, root, "shared/codex.toml", "model = \"x\"\n")
	symlink(t, root, "../shared/codex.toml", codexConfig)
	o := Options{Mode: All, Caps: Caps{}, Packs: nil}
	if _, err := Install(root, o); err != nil {
		t.Fatal(err)
	}
	isLink(t, root, mcpJSON, "shared/mcp.json")
	isLink(t, root, codexConfig, "../shared/codex.toml")
	if s := read(t, root, "shared/mcp.json"); !strings.Contains(s, `"other"`) || !strings.Contains(s, `"jk"`) {
		t.Errorf("target: %s", s)
	}
	if s := read(t, root, "shared/codex.toml"); !strings.Contains(s, "model") || !strings.Contains(s, "mcp_servers.jk") {
		t.Errorf("target: %s", s)
	}
	// Only jk's server in a linked file: the removal empties the target, the link stays.
	write(t, root, "shared/mcp.json", `{"mcpServers":{"jk":{"command":"jk","args":["mcp"]}}}`)
	if _, err := Remove(root, o.Caps, o.Packs); err != nil {
		t.Fatal(err)
	}
	isLink(t, root, mcpJSON, "shared/mcp.json")
	if s := read(t, root, "shared/mcp.json"); strings.Contains(s, `"jk"`) {
		t.Errorf("target after remove: %s", s)
	}
	// A target with a byte-order mark and CRLF lines keeps both when it is emptied.
	write(t, root, "shared/mcp.json", "\ufeff{\r\n  \"mcpServers\": {\r\n    \"jk\": {\r\n      \"command\": \"jk\",\r\n      \"args\": [\"mcp\"]\r\n    }\r\n  }\r\n}\r\n")
	if _, err := Remove(root, o.Caps, o.Packs); err != nil {
		t.Fatal(err)
	}
	isLink(t, root, mcpJSON, "shared/mcp.json")
	if s := read(t, root, "shared/mcp.json"); s != "\ufeff{}\r\n" {
		t.Errorf("a marked target after remove: %q", s)
	}
}

// A link whose target is reached through a linked directory (a junction on Windows) is written
// through to that target.
func TestMergedFileThroughALinkedDirectory(t *testing.T) {
	root, shared := t.TempDir(), t.TempDir()
	write(t, shared, "mcp.json", `{"mcpServers":{"other":{"command":"o"}}}`)
	osfiletest.DirLink(t, shared, filepath.Join(root, "shared"))
	symlink(t, root, "shared/mcp.json", mcpJSON)
	if _, err := Install(root, Options{Mode: All}); err != nil {
		t.Fatal(err)
	}
	isLink(t, root, mcpJSON, "shared/mcp.json")
	if s := read(t, shared, "mcp.json"); !strings.Contains(s, `"other"`) || !strings.Contains(s, `"jk"`) {
		t.Errorf("target: %s", s)
	}
}

// A rule file jk owns that the project made a link is the project's: jk would otherwise replace
// the target's text with its own. It is left alone, with a note.
func TestOwnedRuleSymlinkLeftAlone(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docs/rules.md", "project rules\n")
	symlink(t, root, "../../docs/rules.md", cursorRulesF)
	r, err := Install(root, Options{Mode: All})
	if err != nil {
		t.Fatal(err)
	}
	isLink(t, root, cursorRulesF, "../../docs/rules.md")
	if read(t, root, "docs/rules.md") != "project rules\n" {
		t.Errorf("the link's target was rewritten: %q", read(t, root, "docs/rules.md"))
	}
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "Left "+cursorRulesF+" alone") }) {
		t.Errorf("no note on the link: %v", r.Notes)
	}
	if _, err := Remove(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	isLink(t, root, cursorRulesF, "../../docs/rules.md")
}
