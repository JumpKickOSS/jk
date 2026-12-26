package agents

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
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
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginPrefix+" -->"))
	write(t, root, mcpJSON, "{\n\t\"mcpServers\": {\n\t\t\"jk\": {\n\t\t\t\"command\": \"jk\",\n\t\t\t\"args\": [\n\t\t\t\t\"serve\"\n\t\t\t]\n\t\t}\n\t}\n}\n")
}

// A job's regeneration reads the marker again right before each write lands: what another jk
// wrote between its first read and the rename decides (W1). A newer jk's marker appearing just
// before a file's write, AGENTS.md's (the last) or another's, leaves the rest as the newer jk has
// it, with a fact; one of this form (another job of this jk) is nothing to do, and nothing said.
// The files written before it are this form's, and none is named.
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
			landing = func(path string) {
				if done || tc.at == "" || filepath.Base(path) != filepath.Base(tc.at) {
					return
				}
				done = true
				text := "# AGENTS.md\n\nmine\n"
				if tc.marker != "" {
					text = "# AGENTS.md\n\n" + tc.marker + "\nthe other jk's\n" + End + "\n"
				}
				if err := os.WriteFile(filepath.Join(root, GuideFile), []byte(text), 0o644); err != nil {
					t.Error(err)
				}
			}
			defer func() { landing = nil }()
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
			if tc.at == mcpJSON && read(t, root, mcpJSON) != heldMCP {
				t.Errorf(".mcp.json was written after the marker moved:\n%s", read(t, root, mcpJSON))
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
		if err != nil || len(r.Facts) != 1 || !strings.Contains(r.Facts[0], rel+" leads outside the project through a symlink") {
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

// jk agents, asked, reads the markers as it always did (one begin, one end, in that order:
// span), reports a fault of them as an error naming no file twice, and refuses a form no jk
// writes, naming its line; an indented marker, or a stray fence above the section, is no fault.
func TestInstallReadsTheMarkers(t *testing.T) {
	section := "x\n" + End + "\n"
	for _, tc := range []struct {
		name, guide, err string
	}{
		{"a begin without its end", "# A\n\n```\n" + BeginPrefix + " -->\n```\n", "holds 1 " + BeginPrefix + " --> and 0"},
		{"the end first names the file's begin", "# A\n\n" + End + "\n" + BeginPrefix + " form=0 -->\n", "has " + End + " before " + BeginPrefix + " form=0 -->"},
		{"form=abc", "# A\n\n" + BeginPrefix + " form=abc -->\n" + section, `begin marker at line 3 names form "abc", which no jk writes: fix it by hand`},
		{"form=01", "# A\n\n" + BeginPrefix + " form=01 -->\n" + section, `names form "01"`},
		{"a newer form", "# A\n\n" + BeginAt(release.Form+1) + "\n" + section, "newer than this jk's"},
		{"an indented marker", "# A\n\n  " + BeginPrefix + " -->\n" + section, ""},
		{"an unclosed fence above", "# A\n\n~~~\nnotes\n\n" + BeginPrefix + " -->\n" + section, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, GuideFile, tc.guide)
			_, err := Install(root, Options{Mode: None})
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err) || strings.Contains(err.Error(), GuideFile+": "+GuideFile)) {
				t.Fatalf("install: %v, want %q", err, tc.err)
			}
			got := read(t, root, GuideFile)
			if tc.err != "" && got != tc.guide {
				t.Errorf("AGENTS.md changed:\n%s", got)
			}
			if form, _ := GuideForm(got); tc.err == "" && form != release.Form {
				t.Errorf("AGENTS.md not brought to this form:\n%s", got)
			}
		})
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
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginPrefix+" -->"))
	if _, err := Regenerate(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, claudeSettings); got != set {
		t.Errorf("settings after regeneration:\n%s\nwant\n%s", got, set)
	}
}

