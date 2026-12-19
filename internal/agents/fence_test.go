package agents

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
)

// olderWiring is root wired for Claude Code by this jk, then made an earlier form's: a marker of
// no form, and .mcp.json's jk entry of other arguments.
func olderWiring(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, Options{Mode: Detect}); err != nil {
		t.Fatal(err)
	}
	write(t, root, GuideFile, strings.Replace(read(t, root, GuideFile), Begin, BeginPrefix+" -->", 1))
	write(t, root, mcpJSON, "{\n\t\"mcpServers\": {\n\t\t\"jk\": {\n\t\t\t\"command\": \"jk\",\n\t\t\t\"args\": [\n\t\t\t\t\"serve\"\n\t\t\t]\n\t\t}\n\t}\n}\n")
}

// A job's regeneration reads the marker again right before each write lands: what another jk
// wrote between its first read and the rename decides (W1). A newer jk's marker appearing just
// before AGENTS.md's write, or just before a later file's, leaves everything as the newer jk has
// it, with a fact; one of this form (another job of this jk) is nothing to do, and nothing said.
func TestRegenerateReadsTheMarkerBeforeEachWrite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		at     string // the file whose write the other jk's marker lands before
		marker string
		fact   string
	}{
		{"a newer jk before AGENTS.md", GuideFile, BeginAt(release.Form + 1), "newer than this jk's"},
		{"a newer jk before .mcp.json", mcpJSON, BeginAt(release.Form + 1), "newer than this jk's"},
		{"this form's job before AGENTS.md", GuideFile, Begin, ""},
		{"markers taken out before .mcp.json", mcpJSON, "", "taken out meanwhile"},
		{"no other jk", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			heldMCP := read(t, root, mcpJSON)
			done := false
			SetBeforeWrite(func(path string, _ []byte) error {
				if done || tc.at == "" || filepath.Base(path) != filepath.Base(tc.at) {
					return nil
				}
				done = true
				text := "# AGENTS.md\n\nmine\n"
				if tc.marker != "" {
					text = "# AGENTS.md\n\n" + tc.marker + "\nthe other jk's\n" + End + "\n"
				}
				return os.WriteFile(filepath.Join(root, GuideFile), []byte(text), 0o644)
			})
			defer SetBeforeWrite(nil)
			r, err := Regenerate(root, Caps{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			guide := read(t, root, GuideFile)
			if tc.at == "" {
				if form, _ := GuideForm(guide); form != release.Form || !slices.ContainsFunc(r.Changes, func(c FileChange) bool { return c.File == mcpJSON }) {
					t.Fatalf("no race: form %d, changes %v", form, r.Changes)
				}
				return
			}
			if strings.Contains(guide, "## JumpKick") && tc.marker != Begin {
				t.Errorf("AGENTS.md was written over the other jk's:\n%s", guide)
			}
			if len(r.Changes) != 0 {
				t.Errorf("changes %v named, though the other jk's write stands", r.Changes)
			}
			if tc.at == GuideFile && read(t, root, mcpJSON) != heldMCP {
				t.Errorf(".mcp.json was written after AGENTS.md was left:\n%s", read(t, root, mcpJSON))
			}
			if tc.fact == "" && len(r.Facts) > 0 || tc.fact != "" && (len(r.Facts) != 1 || !strings.Contains(r.Facts[0], tc.fact)) {
				t.Errorf("facts %q, want %q", r.Facts, tc.fact)
			}
		})
	}
}

// What a job leaves on purpose, each a fact and nothing written: markers that are not one pair
// (two begins, a begin without its end, the end first, a marker quoted in a code block), a form
// that is not a non-negative integer, a newer form, and a file that links out of the project
// (W5-W7). jk agents, asked, still reports the markers' fault as an error.
func TestRegenerateLeavesWhatIsNotJksToTouch(t *testing.T) {
	section := "x\n"
	for _, tc := range []struct {
		name, guide, fact string
	}{
		{"two begins", "# A\n\n" + BeginPrefix + " -->\n" + BeginPrefix + " -->\n" + End + "\n", "holds 2"},
		{"a begin without its end", "# A\n\n" + BeginPrefix + " -->\n" + section, "holds 1 " + BeginPrefix + " --> and 0"},
		{"the end first", "# A\n\n" + End + "\n" + BeginPrefix + " -->\n", "before"},
		{"a marker quoted in a code block", "# A\n\n" + BeginPrefix + " -->\n" + section + End + "\n\n```\n" + BeginPrefix + " -->\n```\n", "quotes jk's marker at line 8"},
		{"a marker inside a line", "# A\n\nsee `" + BeginPrefix + " -->`\n", "quotes jk's marker at line 3"},
		{"form=abc", "# A\n\n" + BeginPrefix + " form=abc -->\n" + section + End + "\n", `names form "abc"`},
		{"form=", "# A\n\n" + BeginPrefix + " form= -->\n" + section + End + "\n", `names form ""`},
		{"form=-3", "# A\n\n" + BeginPrefix + " form=-3 -->\n" + section + End + "\n", `names form "-3"`},
		{"form=2.1", "# A\n\n" + BeginPrefix + " form=2.1 -->\n" + section + End + "\n", `names form "2.1"`},
		{"a newer form", "# A\n\n" + BeginAt(release.Form+1) + "\n" + section + End + "\n", "newer than this jk's"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, GuideFile, tc.guide)
			r, err := Regenerate(root, Caps{}, nil)
			if err != nil || len(r.Changes) != 0 || len(r.Facts) != 1 || !strings.Contains(r.Facts[0], tc.fact) || strings.Contains(r.Facts[0], GuideFile+": "+GuideFile) {
				t.Errorf("regenerate: %v %v %q, want one fact saying %q", err, r.Changes, r.Facts, tc.fact)
			}
			if got := read(t, root, GuideFile); got != tc.guide {
				t.Errorf("AGENTS.md changed:\n%s", got)
			}
		})
	}
	// An AGENTS.md, or a settings file, that links to a file outside the project.
	outsideDir := t.TempDir()
	for _, rel := range []string{GuideFile, mcpJSON} {
		root := t.TempDir()
		olderWiring(t, root)
		target := filepath.Join(outsideDir, strings.ReplaceAll(rel, "/", "_"))
		if err := os.WriteFile(target, []byte(read(t, root, rel)), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Remove(filepath.Join(root, rel))
		if err := os.Symlink(target, filepath.Join(root, rel)); err != nil {
			t.Skip("no symlinks here")
		}
		held, _ := os.ReadFile(target)
		r, err := Regenerate(root, Caps{}, nil)
		if err != nil || len(r.Facts) != 1 || !strings.Contains(r.Facts[0], rel+" is a symlink to a file outside the project") {
			t.Errorf("%s out of the project: %v %q", rel, err, r.Facts)
		}
		if got, _ := os.ReadFile(target); string(got) != string(held) {
			t.Errorf("%s: the file outside was written:\n%s", rel, got)
		}
		if rel == mcpJSON && !slices.ContainsFunc(r.Changes, func(c FileChange) bool { return c.File == GuideFile }) {
			t.Errorf("AGENTS.md was not regenerated beside the linked .mcp.json: %v", r.Changes)
		}
	}
}

