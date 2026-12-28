package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile/osfiletest"
)

// nativeClaims are testClaims with a Go pack that also knows go.work (role workspace).
func nativeClaims(t *testing.T) *Claims {
	t.Helper()
	c, err := NewClaims(nil,
		PackClaim{Pack: "java", Toolchain: "jdk", Keys: []string{"version"}},
		PackClaim{Pack: "go", Toolchain: "go", NativeFiles: []NativeFile{
			{Pattern: "go.mod", Role: RoleTruth}, {Pattern: "go.work", Role: RoleWorkspace}, {Pattern: "go.sum", Role: RoleLock}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// lines is a fake workspace/members: the file's lines that are not blank, as the pack would answer.
func lines(asked *[]string) func(pack, dir, file string) ([]string, error) {
	return func(pack, dir, file string) ([]string, error) {
		*asked = append(*asked, pack+" "+file)
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(b), "broken") {
			return nil, errors.New("go.work:1: unknown directive")
		}
		return strings.Fields(string(b)), nil
	}
}

func TestOpenNativeWorkspace(t *testing.T) {
	top := t.TempDir()
	writeTree(t, top, map[string]string{
		// A go.work names two modules; a third module sits beside them unlisted.
		"work/go.work":            "app\nlib\n../outside\n",
		"work/app/go.mod":         "module app\n",
		"work/app/cmd/":           "",
		"work/lib/go.mod":         "module lib\n",
		"work/tools/go.mod":       "module tools\n",
		"work/docs/":              "",
		"rooted/go.work":          ".\nsub\n",
		"rooted/go.mod":           "module rooted\n",
		"rooted/sub/go.mod":       "module sub\n",
		"both/jk.toml":            "name = \"both\"\n[workspace]\nmembers = [\"m\"]\n",
		"both/go.work":            "m\nother\n",
		"both/m/go.mod":           "module m\n",
		"both/other/go.mod":       "module other\n",
		"javaws/jk.toml":          "name = \"javaws\"\n[workspace]\nmembers = [\"svc\", \"gotool\"]\n",
		"javaws/svc/jk.toml":      "name = \"svc\"\n[java]\nversion = 25\n",
		"javaws/gotool/go.mod":    "module gotool\n",
		"javaws/gotool/internal/": "",
		// A jk.toml of settings only beside a go.work: the go.work names the members.
		"settings/jk.toml":   "[env]\nrequire = [\"DB_URL\"]\n",
		"settings/go.work":   "a\n",
		"settings/a/go.mod":  "module a\n",
		"settings/b/go.mod":  "module b\n",
		"javaroot/jk.toml":   "name = \"j\"\n[java]\nversion = 25\n",
		"javaroot/go.work":   "g\n",
		"javaroot/g/go.mod":  "module g\n",
		"goroot/jk.toml":     "[go]\ntags = [\"x\"]\n",
		"goroot/go.work":     "a\nb\n",
		"goroot/a/go.mod":    "module a\n",
		"goroot/b/go.mod":    "module b\n",
		"gopack/jk.toml":     "name = \"g\"\npack = \"go\"\n",
		"gopack/go.work":     "a\n",
		"gopack/a/go.mod":    "module a\n",
		"mixedroot/jk.toml":  "name = \"m\"\npack = \"java\"\n[go]\n[java]\nversion = 25\n",
		"mixedroot/go.work":  "g\n",
		"mixedroot/g/go.mod": "module g\n",
	})
	var asked []string
	// The climb stops above the fixture: every ancestor listed up to / (a /var/tmp of 15,000
	// entries) cost a third of a second per Open.
	opts := LocateOptions{Load: LoadOptions{Claims: nativeClaims(t), NativeMembers: lines(&asked)}, Ceilings: []string{filepath.Dir(top)}}
	cases := []struct {
		start, root, member string
		members             []string
	}{
		{"work/app/cmd", "work", "app", []string{"app", "lib"}},
		{"work/lib", "work", "lib", []string{"app", "lib"}},
		{"work", "work", "", []string{"app", "lib"}},
		{"work/docs", "work", "", []string{"app", "lib"}},
		// A module the go.work does not list stands alone, as a project below an unlisting root.
		{"work/tools", "work/tools", ".", []string{"."}},
		{"rooted/sub", "rooted", "sub", []string{".", "sub"}},
		{"rooted", "rooted", ".", []string{".", "sub"}},
		// A jk.toml wins over a native workspace file in the same directory.
		{"both/m", "both", "m", []string{"m"}},
		{"both/other", "both/other", ".", []string{"."}},
		// A Java project and a Go module with no manifest of its own, in one jk.toml workspace.
		{"javaws/gotool/internal", "javaws", "gotool", []string{"svc", "gotool"}},
		{"settings/a", "settings", "a", []string{"a"}},
		{"settings", "settings", "", []string{"a"}},
		{"settings/b", "settings/b", ".", []string{"."}},
		// A jk.toml that is a pack's project is the project; the go.work beside it names nothing.
		{"javaroot", "javaroot", ".", []string{"."}},
		// Settings of the go.work's own pack are settings, and change no member.
		{"goroot", "goroot", "", []string{"a", "b"}},
		{"goroot/a", "goroot", "a", []string{"a", "b"}},
		{"gopack", "gopack", "", []string{"a"}},
		{"mixedroot", "mixedroot", ".", []string{"."}},
	}
	for _, c := range cases {
		t.Run(c.start, func(t *testing.T) {
			w, loc, err := Open(filepath.Join(top, c.start), opts)
			if err != nil {
				t.Fatal(err)
			}
			if w == nil {
				t.Fatal("no workspace")
			}
			r, _ := filepath.Rel(top, loc.Root)
			if filepath.ToSlash(r) != c.root || loc.Member != c.member || !slices.Equal(w.IDs(), c.members) {
				t.Fatalf("got root %q member %q members %v; want %q %q %v", r, loc.Member, w.IDs(), c.root, c.member, c.members)
			}
		})
	}
	w, _, err := Open(filepath.Join(top, "work"), opts)
	if err != nil {
		t.Fatal(err)
	}
	if w.Manifest != nil || w.Member("app").Primary != "go" {
		t.Fatalf("manifest %v, app's pack %q", w.Manifest, w.Member("app").Primary)
	}
	if sw, _, err := Open(filepath.Join(top, "settings", "a"), opts); err != nil || sw.Manifest == nil || len(sw.Manifest.Env.Require) != 1 {
		t.Fatalf("the settings jk.toml is not the workspace's manifest: %v", err)
	}
	// The go.work is part of the workspace's shape: an edit to it is a change.
	write := func(rel, text string) {
		if err := os.WriteFile(filepath.Join(top, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("work/go.work", "app\nlib\ntools\n")
	if changed, err := w.Fingerprint().Changed(); err != nil || !changed {
		t.Fatalf("go.work edit: changed %v, %v", changed, err)
	}
	if w, _, err = Open(filepath.Join(top, "work/tools"), opts); err != nil || !slices.Equal(w.IDs(), []string{"app", "lib", "tools"}) {
		t.Fatalf("after the edit: %v %v", w.IDs(), err)
	}

	// Without a lister, a go.work makes no workspace (the old behaviour).
	plain := LocateOptions{Load: LoadOptions{Claims: nativeClaims(t)}, Ceilings: opts.Ceilings}
	if w, loc, err := Open(filepath.Join(top, "work"), plain); err != nil || w != nil || loc.Root != "" {
		t.Fatalf("no lister: %v %q %v", w, loc.Root, err)
	}

	// What the file names must be projects; a pack that cannot read it says so, with the file.
	write("work/go.work", "app\ndocs\n")
	if _, _, err := Open(filepath.Join(top, "work"), opts); err == nil || !strings.Contains(err.Error(), "names docs") {
		t.Fatalf("a member with no project file: %v", err)
	}
	write("work/go.work", "broken\n")
	if _, _, err := Open(filepath.Join(top, "work"), opts); err == nil || !strings.Contains(err.Error(), "could not list its members") {
		t.Fatalf("a broken file: %v", err)
	}
	write("work/go.work", "../outside\n")
	if _, _, err := Open(filepath.Join(top, "work"), opts); err == nil || !strings.Contains(err.Error(), "names no member") {
		t.Fatalf("no member inside: %v", err)
	}
	if !slices.Contains(asked, "go go.work") {
		t.Fatalf("asked %v", asked)
	}
}

func TestOutputDir(t *testing.T) {
	top, home := t.TempDir(), t.TempDir()
	writeTree(t, top, map[string]string{"jk/jk.toml": "name = \"jk\"\n", "native/go.mod": "module x\n", "other/native/go.mod": "module y\n"})
	if got := OutputDir(home, filepath.Join(top, "jk")); got != filepath.Join(top, "jk", "target") {
		t.Errorf("with a jk.toml: %s", got)
	}
	a, b := OutputDir(home, filepath.Join(top, "native")), OutputDir(home, filepath.Join(top, "other", "native"))
	if !strings.HasPrefix(a, filepath.Join(home, "out", "native-")) || a == b {
		t.Errorf("native only: %s and %s", a, b)
	}
	if got := OutputDir("", filepath.Join(top, "native")); got != filepath.Join(top, "native", "target") {
		t.Errorf("no home: %s", got)
	}
}

// A root reached through a link and by its own path shares one output tree (macOS's /var/tmp is
// a link to /private/var/tmp, and jkd passes children the path as named).
func TestOutputDirThroughLink(t *testing.T) {
	top, home := t.TempDir(), t.TempDir()
	writeTree(t, top, map[string]string{"native/go.mod": "module x\n"})
	link := filepath.Join(t.TempDir(), "link")
	osfiletest.DirLink(t, filepath.Join(top, "native"), link)
	if a, b := OutputDir(home, filepath.Join(top, "native")), OutputDir(home, link); a != b {
		t.Errorf("through a link %s, by its path %s", b, a)
	}
}

// The retention pass removes the output trees of roots that are gone or chose jk.toml since,
// and keeps the rest and every tree that does not say whose it is.
func TestOrphanOutputDirs(t *testing.T) {
	top, home := t.TempDir(), t.TempDir()
	writeTree(t, top, map[string]string{"live/go.mod": "module a\n", "gone/go.mod": "module b\n", "chose/go.mod": "module c\n"})
	for _, r := range []string{"live", "gone", "chose"} {
		if err := NoteOutputDir(home, filepath.Join(top, r)); err != nil {
			t.Fatal(err)
		}
	}
	if err := NoteOutputDir(home, filepath.Join(top, "live")); err != nil { // once is enough
		t.Fatal(err)
	}
	unknown := filepath.Join(home, "out", "unknown-0123")
	if err := os.MkdirAll(unknown, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(top, "gone")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, top, map[string]string{"chose/jk.toml": "name = \"c\"\n"})
	got := OrphanOutputDirs(home)
	slices.Sort(got)
	var names []string
	for _, g := range got {
		names = append(names, strings.SplitN(filepath.Base(g), "-", 2)[0])
	}
	if !slices.Equal(names, []string{"chose", "gone"}) {
		t.Errorf("orphans %v (%v)", names, got)
	}
	// A root with a jk.toml has its outputs in its tree: nothing to note under the home.
	before, _ := os.ReadDir(filepath.Join(home, "out"))
	if err := NoteOutputDir(home, filepath.Join(top, "chose")); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadDir(filepath.Join(home, "out")); len(after) != len(before) {
		t.Errorf("noted a jk.toml root under the home")
	}
}

// A workspace file that is one only when it holds a text (a manifest that names its members):
// the climb passes a member's own file of that name to the root whose file holds it, a file
// without it is a plain marker and the pack is never asked about it, and a claim may not put the
// condition on another role.
func TestOpenNativeWorkspaceContains(t *testing.T) {
	c, err := NewClaims(nil, PackClaim{Pack: "web", NativeFiles: []NativeFile{
		{Pattern: "pkg.json", Role: RoleMarker}, {Pattern: "pkg.json", Role: RoleWorkspace, Contains: `"members"`}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewClaims(nil, PackClaim{Pack: "web", NativeFiles: []NativeFile{{Pattern: "pkg.json", Role: RoleMarker, Contains: "x"}}}); err == nil || !strings.Contains(err.Error(), "role workspace only") {
		t.Fatalf("contains on a marker: %v", err)
	}
	top := t.TempDir()
	writeTree(t, top, map[string]string{
		"mono/pkg.json":          `{"members": ["a", "b"]}`,
		"mono/a/pkg.json":        `{"name": "a"}`,
		"mono/a/src/":            "",
		"mono/b/pkg.json":        `{"name": "b"}`,
		"mono/unlisted/pkg.json": `{"name": "u"}`,
		"lone/pkg.json":          `{"name": "lone"}`,
	})
	var asked []string
	list := func(pack, dir, file string) ([]string, error) {
		asked = append(asked, pack+" "+filepath.Base(dir))
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return nil, err
		}
		var out []string
		if i := strings.Index(string(b), "["); i >= 0 {
			for _, f := range strings.Split(strings.Trim(string(b[i:]), "[]} \n"), ",") {
				out = append(out, strings.Trim(f, `" `))
			}
		}
		return append([]string{"."}, out...), nil
	}
	opts := LocateOptions{Load: LoadOptions{Claims: c, NativeMembers: list}, Ceilings: []string{filepath.Dir(top)}}
	cases := []struct {
		start, root, member string
		members             []string
	}{
		{"mono/a/src", "mono", "a", []string{".", "a", "b"}},
		{"mono/b", "mono", "b", []string{".", "a", "b"}},
		{"mono", "mono", ".", []string{".", "a", "b"}},
		{"mono/unlisted", "mono", ".", []string{".", "a", "b"}},
		{"lone", "lone", ".", []string{"."}},
	}
	for _, cs := range cases {
		t.Run(cs.start, func(t *testing.T) {
			w, loc, err := Open(filepath.Join(top, cs.start), opts)
			if err != nil || w == nil {
				t.Fatalf("%v %v", w, err)
			}
			r, _ := filepath.Rel(top, loc.Root)
			if filepath.ToSlash(r) != cs.root || loc.Member != cs.member || !slices.Equal(w.IDs(), cs.members) {
				t.Fatalf("got root %q member %q members %v; want %q %q %v", r, loc.Member, w.IDs(), cs.root, cs.member, cs.members)
			}
		})
	}
	for _, a := range asked {
		if a != "web mono" {
			t.Fatalf("asked about a file that names no members: %v", asked)
		}
	}
	// The workspace file is part of the shape: a member added to it is a change.
	w, _, err := Open(filepath.Join(top, "mono"), opts)
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, top, map[string]string{"mono/pkg.json": `{"members": ["a", "b", "unlisted"]}`})
	if changed, err := w.Fingerprint().Changed(); err != nil || !changed {
		t.Fatalf("workspace file edit: changed %v, %v", changed, err)
	}
}

// A project's output tree ignores itself: git and ripgrep (an agent's Grep and Glob) skip what jk
// wrote there with no line in the project's .gitignore. A file the tree already has is kept.
func TestOutputTreeIgnoresItself(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{"jk.toml": "name = \"p\"\n", "src/a.txt": "needle\n"})
	if err := NoteOutputDir(home, root); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, OutputDirName)
	b, err := os.ReadFile(filepath.Join(out, OutputIgnoreFile))
	if err != nil || !strings.HasSuffix(string(b), "\n*\n") {
		t.Fatalf("%s: %q %v", OutputIgnoreFile, b, err)
	}
	writeTree(t, out, map[string]string{"jk-results.md": "needle\n", "web/report.xml": "needle\n"})

	if git, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command(git, "-c", "core.excludesFile=", "init", "-q", root)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "HOME="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		cmd = exec.Command(git, "status", "--porcelain", "--untracked-files=all")
		cmd.Dir, cmd.Env = root, append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "HOME="+home)
		st, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(st), OutputDirName) || !strings.Contains(string(st), "src/a.txt") {
			t.Errorf("git status:\n%s", st)
		}
	}
	if rg, err := exec.LookPath("rg"); err == nil {
		cmd := exec.Command(rg, "-l", "needle")
		cmd.Dir = root
		found, _ := cmd.Output()
		if got := strings.TrimSpace(filepath.ToSlash(string(found))); got != "src/a.txt" {
			t.Errorf("rg -l needle: %q", got)
		}
	}

	own := []byte("*.log\n")
	if err := os.WriteFile(filepath.Join(out, OutputIgnoreFile), own, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NoteOutputDir(home, root); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, OutputIgnoreFile)); string(b) != string(own) {
		t.Errorf("the tree's own %s was rewritten: %q", OutputIgnoreFile, b)
	}
}

// An output tree that is a link out of the workspace is never written through.
func TestOutputIgnoreNotThroughALink(t *testing.T) {
	root, home, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{"jk.toml": "name = \"p\"\n"})
	if err := os.Symlink(elsewhere, filepath.Join(root, OutputDirName)); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if err := NoteOutputDir(home, root); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
		t.Errorf("written through the link: %v", ents)
	}
}