// jk agents, asked, also reads the marker again before each write: a newer jk's section written
// meanwhile stops it, with an error naming the newer form, and the newer section stays.
// Before AGENTS.md's write or a later file's, both are reported as the error (N25).
func TestInstallStopsAtANewerSectionWrittenMeanwhile(t *testing.T) {
	for _, at := range []string{GuideFile, mcpJSON} {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		newer := "# AGENTS.md\n\n" + BeginAt(release.Form+1) + "\nthe other jk's\n" + End + "\n"
		done := false
		landing = func(path string) {
			if done || filepath.Base(path) != filepath.Base(at) {
				return
			}
			done = true
			if err := os.WriteFile(filepath.Join(root, GuideFile), []byte(newer), 0o644); err != nil {
				t.Error(err)
			}
		}
		_, err := Install(root, Options{Mode: Detect})
		landing = nil
		if err == nil || !strings.Contains(err.Error(), "newer than this jk's") {
			t.Errorf("%s: install: %v", at, err)
		}
		if got := read(t, root, GuideFile); got != newer {
			t.Errorf("%s: AGENTS.md:\n%s", at, got)
		}
		if at == mcpJSON && exists(root, mcpJSON) {
			t.Errorf(".mcp.json written after the newer section")
		}
	}
}

// All or nothing (X1): a file the regeneration cannot read as it expects leaves every file and the
// form as they were, and the error names it; jk agents, asked, writes the rest but stamps no form
// the files do not all carry.
func TestRegenerateIsAllOrNothing(t *testing.T) {
	for _, tc := range []struct{ name, mcp, why string }{
		{"a comment", "{\n  // mine\n  \"mcpServers\": {\"jk\": {\"command\": \"jk\", \"args\": [\"serve\"]}}\n}\n", "not strict JSON"},
		{"a trailing comma", "{\"mcpServers\": {\"jk\": {\"command\": \"jk\", \"args\": [\"serve\"]},}}\n", "not strict JSON"},
		{"a key twice", "{\"mcpServers\": {\"jk\": {\"command\": \"jk\", \"args\": [\"serve\"]}}, \"mcpServers\": {}}\n", "twice"},
		{"an array", "[{\"jk\": 1}]\n", "not a JSON object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			write(t, root, mcpJSON, tc.mcp)
			guide := read(t, root, GuideFile)
			settings := read(t, root, claudeSettings)
			r, err := Regenerate(root, Caps{}, nil)
			if err == nil || !strings.Contains(err.Error(), mcpJSON) || !strings.Contains(err.Error(), tc.why) || len(r.Changes) != 0 {
				t.Fatalf("regenerate: %v %v", err, r.Changes)
			}
			if read(t, root, GuideFile) != guide || read(t, root, claudeSettings) != settings || read(t, root, mcpJSON) != tc.mcp {
				t.Error("a file was written")
			}
			// jk agents, asked: the rest written, the file it left noted, the marker kept at the
			// form it had.
			if r, err := Install(root, Options{Mode: Detect}); err != nil || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "Left "+mcpJSON+" alone") }) {
				t.Errorf("install: %v %q", err, r.Notes)
			}
			if m := ReadMarker(root); m.Form != 0 || !m.Wired {
				t.Errorf("install stamped form %d with %s left behind", m.Form, mcpJSON)
			}
		})
	}
	// A fresh install with a file it cannot read: the section, at form 0.
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, mcpJSON, "{,}")
	if r, err := Install(root, Options{Mode: Detect}); err != nil || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "Left "+mcpJSON+" alone") }) {
		t.Errorf("install: %v %q", err, r.Notes)
	}
	if m := ReadMarker(root); m.Form != 0 || !m.Wired {
		t.Errorf("fresh install stamped form %d", m.Form)
	}
}

