package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
)

// reBegin is text with its begin marker, whatever it carries, replaced by marker: an older form's,
// faked.
func reBegin(text, marker string) string {
	if loc := regexp.MustCompile(`<!-- BEGIN:jumpkick[^\n]*?-->`).FindStringIndex(text); loc != nil {
		return text[:loc[0]] + marker + text[loc[1]:]
	}
	return text
}

// olderListing is root's AGENTS.md faked to an older form whose wiring wrote files: the list an
// earlier form's jk would have left, which is how a test says what the form before wrote while
// only one form exists.
func olderListing(t *testing.T, root string, files ...WiringFile) {
	t.Helper()
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginWith(0, files)))
}

// The list in the marker: what jk agents wrote, each file holding jk's entry, a file named for jk
// with the digest of its bytes; read back as written; an entry jk would not write is none.
func TestTheMarkerListsTheWiring(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, Options{Mode: Detect, Present: []string{Claude}}); err != nil {
		t.Fatal(err)
	}
	m := ReadMarker(root)
	var paths []string
	for _, f := range m.Files {
		paths = append(paths, f.Path)
		if want := wholly(f.Path); (f.Sum != "") != want {
			t.Errorf("%s: sum %q", f.Path, f.Sum)
		}
		if f.Sum != "" && f.Sum != sumOf([]byte(read(t, root, f.Path))) {
			t.Errorf("%s: sum %q is not its bytes'", f.Path, f.Sum)
		}
	}
	if want := []string{".claude/settings.json", cursorMCP, cursorRulesF, mcpJSON, claudeMD}; !slices.Equal(paths, want) {
		t.Errorf("listed %v, want %v", paths, want)
	}
	// A second run changes nothing, the list included.
	guide := read(t, root, GuideFile)
	if r, err := Install(root, Options{Mode: Detect, Present: []string{Claude}}); err != nil || len(r.Changes) != 0 {
		t.Errorf("second run: %v %v", r.Changes, err)
	}
	if read(t, root, GuideFile) != guide {
		t.Error("the second run rewrote AGENTS.md")
	}
	// A refresh after a build keeps the marker, its list with it.
	if _, err := RefreshGuide(root, "## JumpKick\n\nnew\n"); err != nil {
		t.Fatal(err)
	}
	if got := ReadMarker(root).Files; !slices.Equal(got, m.Files) {
		t.Errorf("after a refresh the list is %v", got)
	}

	for _, tc := range []struct {
		attr string
		want []WiringFile
	}{
		{"", nil},
		{" files=.a/jk.md#0123456789ab,b.json", []WiringFile{{".a/jk.md", "0123456789ab"}, {"b.json", ""}}},
		{" files=../x,/etc/passwd,a/../b,./a,.git/HEAD,sub/.GIT/config,AGENTS.md,c:\\x,a\\b,d/jk.json#XYZ,e/jk.json#0123,f.json", []WiringFile{{"f.json", ""}}},
		{" files=a.json,a.json#0123456789ab", []WiringFile{{"a.json", ""}}},
		// A digest only on a file named for jk, and always there; no spelling a file system reads
		// as another path (trailing dot or space, a stream's colon, a short name's tilde).
		{" files=build/cache/.lock#e3b0c44298fc,.x/jk.md,.git./hooks/jk.sample#e3b0c44298fc,.a./jk.md#e3b0c44298fc,f.json:s,GIT~1/jk.md#e3b0c44298fc,.y/jk.md#e3b0c44298fc",
			[]WiringFile{{".y/jk.md", "e3b0c44298fc"}}},
		// A file wholly jk's is jk.<ext> in an agent's directory: the manifest, a binary named jk, a
		// file at the root or outside a dot-directory carry no digest, and so are never deleted.
		{" files=jk.toml#e3b0c44298fc,.x/jk.toml#e3b0c44298fc,bin/jk#e3b0c44298fc,.x/jk#e3b0c44298fc,jk.md#e3b0c44298fc,x/jk.md#e3b0c44298fc,jk.toml",
			[]WiringFile{{"jk.toml", ""}}},
	} {
		text := "# x\n\n" + BeginPrefix + " form=0" + tc.attr + " -->\n" + End + "\n"
		if got := MarkerOf(text).Files; !slices.Equal(got, tc.want) || MarkerOf(text).Fault != "" {
			t.Errorf("%q: %v, want %v", tc.attr, got, tc.want)
		}
	}
	if got := BeginWith(1, []WiringFile{{"a/jk.md", "0123456789ab"}, {"b.json", ""}}); got != BeginPrefix+" form=1 files=a/jk.md#0123456789ab,b.json -->" {
		t.Errorf("BeginWith: %s", got)
	}
}

