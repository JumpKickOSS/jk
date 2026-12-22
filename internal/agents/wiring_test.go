package agents

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/release"
)

// noPermissions skips a test of a file or directory the process may not write: an administrator
// writes anything, and Windows has no read-only directories.
func noPermissions(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions are not enforced here")
	}
}

// A job's regeneration stops before anything is written on a file it would not get through: one
// that does not read (it may hold jk's entry), one that does not open for writing, and one whose
// directory takes no new file (the write stages its bytes beside it). One warning names the file,
// never the staging file, and the marker keeps its form (Y1).
func TestRegenerateStopsBeforeAWriteThatWouldFail(t *testing.T) {
	noPermissions(t)
	for _, tc := range []struct {
		name, want string
		setup      func(root string)
	}{
		{"a file that does not read", claudeSettings + " cannot be read (permission denied)", func(root string) {
			os.Chmod(filepath.Join(root, claudeSettings), 0)
		}},
		{"a read-only file", mcpJSON + " cannot be written (permission denied)", func(root string) {
			os.Chmod(filepath.Join(root, mcpJSON), 0o444)
		}},
		{"a read-only directory", claudeSettings + " cannot be written (its directory: permission denied)", func(root string) {
			os.Chmod(filepath.Join(root, ".claude"), 0o555)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			// settings.json holds jk's hook: it is a file the regeneration writes.
			write(t, root, claudeSettings, strings.Replace(read(t, root, claudeSettings), HookPrefix, HookPrefix+" --old", 1))
			guide, mcp := read(t, root, GuideFile), read(t, root, mcpJSON)
			tc.setup(root)
			t.Cleanup(func() {
				os.Chmod(filepath.Join(root, ".claude"), 0o755)
				os.Chmod(filepath.Join(root, claudeSettings), 0o644)
			})
			r, err := Regenerate(root, Caps{}, nil)
			if err == nil || err.Error() != tc.want || len(r.Changes) != 0 {
				t.Fatalf("regenerate: %v %v, want %q", err, r.Changes, tc.want)
			}
			if read(t, root, GuideFile) != guide || read(t, root, mcpJSON) != mcp {
				t.Error("a file was written")
			}
		})
	}
}

// A write that fails anyway stops there: nothing after it is written, AGENTS.md (last) least of
// all, so its marker keeps the older form; the error names the file, and the files written before
// it are a fact for agents (Y1).
func TestRegenerateStopsAtAFailedWrite(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	write(t, root, claudeSettings, strings.Replace(read(t, root, claudeSettings), HookPrefix, HookPrefix+" --old", 1))
	guide, settings, mcp := read(t, root, GuideFile), read(t, root, claudeSettings), read(t, root, mcpJSON)
	SetBeforeWrite(func(path string, _ []byte) (func(), error) {
		if filepath.Base(path) == filepath.Base(claudeSettings) {
			return nil, errors.New("disk full")
		}
		return nil, nil
	})
	defer SetBeforeWrite(nil)
	r, err := Regenerate(root, Caps{}, nil)
	if err == nil || err.Error() != claudeSettings+" cannot be written (disk full)" || len(r.Changes) != 0 {
		t.Fatalf("regenerate: %v %v", err, r.Changes)
	}
	if !slices.Contains(r.Facts, WrittenFact([]string{mcpJSON})) {
		t.Errorf("facts %q", r.Facts)
	}
	if read(t, root, GuideFile) != guide || read(t, root, claudeSettings) != settings {
		t.Error("AGENTS.md or the failed file was written")
	}
	if strings.Contains(read(t, root, mcpJSON), "serve") {
		t.Error(".mcp.json, before the failure, was not written")
	}
	// What did land is named with its bytes before and after, for a caller that takes it back.
	target, _, _ := resolve(filepath.Join(root, mcpJSON))
	if want := []Wrote{{target, fullSum([]byte(mcp)), fullSum([]byte(read(t, root, mcpJSON)))}}; !slices.Equal(r.Wrote, want) {
		t.Errorf("wrote %v, want %v", r.Wrote, want)
	}
	// The next job writes the rest.
	SetBeforeWrite(nil)
	if r, err := Regenerate(root, Caps{}, nil); err != nil || len(r.Changes) == 0 {
		t.Fatalf("the next job: %v %v", err, r.Changes)
	}
	if form, _ := GuideForm(read(t, root, GuideFile)); form != release.Form {
		t.Errorf("form %d after the next job", form)
	}
}