// A directory on the way that links out of the project leaves its files (X2).
func TestRegenerateLeavesADirectoryLinkingOut(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	olderWiring(t, root)
	if err := os.Rename(filepath.Join(root, ".claude"), filepath.Join(elsewhere, "claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "claude"), filepath.Join(root, ".claude")); err != nil {
		t.Skip("no symlinks here")
	}
	held, _ := os.ReadFile(filepath.Join(elsewhere, "claude", "settings.json"))
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil || !slices.ContainsFunc(r.Facts, func(f string) bool { return strings.Contains(f, claudeSettings+" leads outside the project") }) {
		t.Errorf("regenerate: %v %q", err, r.Facts)
	}
	if got, _ := os.ReadFile(filepath.Join(elsewhere, "claude", "settings.json")); string(got) != string(held) {
		t.Error("written through the directory link")
	}
}

// While another holder has the regeneration's lock, a job leaves the wiring to it (X7).
func TestRegenerateLeavesItToAnotherHolder(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	unlock, ok := LockRegeneration(root)
	if !ok {
		t.Fatal("lock not taken")
	}
	wait := regenerationWait
	regenerationWait = 30 * time.Millisecond
	r, err := Regenerate(root, Caps{}, nil)
	regenerationWait = wait
	unlock()
	if err != nil || len(r.Changes) != 0 || !slices.Contains(r.Facts, BusyFact) {
		t.Errorf("regenerate while locked: %v %v %q", err, r.Changes, r.Facts)
	}
	if r, err := Regenerate(root, Caps{}, nil); err != nil || len(r.Changes) == 0 {
		t.Errorf("regenerate after: %v %v", err, r.Changes)
	}
}

// A job that waited for the lock reads the marker again under it: what the holder left decides,
// not what the job read before it waited (M8). A holder that brought the wiring to this form, or
// took jk's markers out, leaves the waiting job nothing to do and nothing to say, even with a
// file beside it that no longer takes a write.
func TestTheMarkerIsReadAgainUnderTheLock(t *testing.T) {
	noPermissions(t)
	for _, tc := range []struct {
		name   string
		holder func(t *testing.T, root string)
	}{
		{"the holder wrote this form", func(t *testing.T, root string) {
			write(t, root, GuideFile, strings.Replace(read(t, root, GuideFile), BeginPrefix+" -->", Begin, 1))
		}},
		{"the holder took the markers out", func(t *testing.T, root string) {
			write(t, root, GuideFile, "# notes\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			unlock, ok := LockRegeneration(root)
			if !ok {
				t.Fatal("lock not taken")
			}
			type answer struct {
				r   Result
				err error
			}
			done := make(chan answer, 1)
			go func() {
				r, err := Regenerate(root, Caps{}, nil)
				done <- answer{r, err}
			}()
			time.Sleep(100 * time.Millisecond) // the job has read the older marker and waits
			tc.holder(t, root)
			settings := filepath.Join(root, claudeSettings)
			if err := os.Chmod(settings, 0o444); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(settings, 0o644)
			guide := read(t, root, GuideFile)
			unlock()
			a := <-done
			if a.err != nil || len(a.r.Changes) != 0 || len(a.r.Facts) != 0 {
				t.Errorf("regenerate after the holder: %v %v %q", a.err, a.r.Changes, a.r.Facts)
			}
			if read(t, root, GuideFile) != guide {
				t.Error("AGENTS.md changed after the holder")
			}
		})
	}
}

// AGENTS.md, whose marker names the form of every file beside it, is written last, by a job and
// by jk agents (Y1).
func TestTheMarkerIsWrittenLast(t *testing.T) {
	for _, name := range []string{"regenerate", "install"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			var order []string
			SetBeforeWrite(func(path string, _ []byte) (func(), error) {
				order = append(order, filepath.Base(path))
				return nil, nil
			})
			defer SetBeforeWrite(nil)
			var err error
			if name == "regenerate" {
				_, err = Regenerate(root, Caps{}, nil)
			} else {
				_, err = Install(root, Options{Mode: Detect})
			}
			if err != nil || len(order) < 2 || order[len(order)-1] != GuideFile || slices.Index(order, GuideFile) != len(order)-1 {
				t.Errorf("%v: written in the order %v", err, order)
			}
		})
	}
}

// Of a JSON file only what jk changes is spelled anew: every other string comes back as the file
// spelled it (escapes, a lone surrogate), and a file with no final newline gets none (X8, N7).
func TestRegenerateKeepsTheFilesSpelling(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	before := "{\n  \"mcpServers\": {\n    \"o\": {\n      \"command\": \"caf\\u00e9/\\u003cx\\ud83d\",\n      \"args\": [\n        \"\\u0041\"\n      ]\n    },\n    \"jk\": {\n      \"command\": \"jk\",\n      \"args\": [\n        \"serve\"\n      ]\n    }\n  }\n}"
	write(t, root, mcpJSON, before)
	if _, err := Regenerate(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, mcpJSON), strings.Replace(before, `"serve"`, `"mcp"`, 1); got != want {
		t.Errorf(".mcp.json:\n%s\nwant\n%s", got, want)
	}
}