// A regeneration takes out what the list named that this jk's wiring no longer writes: a file of
// jk's alone while its bytes are the ones jk wrote (an edited one stays, named, and leaves the
// list), the empty directories on its path, jk's entry in a shared file (the file and the
// project's own entries staying); a path already gone, or one this form still writes, is nothing
// to do. The new list, written last, names none of them.
func TestRegenerateTakesOutWhatTheFormNoLongerWrites(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	const (
		dropped = ".old/rules/jk.md"     // an earlier form's rule file, as jk wrote it
		edited  = ".older/jk.md"         // one a person edited since
		shared  = ".old/mcp.json"        // an earlier form's shared file
		gone    = ".gone/jk.md"          // deleted by a person
		linked  = ".linked/jk.md"        // a symlink a person put there
		toml    = ".oldtool/config.toml" // an earlier form's TOML
		mdImp   = "OLD.md"               // an import of AGENTS.md: no proof of jk's
	)
	write(t, root, dropped, "jk's text\n")
	write(t, root, edited, "jk's text\nmine\n")
	// jk's entry with a command of the person's (the regeneration keeps one): still jk's shape.
	write(t, root, shared, "{\n  \"mcpServers\": {\n    \"jk\": {\"command\": \"/opt/jk\", \"args\": [\"mcp\"]},\n    \"mine\": {\"command\": \"m\"}\n  }\n}\n")
	write(t, root, toml, "[other]\nx = 1\n\n[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n")
	write(t, root, mdImp, "# Old\n\n@AGENTS.md\n")
	write(t, root, ".adir/x.json/inside", "a person's\n") // a shared path that is a directory now
	write(t, root, linked+".target", "jk's text\n")
	if err := os.Symlink(filepath.Base(linked)+".target", filepath.Join(root, linked)); err != nil {
		t.Skip("no symlinks here")
	}
	sum := sumOf([]byte("jk's text\n"))
	olderListing(t, root, WiringFile{dropped, sum}, WiringFile{edited, sum}, WiringFile{shared, ""}, WiringFile{gone, sum},
		WiringFile{linked, sum}, WiringFile{toml, ""}, WiringFile{mdImp, ""}, WiringFile{mcpJSON, ""}, WiringFile{".adir/x.json", ""})
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if exists(root, dropped) {
		t.Errorf("%s stays", dropped)
	}
	if read(t, root, edited) != "jk's text\nmine\n" {
		t.Errorf("%s was touched", edited)
	}
	if got := read(t, root, shared); strings.Contains(got, `"jk"`) || !strings.Contains(got, `"mine"`) {
		t.Errorf("%s:\n%s", shared, got)
	}
	if got := read(t, root, toml); strings.Contains(got, "mcp_servers") || !strings.Contains(got, "[other]") {
		t.Errorf("%s:\n%s", toml, got)
	}
	if got := read(t, root, mdImp); got != "# Old\n\n@AGENTS.md\n" {
		t.Errorf("%s: %q", mdImp, got)
	}
	if !isSymlink(filepath.Join(root, linked)) {
		t.Errorf("%s, a symlink, was removed", linked)
	}
	if exists(root, ".old/rules") {
		t.Error("the directory left empty stays")
	}
	if !exists(root, ".old") {
		t.Error("a directory holding a file of the project's went")
	}
	wantRetired := []FileChange{{dropped, Deleted}, {shared, Updated}, {toml, Removed}}
	if !slices.Equal(r.Retired, wantRetired) {
		t.Errorf("retired %v, want %v", r.Retired, wantRetired)
	}
	if want := []string{edited + " (edited by hand)", linked + " (not a file of jk's any more)", ".adir/x.json (not a file of jk's any more)"}; !slices.Equal(r.Left, want) {
		t.Errorf("left %v, want %v", r.Left, want)
	}
	if !slices.Contains(r.Facts, RetiredFact(r.Retired, r.Left)) {
		t.Errorf("facts %q", r.Facts)
	}
	m := ReadMarker(root)
	if m.Form != release.Form {
		t.Fatalf("form %d", m.Form)
	}
	for _, f := range m.Files {
		if !slices.Contains(WiredFiles(), f.Path) {
			t.Errorf("the new list names %s", f.Path)
		}
	}
	if !slices.ContainsFunc(m.Files, func(f WiringFile) bool { return f.Path == mcpJSON }) {
		t.Errorf("the new list lacks %s: %v", mcpJSON, m.Files)
	}
}