// jk agents, asked, reports a fault of the markers as an error, and names no file twice.
func TestInstallReportsMalformedMarkers(t *testing.T) {
	root := t.TempDir()
	write(t, root, GuideFile, "# A\n\n```\n"+BeginPrefix+" -->\n```\n")
	_, err := Install(root, Options{Mode: None})
	if err == nil || !strings.Contains(err.Error(), "quotes jk's marker at line 4") || strings.Contains(err.Error(), GuideFile+": "+GuideFile) {
		t.Errorf("install: %v", err)
	}
}

// Regeneration keeps a JSON file's own layout (W4): tabs stay tabs, CRLF stays CRLF, four spaces
// stay four, and an earlier jk's server entry is brought to this jk's in place, a few lines.
func TestRegenerateKeepsTheFilesLayout(t *testing.T) {
	for _, tc := range []struct {
		name, indent, nl string
	}{
		{"tabs", "\t", "\n"},
		{"four spaces, CRLF", "    ", "\r\n"},
		{"two spaces", "  ", "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			in := func(s string) string {
				return strings.ReplaceAll(strings.ReplaceAll(s, "\t", tc.indent), "\n", tc.nl)
			}
			before := in("{\n\t\"mcpServers\": {\n\t\t\"other\": {\n\t\t\t\"command\": \"o\"\n\t\t},\n\t\t\"jk\": {\n\t\t\t\"command\": \"jk\",\n\t\t\t\"args\": [\n\t\t\t\t\"serve\"\n\t\t\t]\n\t\t}\n\t}\n}\n")
			write(t, root, mcpJSON, before)
			if _, err := Regenerate(root, Caps{}, nil); err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(before, "\"serve\"", "\"mcp\"", 1)
			if got := read(t, root, mcpJSON); got != want {
				t.Errorf(".mcp.json:\n%q\nwant\n%q", got, want)
			}
		})
	}
	// Adding one rule to a tab-indented settings file is a one-line diff.
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, Options{Mode: Detect}); err != nil {
		t.Fatal(err)
	}
	set := strings.ReplaceAll(read(t, root, claudeSettings), "  ", "\t")
	rule := "\t\t\t\"Bash(jk build *)\",\n"
	if !strings.Contains(set, rule) {
		t.Fatalf("settings lack %q:\n%s", rule, set)
	}
	write(t, root, claudeSettings, strings.Replace(set, rule, "", 1))
	write(t, root, GuideFile, strings.Replace(read(t, root, GuideFile), Begin, BeginPrefix+" -->", 1))
	if _, err := Regenerate(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, claudeSettings); got != set {
		t.Errorf("settings after regeneration:\n%s\nwant\n%s", got, set)
	}
}

// jk agents, asked, also reads the marker again before each write: a newer jk's section written
// meanwhile stops it, with an error naming the newer form, and the newer section stays.
func TestInstallStopsAtANewerSectionWrittenMeanwhile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	newer := "# AGENTS.md\n\n" + BeginAt(release.Form+1) + "\nthe other jk's\n" + End + "\n"
	done := false
	SetBeforeWrite(func(path string, _ []byte) error {
		if done || filepath.Base(path) != GuideFile {
			return nil
		}
		done = true
		return os.WriteFile(filepath.Join(root, GuideFile), []byte(newer), 0o644)
	})
	defer SetBeforeWrite(nil)
	_, err := Install(root, Options{Mode: Detect})
	if err == nil || !strings.Contains(err.Error(), "newer than this jk's") {
		t.Errorf("install: %v", err)
	}
	if got := read(t, root, GuideFile); got != newer {
		t.Errorf("AGENTS.md:\n%s", got)
	}
}