// A JSON file that begins with a UTF-8 byte-order mark (Visual Studio and Notepad write one) is
// edited as any other, and keeps its mark: the regeneration and jk agents change only jk's entry,
// every other token spelled as the file spelled it, and the edit reads back as the file did. A
// mark anywhere else is no JSON.
func TestAByteOrderMarkIsKept(t *testing.T) {
	const bom = "\ufeff"
	before := bom + "{\r\n\t\"mcpServers\": {\r\n\t\t\"o\": {\r\n\t\t\t\"command\": \"caf\\u00e9/\\u003cx\"\r\n\t\t},\r\n\t\t\"jk\": {\r\n\t\t\t\"command\": \"jk\",\r\n\t\t\t\"args\": [\r\n\t\t\t\t\"serve\"\r\n\t\t\t]\r\n\t\t}\r\n\t}\r\n}\r\n"
	want := strings.Replace(before, `"serve"`, `"mcp"`, 1)
	for _, how := range []string{"regenerate", "jk agents"} {
		t.Run(how, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			write(t, root, mcpJSON, before)
			var err error
			if how == "regenerate" {
				var r Result
				r, err = Regenerate(root, Caps{}, nil)
				if form, _ := GuideForm(read(t, root, GuideFile)); err == nil && (form != release.Form || len(r.Facts) != 0) {
					t.Errorf("form %d, facts %q", form, r.Facts)
				}
			} else {
				_, err = Install(root, Options{Mode: Detect})
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := read(t, root, mcpJSON); got != want {
				t.Errorf(".mcp.json:\n%q\nwant\n%q", got, want)
			}
		})
	}
	// Codex's TOML: jk's table added, brought to this jk's, and taken out again, the mark at the start.
	toml := t.TempDir()
	mine := bom + "model = \"o3\"\r\n"
	write(t, toml, codexConfig, mine)
	for _, step := range []struct {
		before func(string) string
		remove bool
		want   string
	}{
		{nil, false, mine + "\r\n[mcp_servers.jk]\r\ncommand = \"jk\"\r\nargs = [\"mcp\"]\r\n"},
		{func(s string) string { return strings.Replace(s, `"mcp"`, `"serve"`, 1) }, false, mine + "\r\n[mcp_servers.jk]\r\ncommand = \"jk\"\r\nargs = [\"mcp\"]\r\n"},
		{nil, true, mine},
	} {
		if step.before != nil {
			write(t, toml, codexConfig, step.before(read(t, toml, codexConfig)))
		}
		if _, err := mergeTOMLServer(writer{}, toml, codexConfig, step.remove); err != nil || read(t, toml, codexConfig) != step.want {
			t.Errorf("Codex's config: %v\n%q\nwant\n%q", err, read(t, toml, codexConfig), step.want)
		}
		if tomlHoldsJK([]byte(read(t, toml, codexConfig))) == step.remove {
			t.Errorf("jk's table read as %v", step.remove)
		}
	}
	// The settings file with a mark: one rule added back is a one-line diff, the mark kept.
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, Options{Mode: Detect}); err != nil {
		t.Fatal(err)
	}
	set := bom + read(t, root, claudeSettings)
	rule := "      \"Bash(jk build *)\",\n"
	if !strings.Contains(set, rule) {
		t.Fatalf("settings lack %q:\n%s", rule, set)
	}
	write(t, root, claudeSettings, strings.Replace(set, rule, "", 1))
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginPrefix+" -->"))
	if _, err := Regenerate(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, claudeSettings); got != set {
		t.Errorf("settings after regeneration:\n%q\nwant\n%q", got, set)
	}
	// The net under the writer holds for a marked file: an edit that changes more is refused.
	if err := verifyJSON([]byte(bom+`{"a":1,"jk":2}`), []byte(bom+"{\n  \"a\": 2\n}\n"), func(o *object) error { o.del("jk"); return nil }); err == nil {
		t.Error("an edit of a marked file that changes more was taken")
	}
	if _, err := parseObject([]byte(`{"a":` + bom + `1}`)); err == nil {
		t.Error("a mark inside the value read as JSON")
	}
}