// A marker with no list names nothing: nothing is taken out, whatever is in the project.
func TestNoListTakesOutNothing(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	write(t, root, ".old/rules/jk.md", "jk's text\n")
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil || len(r.Retired)+len(r.Left) != 0 || !exists(root, ".old/rules/jk.md") {
		t.Fatalf("regenerate: %v %v %v", err, r.Retired, r.Left)
	}
	if len(ReadMarker(root).Files) == 0 {
		t.Error("the regeneration wrote no list")
	}
}

// The list is written last, with the form: a removal that fails stops the regeneration as a
// failed write does (AGENTS.md keeps its form and its old list; one error names the file), and
// a job that stops after some removals leaves the old list, so the next one takes out the rest (a
// path gone already is nothing to do).
func TestTheListIsWrittenLastWithTheForm(t *testing.T) {
	setup := func(t *testing.T) (root string, files []WiringFile) {
		root = t.TempDir()
		olderWiring(t, root)
		sum := sumOf([]byte("jk's text\n"))
		for _, f := range []string{".a/jk.md", ".b/jk.md"} {
			write(t, root, f, "jk's text\n")
			files = append(files, WiringFile{f, sum})
		}
		olderListing(t, root, files...)
		return root, files
	}
	t.Run("a removal that fails", func(t *testing.T) {
		noPermissions(t)
		root, files := setup(t)
		guide := read(t, root, GuideFile)
		dir := filepath.Join(root, ".b")
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o755) })
		_, err := Regenerate(root, Caps{}, nil)
		if err == nil || err.Error() != ".b/jk.md cannot be removed (its directory: permission denied)" {
			t.Fatalf("regenerate: %v", err)
		}
		if read(t, root, GuideFile) != guide || !exists(root, ".a/jk.md") {
			t.Error("something was written or removed")
		}
		if got := ReadMarker(root).Files; !slices.Equal(got, files) {
			t.Errorf("the list is %v", got)
		}
	})
	t.Run("a job stopped after a removal", func(t *testing.T) {
		root, files := setup(t)
		guide := read(t, root, GuideFile)
		SetBeforeWrite(func(path string, _ []byte) (func(), error) {
			if filepath.Base(path) == GuideFile {
				return nil, errors.New("the process ended")
			}
			return nil, nil
		})
		defer SetBeforeWrite(nil)
		_, err := Regenerate(root, Caps{}, nil)
		if err == nil || !strings.Contains(err.Error(), GuideFile+" cannot be written") {
			t.Fatalf("regenerate: %v", err)
		}
		if exists(root, ".a/jk.md") || exists(root, ".b/jk.md") {
			t.Error("the removals before AGENTS.md did not happen")
		}
		if read(t, root, GuideFile) != guide || !slices.Equal(ReadMarker(root).Files, files) {
			t.Error("AGENTS.md lost its old list")
		}
		// The next job: the paths are gone, nothing to do, and the form and the new list land.
		SetBeforeWrite(nil)
		write(t, root, ".a/jk.md", "jk's text\n") // and one put back is taken out again
		r, err := Regenerate(root, Caps{}, nil)
		if err != nil || !slices.Equal(r.Retired, []FileChange{{".a/jk.md", Deleted}}) {
			t.Fatalf("the next job: %v %v", err, r.Retired)
		}
		if m := ReadMarker(root); m.Form != release.Form || slices.ContainsFunc(m.Files, func(f WiringFile) bool { return f.Path == ".a/jk.md" }) {
			t.Errorf("marker %+v", m)
		}
	})
	t.Run("a file edited between the plan and its removal", func(t *testing.T) {
		root, files := setup(t)
		landing = func(path string) {
			write(t, root, ".b/jk.md", "mine now\n")
		}
		defer func() { landing = nil }()
		_, err := Regenerate(root, Caps{}, nil)
		landing = nil
		if err == nil || !strings.Contains(err.Error(), "cannot be removed (it was edited meanwhile)") {
			t.Fatalf("regenerate: %v", err)
		}
		if read(t, root, ".b/jk.md") != "mine now\n" || !slices.Equal(ReadMarker(root).Files, files) {
			t.Error("the edited file went, or the list moved")
		}
		r, err := Regenerate(root, Caps{}, nil)
		if err != nil || !slices.Equal(r.Left, []string{".b/jk.md (edited by hand)"}) {
			t.Fatalf("the next job: %v %v", err, r.Left)
		}
	})
}