// A directory that stops taking files between the check and the write: the error names the file,
// never the staging file the write was creating beside it (Y1).
func TestAFailedWriteNamesTheFileNotItsStaging(t *testing.T) {
	noPermissions(t)
	root := t.TempDir()
	olderWiring(t, root)
	write(t, root, claudeSettings, strings.Replace(read(t, root, claudeSettings), HookPrefix, HookPrefix+" --old", 1))
	dir := filepath.Join(root, ".claude")
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	SetBeforeWrite(func(path string, _ []byte) (func(), error) {
		if filepath.Base(path) == filepath.Base(claudeSettings) {
			return nil, os.Chmod(dir, 0o555)
		}
		return nil, nil
	})
	defer SetBeforeWrite(nil)
	_, err := Regenerate(root, Caps{}, nil)
	if err == nil || err.Error() != claudeSettings+" cannot be written (permission denied)" {
		t.Fatalf("regenerate: %v", err)
	}
}

// jk agents writes in the same order: a write that fails stops it before AGENTS.md, whose marker
// keeps its bytes; a file it cannot edit is left with a note and the others written, the marker
// again as it was, a bare one bare, and a new section's of form 0 (Y1, Y6).
func TestInstallNeverStampsAFormItLeft(t *testing.T) {
	bare := BeginPrefix + " -->"
	t.Run("a failed write", func(t *testing.T) {
		root := t.TempDir()
		olderWiring(t, root)
		guide := read(t, root, GuideFile)
		SetBeforeWrite(func(path string, _ []byte) (func(), error) {
			if filepath.Base(path) == filepath.Base(mcpJSON) {
				return nil, errors.New("held open")
			}
			return nil, nil
		})
		defer SetBeforeWrite(nil)
		_, err := Install(root, Options{Mode: Detect})
		if err == nil || !strings.HasPrefix(err.Error(), mcpJSON+" cannot be written (held open): jk agents stopped there") {
			t.Fatalf("install: %v", err)
		}
		if read(t, root, GuideFile) != guide {
			t.Error("AGENTS.md was written")
		}
	})
	for _, tc := range []struct{ name, guide, begin string }{
		{"a bare marker stays bare", "# A\n\n" + bare + "\nold\n" + End + "\n", bare},
		{"a marker of an older form keeps it", "# A\n\n" + BeginAt(0) + "\nold\n" + End + "\n", BeginAt(0)},
		{"a new section is of form 0", "", BeginAt(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.guide != "" {
				write(t, root, GuideFile, tc.guide)
			}
			write(t, root, claudeSettings, "{,}")
			r, err := Install(root, Options{Mode: Detect})
			if err != nil || r.Whole() {
				t.Fatalf("install: %v %v", err, r.Notes)
			}
			guide := read(t, root, GuideFile)
			if beginOf(guide) != tc.begin || !strings.Contains(guide, "## JumpKick") {
				t.Errorf("AGENTS.md:\n%s", guide)
			}
			if !strings.Contains(read(t, root, mcpJSON), `"mcp"`) {
				t.Error(".mcp.json was not written")
			}
		})
	}
}