// An entry whose command is written as an array (opencode) keeps its program and takes this jk's
// arguments; the person's other keys stay (N9, X4).
func TestPutServerKeepsTheProgram(t *testing.T) {
	o, err := parseObject([]byte(`{"mcp":{"jk":{"type":"local","command":["/opt/jk","serve"],"environment":{"X":"1"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := putServer(o, "mcp", obj("type", "local", "command", strs("jk", "mcp"), "enabled", true)); err != nil {
		t.Fatal(err)
	}
	if got, want := string(compact(o)), `{"mcp":{"jk":{"type":"local","command":["/opt/jk","mcp"],"environment":{"X":"1"}}}}`; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	// Already this jk's: nothing changes, keys jk would add included.
	o, _ = parseObject([]byte(`{"mcp":{"jk":{"command":["jk","mcp"]}}}`))
	_ = putServer(o, "mcp", obj("type", "local", "command", strs("jk", "mcp"), "enabled", true))
	if got := string(compact(o)); got != `{"mcp":{"jk":{"command":["jk","mcp"]}}}` {
		t.Errorf("an entry of this jk's was touched: %s", got)
	}
}

// A holder that lets go within the bound is waited for, and the regeneration then runs.
func TestRegenerateWaitsForAShortHolder(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	unlock, ok := LockRegeneration(root)
	if !ok {
		t.Fatal("lock not taken")
	}
	go func() { time.Sleep(50 * time.Millisecond); unlock() }()
	if r, err := Regenerate(root, Caps{}, nil); err != nil || len(r.Changes) == 0 || slices.Contains(r.Facts, BusyFact) {
		t.Errorf("regenerate: %v %v %q", err, r.Changes, r.Facts)
	}
}

// Only a path that resolves inside the project is inside: a link that leads nowhere, or round in a
// circle, names no place a write is known to land.
func TestOutsideFailsClosed(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	write(t, root, "real/a.json", "{}")
	link := func(target, rel string) {
		if err := os.Symlink(target, filepath.Join(root, rel)); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	link(filepath.Join(root, "real"), "in")
	link(elsewhere, "out")
	link(filepath.Join(elsewhere, "gone.json"), "dangling.json")
	link(filepath.Join(elsewhere, "gone"), "danglingdir")
	link(filepath.Join(root, "loop"), "loop")
	for rel, want := range map[string]bool{"real/a.json": false, "real/new.json": false, "absent/new.json": false, "in/a.json": false,
		"out/a.json": true, "dangling.json": true, "danglingdir/a.json": true, "loop": true, "loop/a.json": true} {
		if got := outside(root, rel); got != want {
			t.Errorf("outside(%s) = %v, want %v", rel, got, want)
		}
	}
}

// A symlink put at a wiring file, or at a directory on its way, between the regeneration's check
// and its write is not written through: the file outside keeps its bytes, the regeneration stops
// at that file with an error naming it, and the marker keeps its older form. Without the swap the
// same regeneration writes every file.
func TestRegenerateNeverWritesThroughASymlinkPutMeanwhile(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   string                                            // the file whose write the swap lands before
		swap func(t *testing.T, root, elsewhere string) string // returns the outside file to watch
		want string
	}{
		{"the file becomes a link out", mcpJSON, func(t *testing.T, root, elsewhere string) string {
			outsideFile := filepath.Join(elsewhere, "mcp.json")
			if err := os.WriteFile(outsideFile, []byte(read(t, root, mcpJSON)), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(root, mcpJSON)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outsideFile, filepath.Join(root, mcpJSON)); err != nil {
				t.Skipf("no symlinks here: %v", err)
			}
			return outsideFile
		}, mcpJSON + " cannot be written (a symlink was put at it or changed meanwhile)"},
		{"its directory becomes a link out", claudeSettings, func(t *testing.T, root, elsewhere string) string {
			if err := os.Rename(filepath.Join(root, ".claude"), filepath.Join(elsewhere, "claude")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(elsewhere, "claude"), filepath.Join(root, ".claude")); err != nil {
				t.Skipf("no symlinks here: %v", err)
			}
			return filepath.Join(elsewhere, "claude", "settings.json")
		}, claudeSettings + " cannot be written (it leads outside the project through a symlink now)"},
		{"no swap", "", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, elsewhere := t.TempDir(), t.TempDir()
			olderWiring(t, root)
			write(t, root, claudeSettings, strings.Replace(read(t, root, claudeSettings), HookPrefix, HookPrefix+" --old", 1))
			guide := read(t, root, GuideFile)
			var outsideFile string
			var held []byte
			landing = func(path string) {
				if outsideFile != "" || tc.at == "" || filepath.Base(path) != filepath.Base(tc.at) {
					return
				}
				outsideFile = tc.swap(t, root, elsewhere)
				held, _ = os.ReadFile(outsideFile)
			}
			defer func() { landing = nil }()
			r, err := Regenerate(root, Caps{}, nil)
			if tc.at == "" {
				if form, _ := GuideForm(read(t, root, GuideFile)); err != nil || form != release.Form {
					t.Fatalf("no swap: %v, form %d", err, form)
				}
				return
			}
			if outsideFile == "" {
				t.Fatalf("%s was never written: %v %v", tc.at, err, r.Changes)
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("regenerate: %v, want %q", err, tc.want)
			}
			if got, _ := os.ReadFile(outsideFile); string(got) != string(held) {
				t.Errorf("the file outside the project was written:\n%s", got)
			}
			if read(t, root, GuideFile) != guide {
				t.Error("AGENTS.md was written after the stop")
			}
			if len(r.Changes) != 0 {
				t.Errorf("changes %v named", r.Changes)
			}
		})
	}
}

// A write whose place already leads outside the project makes no file there, not even the one it
// stages; and the refresh after a build leaves an AGENTS.md that does.
func TestNothingIsStagedOutside(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(root, ".claude")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	guide := "# x\n\n" + BeginPrefix + " form=1 -->\nold\n" + End + "\n"
	write(t, root, GuideFile, guide)
	old := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(elsewhere, old, old); err != nil {
		t.Fatal(err)
	}
	err := writer{guard: regenGuard(root, ReadMarker(root))}.write(filepath.Join(root, filepath.FromSlash(claudeSettings)), "{}\n")
	if err == nil || !strings.Contains(err.Error(), "leads outside the project") {
		t.Errorf("the write: %v", err)
	}
	if fi, err := os.Stat(elsewhere); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("a file was made outside the project: %v %v", fi.ModTime(), err)
	}

	guide = "# x\n\n" + Begin + "\nold\n" + End + "\n"
	write(t, elsewhere, GuideFile, guide)
	if err := os.Remove(filepath.Join(root, GuideFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, GuideFile), filepath.Join(root, GuideFile)); err != nil {
		t.Fatal(err)
	}
	if c, err := RefreshGuide(root, "new\n"); c != Unchanged || err != nil || read(t, elsewhere, GuideFile) != guide {
		t.Errorf("the refresh: %v %v\n%s", c, err, read(t, elsewhere, GuideFile))
	}
}

// Taking a regeneration lock sweeps the lock files other roots left: one older than a day that no
// process holds goes; one held, one younger, and a file of another name stay. A sweep runs at most
// once an hour a process, and removes at most sweepMax files.
func TestRegenerationLocksAreSwept(t *testing.T) {
	dir := t.TempDir()
	keep := lockDir()
	t.Cleanup(func() { SetLockDir(keep) })
	SetLockDir(dir)
	keepMax := sweepMax
	t.Cleanup(func() { sweepMax = keepMax; lastSweep.Store(0) })
	old := time.Now().Add(-48 * time.Hour)
	mk := func(name string, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	there := func(p string) bool { _, err := os.Stat(p); return err == nil }

	free := mk(lockPrefix+"aa"+lockSuffix, old)
	held := mk(lockPrefix+"bb"+lockSuffix, old)
	unlockHeld, ok, err := cas.TryLockFile(held)
	if !ok || err != nil {
		t.Fatalf("hold: %v %v", ok, err)
	}
	defer unlockHeld()
	young := mk(lockPrefix+"cc"+lockSuffix, time.Now().Add(-time.Hour))
	other := mk("jk-other.lock", old)

	lastSweep.Store(0)
	unlock, ok := LockRegeneration(t.TempDir())
	if !ok {
		t.Fatal("lock not taken")
	}
	unlock()
	for _, c := range []struct {
		path  string
		there bool
	}{{free, false}, {held, true}, {young, true}, {other, true}} {
		if there(c.path) != c.there {
			t.Errorf("%s: there %v, want %v", filepath.Base(c.path), !c.there, c.there)
		}
	}

	// Within the hour: no sweep.
	again := mk(lockPrefix+"dd"+lockSuffix, old)
	unlock, _ = LockRegeneration(t.TempDir())
	unlock()
	if !there(again) {
		t.Error("swept twice within the hour")
	}

	// An hour on: swept again, at most sweepMax files.
	sweepMax = 2
	mk(lockPrefix+"ee"+lockSuffix, old)
	mk(lockPrefix+"ff"+lockSuffix, old)
	lastSweep.Store(time.Now().Add(-2 * sweepEvery).UnixNano())
	unlock, _ = LockRegeneration(t.TempDir())
	unlock()
	ents, _ := filepath.Glob(filepath.Join(dir, lockPrefix+"*"+lockSuffix))
	left := 0
	for _, p := range ents {
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > sweepAge && p != held {
			left++
		}
	}
	if left != 1 {
		t.Errorf("%d old free lock files left of 3, want 1 (sweepMax 2)", left)
	}
}