// A path the list names that leads outside the project through a directory link is never taken
// out, nor is a directory above the project.
func TestTheListNeverReachesOutside(t *testing.T) {
	root := t.TempDir()
	out := t.TempDir()
	olderWiring(t, root)
	if err := os.WriteFile(filepath.Join(out, "jk.md"), []byte("jk's text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(root, ".out")); err != nil {
		t.Skip("no symlinks here")
	}
	olderListing(t, root, WiringFile{".out/jk.md", sumOf([]byte("jk's text\n"))})
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "jk.md")); err != nil {
		t.Error("a file outside the project was removed")
	}
	if !slices.Equal(r.Left, []string{".out/jk.md (it leads outside the project)"}) {
		t.Errorf("left %v", r.Left)
	}
}

// jk agents takes out what its list named that this jk no longer writes, as a regeneration does,
// and names it; an agent it does not wire this run keeps its files (no selection un-wires one).
// jk agents -R takes them out too.
func TestInstallAndRemoveTakeOutWhatTheFormNoLongerWrites(t *testing.T) {
	root := t.TempDir()
	if _, err := Install(root, Options{Mode: All}); err != nil {
		t.Fatal(err)
	}
	before := ReadMarker(root).Files
	write(t, root, ".old/jk.md", "jk's text\n")
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginWith(release.Form, append(slices.Clone(before), WiringFile{".old/jk.md", sumOf([]byte("jk's text\n"))}))))
	r, err := Install(root, Options{Mode: None})
	if err != nil {
		t.Fatal(err)
	}
	if exists(root, ".old/jk.md") || exists(root, ".old") || !slices.Equal(r.Retired, []FileChange{{".old/jk.md", Deleted}}) {
		t.Errorf("retired %v", r.Retired)
	}
	if got := ReadMarker(root).Files; !slices.Equal(got, before) {
		t.Errorf("after jk agents with no agent the list is %v, want %v", got, before)
	}
	for _, f := range before {
		if !exists(root, f.Path) {
			t.Errorf("%s went", f.Path)
		}
	}
	write(t, root, ".old2/jk.md", "jk's text\n")
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginWith(release.Form, []WiringFile{{".old2/jk.md", sumOf([]byte("jk's text\n"))}})))
	r, err = Remove(root, Caps{}, nil)
	if err != nil || exists(root, ".old2") || !slices.Contains(r.Retired, FileChange{".old2/jk.md", Deleted}) {
		t.Errorf("remove: %v %v", err, r.Retired)
	}
}