// The verifier under the layout-keeping writers: an edit whose text does not read back, or that
// changes anything but jk's own entries and rules, is one jk cannot edit (Y3).
func TestVerifyJSON(t *testing.T) {
	data := `{"a": "\u0041", "keep": [1, 2], "mcpServers": {"o": {"command": "o"}, "jk": {"command": "jk", "args": ["serve"]}}}`
	for _, tc := range []struct {
		name, out string
		strip     func(*object) error
		ok        bool
	}{
		{"jk's entry changed", `{"a":"A","keep":[1,2],"mcpServers":{"o":{"command":"o"},"jk":{"command":"jk","args":["mcp"]}}}`, dropServer("mcpServers"), true},
		{"jk's entry taken out", `{"a":"A","keep":[1,2],"mcpServers":{"o":{"command":"o"}}}`, dropServer("mcpServers"), true},
		{"a key twice", `{"a":"A","a":"A","keep":[1,2],"mcpServers":{"o":{"command":"o"},"jk":{}}}`, dropServer("mcpServers"), false},
		{"not JSON", `{"a":"A",}`, dropServer("mcpServers"), false},
		{"a person's value changed", `{"a":"B","keep":[1,2],"mcpServers":{"o":{"command":"o"},"jk":{}}}`, dropServer("mcpServers"), false},
		{"a person's key dropped", `{"a":"A","mcpServers":{"o":{"command":"o"},"jk":{}}}`, dropServer("mcpServers"), false},
		{"a person's entry dropped", `{"a":"A","keep":[1,2],"mcpServers":{"jk":{}}}`, dropServer("mcpServers"), false},
		{"a key added", `{"a":"A","keep":[1,2],"x":true,"mcpServers":{"o":{"command":"o"},"jk":{}}}`, dropServer("mcpServers"), false},
		{"an array reordered", `{"a":"A","keep":[2,1],"mcpServers":{"o":{"command":"o"},"jk":{}}}`, dropServer("mcpServers"), false},
		{"keys reordered", `{"keep":[1,2],"a":"A","mcpServers":{"o":{"command":"o"},"jk":{}}}`, dropServer("mcpServers"), false},
		{"another table's jk", `{"a":"A","keep":[1,2],"mcpServers":{"o":{"command":"o"},"jk":{}},"servers":{"jk":{}}}`, dropServer("mcpServers"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyJSON([]byte(data), []byte(tc.out), tc.strip); (err == nil) != tc.ok {
				t.Errorf("verify: %v, want ok %v", err, tc.ok)
			}
		})
	}
	// An edit that touches the person's keys is refused where it would be written.
	root := t.TempDir()
	write(t, root, "s.json", data)
	wrong := func(o *object) error { o.set("a", "B"); return putServer(o, "mcpServers", stdioServer()) }
	if _, err := mergeJSON(writer{}, root, "s.json", wrong, dropServer("mcpServers")); err == nil || !strings.Contains(err.Error(), "change more than jk's own") {
		t.Errorf("a wrong edit: %v", err)
	}
	if read(t, root, "s.json") != data {
		t.Error("a wrong edit was written")
	}
	// Each strip of jk's own wiring leaves what the file held: its edit passes.
	for _, tc := range []struct {
		name, before string
		edit, strip  func(*object) error
	}{
		{"claude", `{"permissions":{"allow":["Bash(ls)"]},"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[{"type":"command","command":"x"}]}]}}`,
			func(o *object) error { return claudeWire(o, HookCommand(nil)) }, claudeUnwire},
		{"claude, empty containers", `{"permissions":{},"enabledMcpjsonServers":[],"hooks":{}}`,
			func(o *object) error { return claudeWire(o, HookCommand(nil)) }, claudeUnwire},
		{"gemini, its own context file", `{"context":{"fileName":"GEMINI.md"}}`, func(o *object) error { return geminiWire(o, false) }, geminiStrip},
		{"gemini, a list", `{"context":{"fileName":["A.md","B.md"]}}`, func(o *object) error { return geminiWire(o, false) }, geminiStrip},
		{"copilot", `{"hooks":{"preToolUse":[{"type":"command","bash":"x"}]}}`, func(o *object) error { return copilotWire(o, hostHook(Copilot, nil)) }, copilotStrip},
		{"opencode", `{}`, opencodeWire, opencodeUnwire},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "s.json", tc.before)
			if _, err := mergeJSON(writer{}, root, "s.json", tc.edit, tc.strip); err != nil {
				t.Errorf("wire: %v", err)
			}
		})
	}
}

// The TOML verifier: the quoted args key that once came back twice is caught by it whatever the
// line editor does (Y3).
func TestVerifyTOML(t *testing.T) {
	data := "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\n\"args\" = [\"serve\"]\n"
	for _, tc := range []struct {
		name, out string
		ok        bool
		edit      bool // jk's table is edited in place: only its args and command may change
	}{
		{"jk's table changed", "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\n\"args\" = [\"mcp\"]\n", true, false},
		{"jk's args edited", "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\n\"args\" = [\"mcp\"]\n", true, true},
		{"an edit adds a key to jk's table", "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\n\"args\" = [\"mcp\"]\nx = 1\n", false, true},
		{"the args key twice", "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n\"args\" = [\"serve\"]\n", false, false},
		{"a person's value changed", "a = 2\n\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n", false, false},
		{"a person's table added", "a = 1\n[b]\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n", false, false},
		{"another server", "a = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n[mcp_servers.o]\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyTOML([]byte(data), []byte(tc.out), !tc.edit); (err == nil) != tc.ok {
				t.Errorf("verify: %v, want ok %v", err, tc.ok)
			}
		})
	}
}

