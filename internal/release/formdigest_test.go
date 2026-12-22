package release_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
)

var (
	updateFormDigest = flag.Bool("update-form-digest", false, "record the digest of what jk writes into projects under the current, unreleased form")
	formReleased     = flag.Bool("released", false, "with -update-form-digest: mark the current form released (the pre-tag checklist)")
)

const formDigestFile = "testdata/form-digest.txt"

// projectFiles is every file jk writes into a project, by its path: what jk agents --all writes
// into an empty one (with the shipped packs' agents parts), the same without the rename tool (the
// section's other text), the same at a group root, the same merged into a project's own files (a person's server, hook and
// note), and the encoding of a sample lock.
func projectFiles(t *testing.T) map[string]string {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join("..", "..", "packs", "*", "agents"))
	slices.Sort(dirs)
	var packs []agents.Pack
	for _, d := range dirs {
		p, err := agents.LoadPack(filepath.Base(filepath.Dir(d)), d)
		if err != nil {
			t.Fatal(err)
		}
		packs = append(packs, p)
	}
	files := map[string]string{}
	for _, v := range []struct {
		prefix string
		caps   agents.Caps
		group  bool
		own    map[string]string // the project's own files before jk agents
	}{
		{"", agents.Caps{Rename: true}, false, nil},
		{"norename/", agents.Caps{}, false, nil},
		{"group/", agents.Caps{Rename: true}, true, nil},
		{"merged/", agents.Caps{Rename: true}, false, map[string]string{
			"AGENTS.md":             "# The project's own notes\n\nKeep them.\n",
			".mcp.json":             `{"mcpServers": {"other": {"command": "x"}}}` + "\n",
			".claude/settings.json": `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "mine"}]}]}}` + "\n",
			".vscode/mcp.json":      `{"servers": {"other": {"type": "stdio", "command": "x"}}}` + "\n",
			"opencode.json":         `{"mcp": {"other": {"type": "local", "command": ["x"]}}}` + "\n",
		}},
	} {
		root := t.TempDir()
		for f, text := range v.own {
			p := filepath.Join(root, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := agents.Install(root, agents.Options{Mode: agents.All, Caps: v.caps, Packs: packs, Group: v.group}); err != nil {
			t.Fatal(err)
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			files[v.prefix+filepath.ToSlash(rel)] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	files[workspace.LockName] = sampleLock(t, release.Form)
	return files
}

// layoutFiles is the layout of what jk writes, which ReadsSince answers for: the lock's encoding
// and the wiring's markers, the begin marker with its list of files. It names one form always:
// which form a file is of is not its layout, and a move of release.Form alone is not a new one.
func layoutFiles(t *testing.T) map[string]string {
	const form = 1
	listed := agents.BeginWith(form, []agents.WiringFile{{Path: ".a/jk.md", Sum: "0123456789ab"}, {Path: ".b.json"}})
	return map[string]string{workspace.LockName: sampleLock(t, form), "markers": agents.BeginAt(form) + "\n" + listed + "\n" + agents.End + "\n"}
}

func sampleLock(t *testing.T, form int) string {
	t.Helper()
	lock := &workspace.Lock{Form: form,
		Inputs: map[string]string{"core": "sha256:" + strings.Repeat("a", 64)},
		Toolchains: []workspace.ToolchainPin{{Kind: "k", Toolchain: "toolchain:k:1.0", Version: "1.0", Request: "1", Exact: true, Members: []string{"m"},
			Downloads: []workspace.ToolchainDownload{{Platform: "linux/amd64", URL: "https://example.test/k", Digest: "sha256:" + strings.Repeat("b", 64), Archive: "tar.gz"}}}},
		Sources: []workspace.SourcePin{{Name: "s", Git: "https://example.test/s.git", Ref: "tag:v1", Path: "p", Commit: strings.Repeat("c", 40), Tree: strings.Repeat("d", 40)}},
		Packs:   map[string]json.RawMessage{"p": json.RawMessage(`{"a":"x\ny\n","n":1,"t":{"r":[{"k":true}]}}`)},
	}
	b, err := lock.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func digest(files map[string]string) string {
	h := sha256.New()
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Fprintf(h, "%d:%s%d:%s", len(n), n, len(files[n]), files[n])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// formRecord is testdata/form-digest.txt: the form and ReadsSince it was taken at, whether that
// form was released, the digests of the layout and of every file, and the form and layout digest
// of the last release.
type formRecord struct {
	form, readsSince int
	state            string
	layout, content  string
	releasedForm     int
	releasedLayout   string
}

// A tripwire (docs/design/project-form.md, "What moves the form"): the digest of every file jk
// writes into a project is recorded with the form it was taken at, and whether that form was
// released. Under an unreleased form a change is recorded with -update-form-digest; under a
// released one it fails until release.Form moves, since projects of that form already hold the
// old bytes. The layout (the lock's encoding, the wiring's markers) is held apart: when it differs
// from the last release's, release.ReadsSince must be release.Form (an older project's files are
// no longer read as they are). A pack's own lock section is not covered.
func TestFormDigest(t *testing.T) {
	if release.ReadsSince < 1 || release.ReadsSince > release.Form {
		t.Fatalf("release.ReadsSince %d is not a form from 1 to release.Form %d", release.ReadsSince, release.Form)
	}
	content, layout := digest(projectFiles(t)), digest(layoutFiles(t))
	rec := readFormDigest(t)
	write := func(state string) {
		r := formRecord{form: release.Form, readsSince: release.ReadsSince, state: state, layout: layout, content: content,
			releasedForm: rec.releasedForm, releasedLayout: rec.releasedLayout}
		if state == "released" {
			r.releasedForm, r.releasedLayout = release.Form, layout
		}
		text := fmt.Sprintf("# What jk writes into a project, digested (internal/release TestFormDigest).\nform %d reads-since %d %s\nlayout %s\ncontent %s\nreleased %d %s\n",
			r.form, r.readsSince, r.state, r.layout, r.content, r.releasedForm, r.releasedLayout)
		if err := os.WriteFile(formDigestFile, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if rec.releasedLayout != "-" && layout != rec.releasedLayout && (release.Form <= rec.releasedForm || release.ReadsSince != release.Form) {
		t.Fatalf("the layout of what jk writes into projects (the lock's encoding or the wiring's markers) changed since form %d was released: "+
			"move release.Form to %d and release.ReadsSince with it (form.go), so older projects' files are regenerated, not read as they are",
			rec.releasedForm, rec.releasedForm+1)
	}
	switch {
	case rec.form > release.Form:
		t.Fatalf("%s names form %d, newer than release.Form %d: forms never move back", formDigestFile, rec.form, release.Form)
	case rec.form == release.Form && content == rec.content && layout == rec.layout && rec.readsSince == release.ReadsSince:
		if *updateFormDigest && *formReleased && rec.state != "released" {
			write("released")
		}
	case rec.form == release.Form && rec.state == "released":
		t.Fatalf("the files jk writes into projects changed (%s, recorded %s) under form %d, which is released: "+
			"projects of that form hold the old bytes. Move release.Form to %d, then record with -update-form-digest",
			content, rec.content, rec.form, rec.form+1)
	case *updateFormDigest:
		state := "unreleased"
		if *formReleased {
			state = "released"
		}
		write(state)
	default:
		t.Fatalf("the files jk writes into projects changed (%s, recorded %s at form %d): the form %d is unreleased, so record it: go test ./internal/release -run TestFormDigest -update-form-digest",
			content, rec.content, rec.form, release.Form)
	}
}

func readFormDigest(t *testing.T) formRecord {
	t.Helper()
	rec := formRecord{releasedLayout: "-"}
	b, err := os.ReadFile(formDigestFile)
	if os.IsNotExist(err) {
		return rec
	}
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	bad := func(why string) {
		t.Fatalf("%s: %s (want `form <N> reads-since <N> released|unreleased`, `layout <digest>`, `content <digest>`, `released <N> <digest>|-`)", formDigestFile, why)
	}
	if len(lines) != 4 {
		bad("four lines")
	}
	f := strings.Fields(lines[0])
	if len(f) != 5 || f[0] != "form" || f[2] != "reads-since" || (f[4] != "released" && f[4] != "unreleased") {
		bad(lines[0])
	}
	rec.form, _ = strconv.Atoi(f[1])
	rec.readsSince, _ = strconv.Atoi(f[3])
	rec.state = f[4]
	for i, key := range []string{"layout", "content"} {
		k, v, ok := strings.Cut(lines[1+i], " ")
		if !ok || k != key {
			bad(lines[1+i])
		}
		if key == "layout" {
			rec.layout = v
		} else {
			rec.content = v
		}
	}
	r := strings.Fields(lines[3])
	if len(r) != 3 || r[0] != "released" {
		bad(lines[3])
	}
	rec.releasedForm, _ = strconv.Atoi(r[1])
	rec.releasedLayout = r[2]
	return rec
}