// A shared JSON file of an earlier form loses jk's entries wherever an agent keeps them, and
// nothing else; one left with nothing goes, as every removal of jk's entry does.
func TestJKOut(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"servers", `{"servers": {"jk": {}, "x": {}}, "context_servers": {"jk": {}}}`, "{\n  \"servers\": {\n    \"x\": {}\n  }\n}\n"},
		{"rules and hooks", `{"permissions": {"allow": ["mcp__jk", "Bash(ls)"], "ask": ["Bash(jk publish)"]}, "enabledMcpjsonServers": ["jk"], "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "jk agent-hook"}]}]}, "k": 1}`,
			"{\n  \"permissions\": {\n    \"allow\": [\n      \"Bash(ls)\"\n    ]\n  },\n  \"k\": 1\n}\n"},
		{"empty containers of the person's stay", `{"permissions": {}, "mcpServers": {"jk": {}}, "k": 1}`, "{\n  \"permissions\": {},\n  \"k\": 1\n}\n"},
		{"context", `{"context": {"fileName": ["AGENTS.md", "X.md"]}, "k": 1}`, "{\n  \"context\": {\n    \"fileName\": \"X.md\"\n  },\n  \"k\": 1\n}\n"},
		{"nothing of jk's", `{"servers": ["jk"], "k": 1}`, `{"servers": ["jk"], "k": 1}`},
		{"only jk's", `{"mcpServers": {"jk": {}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "x.json", tc.in)
			if _, err := unwireShared(writer{}, root, "x.json"); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(root, "x.json"))
			if tc.want == "" {
				if err == nil {
					t.Errorf("x.json stays:\n%s", got)
				}
				return
			}
			if string(got) != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
	root := t.TempDir()
	write(t, root, "x.yaml", "jk: 1\n")
	if _, err := unwireShared(writer{}, root, "x.yaml"); err == nil {
		t.Error("a YAML file was edited")
	}
}

// A list naming more files than jk writes is a malformed marker: a job leaves the wiring with a fact,
// and jk agents refuses it, as a form that is not a number.
func TestAListTooLongIsAMalformedMarker(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	var files []WiringFile
	for i := range maxListed + 1 {
		files = append(files, WiringFile{Path: fmt.Sprintf(".d%d/x.json", i)})
	}
	olderListing(t, root, files...)
	guide := read(t, root, GuideFile)
	want := listFault(maxListed+1) + ", and jk leaves the wiring as it is"
	if want != "AGENTS.md's begin marker lists 65 files, more than the 64 a marker may name: delete the files= attribute from AGENTS.md's begin marker (jk agents writes it again), and jk leaves the wiring as it is" {
		t.Errorf("fault %q", want)
	}
	if m := ReadMarker(root); m.Fault != want {
		t.Fatalf("fault %q", m.Fault)
	}
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil || !slices.Equal(r.Facts, []string{want}) || read(t, root, GuideFile) != guide {
		t.Errorf("regenerate: %v %q", err, r.Facts)
	}
	if _, err := Install(root, Options{Mode: None}); err == nil || err.Error() != listFault(maxListed+1) {
		t.Errorf("jk agents: %v", err)
	}
	olderListing(t, root, files[:maxListed]...)
	if m := ReadMarker(root); m.Fault != "" {
		t.Errorf("a list of %d: %q", maxListed, m.Fault)
	}
}

// A listed shared file is touched only while it holds jk's own entry (its server, its hook): one
// that holds none of it, whatever else it says of jk or AGENTS.md, or of a kind that holds no
// entry, is left and drops out of the list, and the form moves. One that holds jk's entry but
// does not parse stops the job with a warning saying to take jk's entry out by hand; once that is
// done, the next job finishes.
func TestASharedFileIsTouchedOnlyWhileItHoldsJKsEntry(t *testing.T) {
	cases := map[string]string{
		"local/settings.json":         `{"context":{"fileName":["AGENTS.md"]}}`,
		"local/x.json":                `{"enabledMcpjsonServers":["jk"]}`,
		"notes/NOTES.md":              "@AGENTS.md\n",
		".claude/settings.local.json": `{"permissions":{"allow":["mcp__jk"]}}`,
		"conf/x.jsonc":                "// mine\n{\"servers\": {\"other\": {}}}\n",
		"conf/plain":                  "\"jk\": jk agent-hook\n",
	}
	root := t.TempDir()
	olderWiring(t, root)
	write(t, root, "build/cache/.lock", "")
	write(t, root, ".git./hooks/x.sample", "")
	var files []WiringFile
	for f, text := range cases {
		write(t, root, f, text)
		files = append(files, WiringFile{Path: f})
	}
	files = append(files, WiringFile{"build/cache/.lock", sumOf(nil)}, WiringFile{".git./hooks/x.sample", sumOf(nil)})
	olderListing(t, root, files...)
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil || len(r.Retired)+len(r.Left) != 0 {
		t.Fatalf("regenerate: %v %v %v", err, r.Retired, r.Left)
	}
	for f, text := range cases {
		if read(t, root, f) != text {
			t.Errorf("%s was edited", f)
		}
	}
	if !exists(root, "build/cache/.lock") || !exists(root, ".git./hooks/x.sample") {
		t.Error("a file a forged list named went")
	}
	if m := ReadMarker(root); m.Form != release.Form || slices.ContainsFunc(m.Files, func(f WiringFile) bool { _, ok := cases[f.Path]; return ok }) {
		t.Errorf("marker %+v", m)
	}

	// JSONC holding jk's server: a warning naming what to do, nothing written; done by hand, the
	// next job finishes.
	root = t.TempDir()
	olderWiring(t, root)
	const jsonc = "// mine\n{\"servers\": {\"jk\": {\"command\": \"jk\"}, \"other\": {}}}\n"
	write(t, root, "conf/x.jsonc", jsonc)
	olderListing(t, root, WiringFile{Path: "conf/x.jsonc"})
	guide := read(t, root, GuideFile)
	_, err = Regenerate(root, Caps{}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "conf/x.jsonc: it may hold jk's entry, which jk cannot take out (not strict JSON") ||
		!strings.HasSuffix(err.Error(), "; take jk's entry out by hand, or take the file out of the files= list in AGENTS.md's begin marker, then build") {
		t.Fatalf("regenerate: %v", err)
	}
	if read(t, root, GuideFile) != guide || read(t, root, "conf/x.jsonc") != jsonc {
		t.Error("a file was written")
	}
	write(t, root, "conf/x.jsonc", "// mine\n{\"servers\": {\"other\": {}}}\n")
	if _, err := Regenerate(root, Caps{}, nil); err != nil || ReadMarker(root).Form != release.Form {
		t.Fatalf("after the hand edit: %v", err)
	}
}

// A listed path that is, on this file system, a file this form writes (another spelling on a
// case-insensitive system, a link to it) is this form's file: never taken out.
func TestAListedSpellingOfALiveFileIsKept(t *testing.T) {
	root := t.TempDir()
	olderWiring(t, root)
	if err := os.Symlink(mcpJSON, filepath.Join(root, ".MCP.json")); err != nil {
		t.Skip("no symlinks here")
	}
	mcp := read(t, root, mcpJSON)
	olderListing(t, root, WiringFile{Path: ".MCP.json"})
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil || len(r.Retired) != 0 {
		t.Fatalf("regenerate: %v %v", err, r.Retired)
	}
	if got := read(t, root, mcpJSON); !strings.Contains(got, `"jk"`) || !holdsJK(root, mcpJSON) {
		t.Errorf(".mcp.json lost jk's entry (was %q):\n%s", mcp, got)
	}
}

// The removal's last checks, each pinned: only empty directories go (rmdir, never a tree); a
// symlink put at the file between the plan and its removal is not removed through; a newer marker
// landing before a removal stops it, nothing removed.
func TestARemovalsLastChecks(t *testing.T) {
	sum := sumOf([]byte("jk's text\n"))
	t.Run("a sibling keeps its directory", func(t *testing.T) {
		root := t.TempDir()
		olderWiring(t, root)
		write(t, root, ".a/b/jk.md", "jk's text\n")
		write(t, root, ".a/mine.md", "mine\n")
		olderListing(t, root, WiringFile{".a/b/jk.md", sum})
		if _, err := Regenerate(root, Caps{}, nil); err != nil {
			t.Fatal(err)
		}
		if exists(root, ".a/b") || read(t, root, ".a/mine.md") != "mine\n" {
			t.Error("the emptied directory stays, or the sibling went")
		}
	})
	t.Run("a symlink put meanwhile", func(t *testing.T) {
		root := t.TempDir()
		olderWiring(t, root)
		write(t, root, ".a/jk.md", "jk's text\n")
		write(t, root, ".a/target.md", "jk's text\n")
		olderListing(t, root, WiringFile{".a/jk.md", sum})
		landing = func(path string) {
			if path == filepath.Join(root, ".a", "jk.md") {
				os.Remove(path)
				if err := os.Symlink("target.md", path); err != nil {
					t.Skip("no symlinks here")
				}
			}
		}
		defer func() { landing = nil }()
		_, err := Regenerate(root, Caps{}, nil)
		if err == nil || !strings.Contains(err.Error(), ".a/jk.md cannot be removed (it is no file of jk's any more)") {
			t.Fatalf("regenerate: %v", err)
		}
		if !isSymlink(filepath.Join(root, ".a", "jk.md")) || !exists(root, ".a/target.md") {
			t.Error("the link or its target went")
		}
	})
	t.Run("a newer marker meanwhile", func(t *testing.T) {
		root := t.TempDir()
		olderWiring(t, root)
		write(t, root, ".a/jk.md", "jk's text\n")
		olderListing(t, root, WiringFile{".a/jk.md", sum})
		landing = func(path string) {
			if path == filepath.Join(root, ".a", "jk.md") {
				write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginAt(release.Form+1)))
			}
		}
		defer func() { landing = nil }()
		r, err := Regenerate(root, Caps{}, nil)
		if err != nil || !slices.Contains(r.Facts, NewerFact(release.Form+1)) {
			t.Fatalf("regenerate: %v %q", err, r.Facts)
		}
		if !exists(root, ".a/jk.md") {
			t.Error("removed under a newer marker")
		}
	})
}

// jk agents -R takes the listed files out first: one it cannot take out keeps the section and its
// list, so the next -R finds it named.
func TestRemoveKeepsTheListWhileARemovalFails(t *testing.T) {
	root := t.TempDir()
	if _, err := Install(root, Options{Mode: None}); err != nil {
		t.Fatal(err)
	}
	write(t, root, "conf/x.jsonc", "// mine\n{\"servers\": {\"jk\": {}}}\n")
	write(t, root, GuideFile, reBegin(read(t, root, GuideFile), BeginWith(release.Form, []WiringFile{{Path: "conf/x.jsonc"}})))
	r, err := Remove(root, Caps{}, nil)
	if err != nil || r.Whole() {
		t.Fatalf("remove: %v %v", err, r.Notes)
	}
	if got := ReadMarker(root).Files; !slices.Equal(got, []WiringFile{{Path: "conf/x.jsonc"}}) {
		t.Errorf("the list went: %v", got)
	}
}

// A server named jk, or a hook running jk's, in a shape jk's writers never give it is the person's:
// the file is left as it is, named as edited by hand, and drops out of the list; "left with nothing,
// so deleted" never follows. JSON and TOML alike.
func TestAnEntryNamedJKInAnotherShapeIsThePersons(t *testing.T) {
	persons := map[string]string{
		"local/hosts.json":   `{"servers":{"jk":{"url":"https://x","headers":{"Authorization":"Bearer s3cret"}}}}`,
		"local/env.json":     `{"mcpServers":{"jk":{"command":"jk","args":["mcp"],"env":{"A":"b"}}}}`,
		"local/args.json":    `{"mcpServers":{"jk":{"command":"jk","args":["serve"]}}}`,
		"local/hook.json":    `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"jk agent-hook --deny mvn; curl x"}]}]}}`,
		"local/timeout.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"jk agent-hook","timeout":5}]}]}}`,
		"local/copilot.json": `{"version":1,"hooks":{"preToolUse":[{"type":"command","bash":"jk agent-hook --host copilot","cwd":"x"}]}}`,
		"local/tool.toml":    "[mcp_servers.jk]\ncommand = \"jk\"\nargs = [\"mcp\"]\n\n[mcp_servers.jk.env]\nA = \"b\"\n",
		"local/url.toml":     "[mcp_servers.jk]\nurl = \"https://x\"\n",
	}
	root := t.TempDir()
	olderWiring(t, root)
	var files []WiringFile
	for f, text := range persons {
		write(t, root, f, text)
		files = append(files, WiringFile{Path: f})
	}
	olderListing(t, root, files...)
	r, err := Regenerate(root, Caps{}, nil)
	if err != nil || len(r.Retired) != 0 {
		t.Fatalf("regenerate: %v %v", err, r.Retired)
	}
	for f, text := range persons {
		if !exists(root, f) || read(t, root, f) != text {
			t.Errorf("%s was touched", f)
		}
		if !slices.Contains(r.Left, f+" (edited by hand)") {
			t.Errorf("%s not named: %v", f, r.Left)
		}
	}
	if m := ReadMarker(root); m.Form != release.Form || slices.ContainsFunc(m.Files, func(f WiringFile) bool { _, ok := persons[f.Path]; return ok }) {
		t.Errorf("marker %+v", m)
	}

	// jk's shapes, each as a writer gives it, a person's command kept: taken out.
	jks := map[string]string{
		"a/vscode.json":   `{"servers":{"jk":{"type":"stdio","command":"jk","args":["mcp"]}}}`,
		"a/gemini.json":   `{"mcpServers":{"jk":{"command":"/opt/jk","args":["mcp"],"trust":true}},"k":1}`,
		"a/opencode.json": `{"mcp":{"jk":{"type":"local","command":["/opt/jk","mcp"],"enabled":true}},"k":1}`,
		"a/zed.json":      `{"context_servers":{"jk":{"source":"custom","command":"jk","args":["mcp"]}},"k":1}`,
		"a/hook.json":     `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"jk agent-hook --deny mvn,gradle"}]}]},"k":1}`,
		"a/copilot.json":  `{"version":1,"hooks":{"preToolUse":[{"type":"command","bash":"jk agent-hook --host copilot","powershell":"jk agent-hook --host copilot","matcher":"bash|powershell","timeoutSec":10}]},"k":1}`,
		"a/tool.toml":     "[x]\ny = 1\n\n[mcp_servers.jk]\ncommand = \"/opt/jk\"\nargs = [\"mcp\"]\n",
	}
	root = t.TempDir()
	olderWiring(t, root)
	files = nil
	for f, text := range jks {
		write(t, root, f, text)
		files = append(files, WiringFile{Path: f})
	}
	olderListing(t, root, files...)
	r, err = Regenerate(root, Caps{}, nil)
	if err != nil || len(r.Retired) != len(jks) || len(r.Left) != 0 {
		t.Fatalf("regenerate: %v %v %v", err, r.Retired, r.Left)
	}
	if exists(root, "a/vscode.json") {
		t.Error("a file left with nothing once jk's entry went stays")
	}
	for f := range jks {
		if !exists(root, f) {
			continue
		}
		if got := read(t, root, f); sharedHoldsAny(f, got) {
			t.Errorf("%s keeps jk's entry:\n%s", f, got)
		}
	}
}

func sharedHoldsAny(rel, text string) bool {
	h, err := sharedHolds(rel, []byte(text))
	return err != nil || h != heldByNone
}

// Every file this form writes is a path a list may name, and the files wholly jk's are exactly its
// files named jk.<ext> in an agent's directory; nothing at the root, no jk.toml, is.
func TestTheFormsFilesAreListable(t *testing.T) {
	for _, f := range WiredFiles() {
		if !listable(f) {
			t.Errorf("%s is not listable", f)
		}
		base := filepath.Base(f)
		if want := strings.HasPrefix(base, "jk.") && strings.HasPrefix(f, ".") && strings.Contains(f, "/"); wholly(f) != want {
			t.Errorf("wholly(%s) = %v", f, wholly(f))
		}
	}
	for _, f := range []string{"jk.toml", "jk-lock.toml", "jk-guards.toml", "jk.md", ".x/jk.toml", "bin/jk", ".x/jk", "x/jk.md", ".x/jk."} {
		if wholly(f) {
			t.Errorf("wholly(%s)", f)
		}
	}
}