// Each token jk does not change is written back as the bytes it was read from, by its own place in
// the file: escapes, lone surrogates and plain spellings of one text side by side, an array's
// elements beside the ones jk adds (Y4).
func TestJSONSpellingByPosition(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	mcp := "{\n  \"x\": \"\\u003cb\\u003e\",\n  \"y\": \"\\ud83d\",\n  \"z\": \"\\ufffd\",\n  \"w\": \"\ufffd\",\n  \"a\": \"\\u0041\",\n  \"b\": \"A\",\n  \"l\": [\n    \"\\u0041\",\n    \"A\",\n    \"\\ud83d\",\n    \"\ufffd\"\n  ],\n  \"n\": 123456789012345678901234567890,\n  \"f\": 1.0e+3,\n  \"mcpServers\": {\n    \"jk\": {\n      \"command\": \"/opt/jk\",\n      \"env\": {\n        \"\\u0041\": \"\\/x\"\n      },\n      \"args\": [\n        \"old\"\n      ]\n    }\n  }\n}\n"
	write(t, root, mcpJSON, mcp)
	settings := read(t, root, claudeSettings)
	settings = strings.Replace(settings, `"allow": [`, `"allow": [`+"\n      \"Bash(\\u0041)\",\n      \"Bash(A)\",", 1)
	settings = strings.Replace(settings, HookPrefix, HookPrefix+" --old", 1)
	write(t, root, claudeSettings, settings)
	if _, err := Regenerate(root, Caps{}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, mcpJSON), strings.Replace(mcp, `"old"`, `"mcp"`, 1); got != want {
		t.Errorf(".mcp.json:\n%s\nwant\n%s", got, want)
	}
	if got := read(t, root, claudeSettings); !strings.Contains(got, "\"Bash(\\u0041)\",\n      \"Bash(A)\",") || strings.Contains(got, "--old") {
		t.Errorf("settings.json:\n%s", got)
	}
}

// The regeneration's lock: keyed by the root's real path, so a root reached through a link is
// one root (L2); a lock that cannot be taken for a reason other than another holder is no lock,
// and the regeneration runs (L4); and a root reached through a link is no file outside itself
// (P2). Each run keeps its locks under its own temporary directory (Y5).
func TestRegenerationLockAndLinkedRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	keep := lockDir()
	t.Cleanup(func() { SetLockDir(keep) })
	SetLockDir(t.TempDir())
	wait := regenerationWait
	regenerationWait = 30 * time.Millisecond
	t.Cleanup(func() { regenerationWait = wait })

	real := t.TempDir()
	olderWiring(t, real)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	unlock, ok := LockRegeneration(link)
	if !ok {
		t.Fatal("lock not taken")
	}
	r, err := Regenerate(real, Caps{}, nil)
	unlock()
	if err != nil || !slices.Contains(r.Facts, BusyFact) {
		t.Errorf("the root locked through a link: %v %v %q", err, r.Changes, r.Facts)
	}

	r, err = Regenerate(link, Caps{}, nil)
	if err != nil || len(r.Changes) == 0 || len(r.Facts) != 0 {
		t.Errorf("a root reached through a link: %v %v %q", err, r.Changes, r.Facts)
	}

	other := t.TempDir()
	olderWiring(t, other)
	SetLockDir(filepath.Join(t.TempDir(), "missing"))
	r, err = Regenerate(other, Caps{}, nil)
	if err != nil || len(r.Changes) == 0 || slices.Contains(r.Facts, BusyFact) {
		t.Errorf("no lock directory: %v %v %q", err, r.Changes, r.Facts)
	}
}

// jk agents -R over a form it would not read as it is (newer, or not a non-negative integer) is
// refused before anything is taken out, as jk agents is (V3).
func TestRemoveRefusesAFormItDoesNotRead(t *testing.T) {
	for _, begin := range []string{BeginPrefix + " form=abc -->", BeginPrefix + " form=-3 -->", BeginAt(release.Form + 1)} {
		t.Run(begin, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := Install(root, Options{Mode: Detect}); err != nil {
				t.Fatal(err)
			}
			write(t, root, GuideFile, reBegin(read(t, root, GuideFile), begin))
			mcp, settings := read(t, root, mcpJSON), read(t, root, claudeSettings)
			r, err := Remove(root, Caps{}, nil)
			var left interface{ LeftByForm() }
			if !errors.As(err, &left) || len(r.Changes) != 0 {
				t.Fatalf("remove: %v %v", err, r.Changes)
			}
			if read(t, root, mcpJSON) != mcp || read(t, root, claudeSettings) != settings || !strings.Contains(read(t, root, GuideFile), begin) {
				t.Error("a file was changed")
			}
		})
	}
}

// The check for files that do not read looks only at the agents the project is wired for: a file
// named .kiro, or a directory where Codex's hooks file would be, is nothing to a project wired for
// Claude Code alone (V2).
func TestUnreadablePathsOfOtherAgentsAreNotTheWirings(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	write(t, root, ".kiro", "not a directory\n")
	if err := os.MkdirAll(filepath.Join(root, ".codex", "hooks.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := Regenerate(root, Caps{}, nil); err != nil || len(r.Changes) == 0 {
		t.Fatalf("regenerate: %v %v", err, r.Changes)
	}
}

// A job's regeneration takes the Codex config's jk table as its parser reads it (V4): a quoted or
// spaced header is jk's, and its stale args are brought to this jk's; a header commented out or
// inside a string is not, and no table is added to a file that holds none of jk's.
func TestRegenerateReadsCodexsTableByParsing(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"quoted", "[mcp_servers.\"jk\"]\ncommand = \"jk\"\nargs = [\"serve\"]\n", "[mcp_servers.\"jk\"]\ncommand = \"jk\"\nargs = [\"mcp\"]\n"},
		{"spaced", "[ mcp_servers.jk ]\ncommand = \"jk\"\nargs = [\"serve\"]\n", "[ mcp_servers.jk ]\ncommand = \"jk\"\nargs = [\"mcp\"]\n"},
		{"commented out", "# [mcp_servers.jk]\nmodel = \"o3\"\n", "# [mcp_servers.jk]\nmodel = \"o3\"\n"},
		{"inside a string", "notes = \"\"\"\n[mcp_servers.jk]\n\"\"\"\n", "notes = \"\"\"\n[mcp_servers.jk]\n\"\"\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			olderWiring(t, root)
			write(t, root, codexConfig, tc.before)
			if _, err := Regenerate(root, Caps{}, nil); err != nil {
				t.Fatal(err)
			}
			if got := read(t, root, codexConfig); got != tc.after {
				t.Errorf("%s:\n%s", codexConfig, got)
			}
		})
	}
}

// A write is noted as jk's own (the record that keeps a watch of the tree from waking on it) only
// when it lands: a write the last-moment guard refuses leaves no record, nor does one whose rename
// fails after the note; a write that lands leaves its record.
func TestOnlyALandedWriteIsNotedAsJks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		meet   func(t *testing.T, root string) // what the write of .mcp.json meets right before it lands
		told   int                             // the times the hook was told of .mcp.json
		landed bool
	}{
		{"a newer jk's marker: the guard refuses", func(t *testing.T, root string) {
			write(t, root, GuideFile, "# AGENTS.md\n\n"+BeginAt(release.Form+1)+"\nthe other jk's\n"+End+"\n")
		}, 0, false},
		{"the rename fails", func(t *testing.T, root string) {
			p := filepath.Join(root, mcpJSON)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(p, "in-the-way"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, 1, false},
		{"nothing: the write lands", func(*testing.T, string) {}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			olderWiring(t, root)
			done := false
			landing = func(path string) {
				if !done && filepath.Base(path) == filepath.Base(mcpJSON) {
					done = true
					tc.meet(t, root)
				}
			}
			defer func() { landing = nil }()
			told := 0
			SetBeforeWrite(func(path string, data []byte) (func(), error) {
				if filepath.Base(path) == filepath.Base(mcpJSON) {
					told++
				}
				return func() { ownwrite.Drop(home, path) }, ownwrite.Note(home, path, data)
			})
			defer SetBeforeWrite(nil)
			_, err := Regenerate(root, Caps{}, nil)
			if !done {
				t.Fatalf(".mcp.json was never written: %v", err)
			}
			if told != tc.told {
				t.Errorf("the hook was told of .mcp.json %d times, want %d", told, tc.told)
			}
			mcp := filepath.Join(root, mcpJSON)
			recs, _ := os.ReadDir(filepath.Join(home, ownwrite.Dir))
			if !tc.landed {
				// The marker's file is never reached after the stop: no record at all.
				if len(recs) != 0 {
					t.Errorf("records left for a write that did not land: %d (err %v)", len(recs), err)
				}
				return
			}
			if err != nil || !ownwrite.Mine(home, mcp) || !ownwrite.Mine(home, filepath.Join(root, GuideFile)) {
				t.Errorf("a landed write has no record: %v, %d records", err, len(recs))
			}
		})
	}
}
