package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// markedRig is one jk home (a CAS and an action cache) and checkouts of one project under one
// root, whose node_modules is the install action's marked output.
type markedRig struct {
	t     *testing.T
	root  string
	cas   *cas.Store
	cache *action.Cache
	m     *Manager
}

func newMarkedRig(t *testing.T, opts ...action.Option) *markedRig {
	t.Helper()
	root := t.TempDir()
	st, err := cas.Open(filepath.Join(root, "home", "cas"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := action.New(filepath.Join(root, "home", "ac"), st, opts...)
	if err != nil {
		t.Fatal(err)
	}
	m := New(Config{WorkspaceRoot: root, OutputRoot: filepath.Join(root, "home", "out"), Cache: c, Logf: t.Logf})
	shutDownAtEnd(t, func() *Manager { return m })
	return &markedRig{t: t, root: root, cas: st, cache: c, m: m}
}

var modulesDecl = protocol.OutputDecl{Name: "modules", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember,
	Store: protocol.StoreMarked, Marker: "node_modules/.package-lock.json", Optional: true}

// install is the install action of the checkout at dir: the lock and the manifest as inputs, an
// environment variable, a key value.
func (r *markedRig) install(dir string, change func(*protocol.Action)) *PlannedAction {
	a := protocol.Action{ID: ".:node:install", Kind: "node:install", Member: ".",
		Toolchain: "toolchain:node:24.15.0",
		Inputs: []protocol.Input{{Role: "manifest", Path: "package.json"}, {Role: "lock", Path: "package-lock.json"},
			{Role: "config", Glob: ".npmrc"}, {Role: "env", Env: "JK_MARKED_TEST_ENV"}},
		Outputs: []protocol.OutputDecl{modulesDecl},
		Key:     protocol.KeyMaterial{Version: "node-test", Material: []protocol.KeyItem{value("manager", "npm 11.13.0"), value("platform", "linux/amd64")}},
	}
	if change != nil {
		change(&a)
	}
	return &PlannedAction{Action: a, Root: dir, Dir: dir, OutDir: filepath.Join(r.root, "home", "out", filepath.Base(dir))}
}

func value(name, v string) protocol.KeyItem { return protocol.KeyItem{Name: name, Value: &v} }

// checkout writes a project's sources (the files the install reads, and the workspace packages
// node_modules links to) into a new directory under the rig's root.
func (r *markedRig) checkout(name string) string {
	dir := filepath.Join(r.root, name)
	for rel, body := range map[string]string{
		"package.json":              `{"name":"mono","workspaces":["packages/*"]}`,
		"package-lock.json":         `{"lockfileVersion":3}`,
		"packages/web/index.js":     "module.exports = 1\n",
		"packages/lib/cli.js":       "#!/usr/bin/env node\n",
		"packages/lib/package.json": `{"name":"@mono/lib"}`,
	} {
		writeTestFile(r.t, filepath.Join(dir, filepath.FromSlash(rel)), body, 0o644)
	}
	return dir
}

func writeTestFile(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// dirLink links p to the directory target (relative to p's directory) as npm does: a symbolic
// link, or on Windows a junction to the absolute path.
func dirLink(t *testing.T, target, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := osfile.MakeJunction(filepath.Join(filepath.Dir(p), filepath.FromSlash(target)), p); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

// npmTree writes what npm ci writes into dir's node_modules: packages of small files and one big
// one (cloned, not copied, where the file system can), an executable, an empty directory, .bin
// links, the workspace's own packages linked (out of node_modules, into the checkout), a scoped
// package, and the marker last.
func npmTree(t *testing.T, dir string) {
	nm := filepath.Join(dir, "node_modules")
	big := strings.Repeat("0123456789abcdef", (cas.CloneMinBytes+4096)/16)
	writeTestFile(t, filepath.Join(nm, "typescript/package.json"), `{"name":"typescript","bin":{"tsc":"bin/tsc"}}`, 0o644)
	writeTestFile(t, filepath.Join(nm, "typescript/bin/tsc"), "#!/usr/bin/env node\nrequire('../lib/tsc.js')\n", 0o755)
	writeTestFile(t, filepath.Join(nm, "typescript/lib/tsc.js"), big, 0o644)
	writeTestFile(t, filepath.Join(nm, "@scope/pkg/index.js"), "exports.x = 1\n", 0o644)
	if err := os.MkdirAll(filepath.Join(nm, "esbuild/empty/deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(nm, "esbuild/install.js"), "// writes bin/esbuild\n", 0o644)
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(filepath.Join(nm, ".bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../typescript/bin/tsc", filepath.Join(nm, ".bin/tsc")); err != nil {
			t.Fatal(err)
		}
	} else {
		writeTestFile(t, filepath.Join(nm, ".bin/tsc.cmd"), "@node \"%~dp0\\..\\typescript\\bin\\tsc\" %*\r\n", 0o644)
	}
	dirLink(t, "../packages/web", filepath.Join(nm, "web"))
	dirLink(t, "../../packages/lib", filepath.Join(nm, "@mono", "lib"))
	writeTestFile(t, filepath.Join(nm, ".package-lock.json"), `{"lockfileVersion":3,"packages":{}}`, 0o644)
}

// snapshot is every entry of the tree at root: a file's digest and executable bit, a directory,
// a link's target (a junction's relative to it, so two checkouts compare).
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if target, junction, ok, err := osfile.ReadTreeLink(p, de.Type()); err != nil {
			return err
		} else if ok {
			if junction {
				r, _ := filepath.Rel(filepath.Dir(p), target)
				out[rel] = "junction " + filepath.ToSlash(r)
			} else {
				out[rel] = "link " + filepath.ToSlash(target)
			}
			return nil
		}
		switch {
		case de.IsDir():
			out[rel] = "dir"
		case de.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			fi, _ := de.Info()
			h := sha256.Sum256(b)
			out[rel] = "file " + hex.EncodeToString(h[:]) + map[bool]string{true: " exec", false: ""}[runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 != 0]
		default:
			out[rel] = "other " + de.Type().String()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// store runs nothing: it collects dir's node_modules as the install's output and stores it under
// the action's key, as Run does after the install.
func (r *markedRig) store(pa *PlannedAction) (storedOutputs, map[string]OutputInfo) {
	r.t.Helper()
	ctx := context.Background()
	x := r.m.Executor(&Plan{}, RunOptions{})
	p, err := x.prepare(ctx, pa)
	if err != nil {
		r.t.Fatal(err)
	}
	outs := map[string]OutputInfo{}
	for _, o := range pa.Outputs {
		outs[o.Name] = OutputInfo{Path: pa.outputPath(o), Kind: o.Kind}
	}
	st, err := collect(ctx, pa, outs, nil, keeping{cache: r.cache, here: r.m.here})
	if err != nil {
		r.t.Fatal(err)
	}
	if st.unrestorable != "" {
		return st, outs
	}
	spec := p.spec
	spec.Derived = map[string]string{}
	for name, o := range outs {
		spec.Derived["content:"+name] = o.Content
		if o.Marker != "" {
			spec.Derived["marker:"+name] = o.Marker
		}
	}
	if err := x.store(ctx, pa, spec, outs, st); err != nil {
		r.t.Fatal(err)
	}
	return st, outs
}

// check is the cache check of pa in a new job: true when it hit (and restored what was stale).
func (r *markedRig) check(pa *PlannedAction) bool {
	r.t.Helper()
	x := r.m.Executor(&Plan{}, RunOptions{})
	hit, err := x.Check(context.Background(), &sched.Node{ID: pa.ID, Data: pa})
	if err != nil {
		r.t.Fatal(err)
	}
	return hit
}

func sameSnapshot(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if maps.Equal(got, want) {
		return
	}
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if got[k] != want[k] {
			t.Errorf("%s: %s is %q, want %q", what, k, got[k], want[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: %s is there (%q), and was not", what, k, got[k])
		}
	}
}

// TestMarkedTreeRestoredExactly: node_modules as npm ci leaves it, stored as a marked output, comes
// back into another checkout's empty place byte for byte: every file's bytes and executable bit,
// the empty directories, the .bin links, the workspace packages' links (junctions on Windows,
// pointing into the new checkout), the marker. A hit on the tree as it is restores nothing and
// keeps what a build wrote under it since; another marker in its place restores it whole again.
func TestMarkedTreeRestoredExactly(t *testing.T) {
	r := newMarkedRig(t)
	first := r.checkout("first")
	npmTree(t, first)
	want := snapshot(t, filepath.Join(first, "node_modules"))
	if st, _ := r.store(r.install(first, nil)); st.unrestorable != "" {
		t.Fatalf("not stored: %s", st.unrestorable)
	}

	second := r.checkout("second")
	if !r.check(r.install(second, nil)) {
		t.Fatal("a fresh checkout of the same project missed")
	}
	nm := filepath.Join(second, "node_modules")
	sameSnapshot(t, "restored", snapshot(t, nm), want)
	if runtime.GOOS == "windows" {
		if target, junction, ok, _ := osfile.ReadTreeLink(filepath.Join(nm, "web"), fs.ModeIrregular); !ok || !junction || !strings.EqualFold(filepath.Clean(target), filepath.Join(second, "packages", "web")) {
			t.Errorf("node_modules/web is %q (junction %v), want a junction to the new checkout's packages/web", target, junction)
		}
	}
	if b, err := os.ReadFile(filepath.Join(nm, "web", "index.js")); err != nil || string(b) != "module.exports = 1\n" {
		t.Errorf("the workspace link does not reach the checkout's package: %q %v", b, err)
	}

	// A build's cache under node_modules: the marker is unchanged, so the tree is kept as it is.
	writeTestFile(t, filepath.Join(nm, ".vite/deps/x.js"), "cached\n", 0o644)
	if !r.check(r.install(second, nil)) {
		t.Fatal("a hit on the tree as it is missed")
	}
	if _, err := os.Stat(filepath.Join(nm, ".vite/deps/x.js")); err != nil {
		t.Errorf("a hit on a current tree removed what a build wrote under it: %v", err)
	}

	// Another install's marker: the tree is not this key's, and is restored whole.
	writeTestFile(t, filepath.Join(nm, ".package-lock.json"), `{"other":true}`, 0o644)
	writeTestFile(t, filepath.Join(nm, "typescript/lib/tsc.js"), "edited", 0o644)
	if !r.check(r.install(second, nil)) {
		t.Fatal("a stale tree with a record missed")
	}
	sameSnapshot(t, "restored over another tree", snapshot(t, nm), want)
}

// TestMarkedKeyInputs: a restore happens only under the key of the install that made the tree:
// any key input differing (the lock, the manifest, the manager's settings file, an environment
// variable, the toolchain, a key value such as the manager's version or the platform, the output
// itself) is a miss that lays nothing down; the same inputs restore.
func TestMarkedKeyInputs(t *testing.T) {
	r := newMarkedRig(t)
	first := r.checkout("first")
	npmTree(t, first)
	r.store(r.install(first, nil))
	t.Setenv("JK_MARKED_TEST_ENV", "")
	os.Unsetenv("JK_MARKED_TEST_ENV")
	cases := []struct {
		name   string
		edit   func(dir string)
		change func(*protocol.Action)
	}{
		{name: "lock", edit: func(dir string) {
			writeTestFile(t, filepath.Join(dir, "package-lock.json"), `{"lockfileVersion":3,"x":1}`, 0o644)
		}},
		{name: "manifest", edit: func(dir string) { writeTestFile(t, filepath.Join(dir, "package.json"), `{"name":"mono2"}`, 0o644) }},
		{name: "npmrc", edit: func(dir string) { writeTestFile(t, filepath.Join(dir, ".npmrc"), "omit=dev\n", 0o644) }},
		{name: "environment", edit: func(string) { t.Setenv("JK_MARKED_TEST_ENV", "production") }},
		{name: "node", change: func(a *protocol.Action) { a.Toolchain = "toolchain:node:22.12.0" }},
		{name: "manager", change: func(a *protocol.Action) { a.Key.Material[0] = value("manager", "npm 10.9.0") }},
		{name: "platform", change: func(a *protocol.Action) { a.Key.Material[1] = value("platform", "linux/arm64") }},
		{name: "marker", change: func(a *protocol.Action) { a.Outputs[0].Marker = "node_modules/.other" }},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := r.checkout("miss" + string(rune('a'+i)))
			if c.edit != nil {
				c.edit(dir)
			}
			if r.check(r.install(dir, c.change)) {
				t.Fatal("hit")
			}
			if _, err := os.Lstat(filepath.Join(dir, "node_modules")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a miss laid node_modules down (%v)", err)
			}
		})
		os.Unsetenv("JK_MARKED_TEST_ENV")
	}
	if !r.check(r.install(r.checkout("same"), nil)) {
		t.Error("the same inputs missed: the cases above prove nothing")
	}
}

// TestMarkedTreeNeverSharesBytes: a restored tree is copies or clones, never hard links to the
// cache's blobs, even when the cache's own restores may link (cas.CloneLinkOrCopy): a person or a
// tool editing node_modules in place (a write, a truncation, a chmod) leaves every blob whole, and
// the next checkout gets the tree as stored. The same edits through a hard-linked restore
// (RestoreMapped under CloneLinkOrCopy) reach the blob: the cache then holds bytes that are not
// its name's, which is why the marked restore never links.
func TestMarkedTreeNeverSharesBytes(t *testing.T) {
	r := newMarkedRig(t, action.WithMaterializeMode(cas.CloneLinkOrCopy))
	first := r.checkout("first")
	npmTree(t, first)
	want := snapshot(t, filepath.Join(first, "node_modules"))
	r.store(r.install(first, nil))
	second := r.checkout("second")
	if !r.check(r.install(second, nil)) {
		t.Fatal("missed")
	}
	rec, ok := r.cache.Restorable(context.Background(), mustKey(t, r, r.install(second, nil)), action.Want{})
	if !ok {
		t.Fatal("no record")
	}
	var blobs []os.FileInfo
	if err := r.cas.Walk(func(b cas.Info) error {
		fi, err := os.Stat(r.cas.Path(b.Digest))
		blobs = append(blobs, fi)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	edited := 0
	for name, was := range want {
		if !strings.HasPrefix(was, "file ") {
			continue
		}
		p := filepath.Join(second, "node_modules", filepath.FromSlash(name))
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(blobs, func(b os.FileInfo) bool { return os.SameFile(fi, b) }) {
			t.Errorf("%s is the cache's blob itself (a hard link)", name)
		}
		// Edit it in place: chmod, then write over it without replacing it.
		if err := os.Chmod(p, 0o666); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("edited in place\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
		edited++
	}
	if edited < 5 {
		t.Fatalf("edited %d files: the test proves little", edited)
	}
	for name, out := range rec.Outputs {
		if err := r.cas.Verify(out.Blob); err != nil {
			t.Errorf("blob of %s after the edits: %v", name, err)
		}
	}
	third := r.checkout("third")
	if !r.check(r.install(third, nil)) {
		t.Fatal("missed after the edits")
	}
	sameSnapshot(t, "restored after edits elsewhere", snapshot(t, filepath.Join(third, "node_modules")), want)

	// What a hard-linked restore would do: the same edit reaches the blob.
	if runtime.GOOS == "windows" {
		return // the cache never links there (its blobs carry no read-only guard)
	}
	linked := filepath.Join(r.root, "linked")
	reached := false
	for name, out := range rec.Outputs {
		if name == recIndex+"modules" {
			reached = true
			if ok, err := r.cache.RestoreMapped(context.Background(), rec, func(rel string) string {
				if rel == name {
					return filepath.Join(linked, "index")
				}
				return ""
			}); err != nil || !ok {
				t.Fatal(ok, err)
			}
			p := filepath.Join(linked, "index")
			fi, _ := os.Stat(p)
			bi, _ := os.Stat(r.cas.Path(out.Blob))
			if !os.SameFile(fi, bi) {
				t.Skip("this file system made no hard link: nothing to show")
			}
			if err := os.Chmod(p, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("edited through a link\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := r.cas.Verify(out.Blob); !errors.Is(err, cas.ErrCorrupt) {
				t.Errorf("an edit through a hard link left the blob whole (%v): the guard above guards nothing", err)
			}
		}
	}
	if !reached {
		t.Fatal("no index in the record")
	}
}

func mustKey(t *testing.T, r *markedRig, pa *PlannedAction) action.Key {
	t.Helper()
	p, err := r.m.Executor(&Plan{}, RunOptions{}).prepare(context.Background(), pa)
	if err != nil {
		t.Fatal(err)
	}
	return p.spec.Key
}

// TestMarkedRestoreCutShort: a record with a blob missing, or whose bytes are no longer its own
// (rot, or a power loss: blobs are not synced), restores nothing, whichever of its blobs that is (a
// miss: the tool runs), and leaves no half tree, above all no marker, which would make the next
// build take it for whole. The tree the tool then writes is stored whole again: a rotten blob of
// the right size does not stay to answer for it.
func TestMarkedRestoreCutShort(t *testing.T) {
	r := newMarkedRig(t)
	first := r.checkout("first")
	npmTree(t, first)
	want := snapshot(t, filepath.Join(first, "node_modules"))
	r.store(r.install(first, nil))
	rec, ok := r.cache.Restorable(context.Background(), mustKey(t, r, r.install(first, nil)), action.Want{})
	if !ok {
		t.Fatal("no record")
	}
	spoil := map[string]func(p string, size int64) error{
		"missing": func(p string, _ int64) error { return os.Remove(p) },
		"rotten": func(p string, size int64) error {
			if err := os.Chmod(p, 0o600); err != nil {
				return err
			}
			return os.WriteFile(p, bytes.Repeat([]byte("?"), int(size)), 0o600)
		},
		"torn": func(p string, size int64) error {
			if err := os.Chmod(p, 0o600); err != nil {
				return err
			}
			return os.Truncate(p, size/2)
		},
	}
	kinds := map[string]bool{}
	n := 0
	for name, out := range rec.Outputs {
		kind, _, _ := strings.Cut(name, "/")
		kinds[kind] = true
		for how, do := range spoil {
			what := name + " " + how
			if err := do(r.cas.Path(out.Blob), out.Size); err != nil {
				t.Fatal(err)
			}
			n++
			dir := r.checkout(fmt.Sprintf("cut%d", n))
			if r.check(r.install(dir, nil)) {
				t.Fatalf("%s: hit", what)
			}
			if _, err := os.Lstat(filepath.Join(dir, "node_modules")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: a restore cut short left node_modules behind (%v)", what, err)
			}
			npmTree(t, dir)
			r.store(r.install(dir, nil))
			next := r.checkout(fmt.Sprintf("next%d", n))
			if !r.check(r.install(next, nil)) {
				t.Fatalf("%s: missed after the tool ran again", what)
			}
			sameSnapshot(t, what, snapshot(t, filepath.Join(next, "node_modules")), want)
		}
	}
	for _, k := range []string{"@tree", "@index", "@links"} {
		if !kinds[k] {
			t.Errorf("the record names no %s blob: %v", k, kinds)
		}
	}
}

// TestMarkedTreeUnrestorable: a tree another checkout could not get back as it is (a link out of
// the member, a symbolic link to an absolute path) is not stored; a tree whose links stay in the
// member is.
func TestMarkedTreeUnrestorable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows; the junction cases are TestMarkedTreeRestoredExactly's")
	}
	cases := []struct {
		name, target string
		ok           bool
	}{
		{"in the tree", "typescript", true},
		{"into the member", "../packages/web", true},
		{"out of the member", "../../elsewhere", false},
		{"absolute", "/usr/lib", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newMarkedRig(t)
			dir := r.checkout("first")
			npmTree(t, dir)
			if err := os.Symlink(c.target, filepath.Join(dir, "node_modules", "probe")); err != nil {
				t.Fatal(err)
			}
			st, _ := r.store(r.install(dir, nil))
			if (st.unrestorable == "") != c.ok {
				t.Errorf("unrestorable %q, want stored %v", st.unrestorable, c.ok)
			}
		})
	}
}

// TestMakeShapeRefusesCrafted: a shape blob collect never writes is refused before anything is
// made.
func TestMakeShapeRefusesCrafted(t *testing.T) {
	for _, line := range []string{
		"../x\x00y",
		"a\x00/etc",
		"a\x00../../../out",
		"a\x00b\x00weird",
		"d\x00x\x00dir",
		"a\x00",
	} {
		root := filepath.Join(t.TempDir(), "node_modules")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := makeShape([]byte(line+"\n"), root, "node_modules"); err == nil {
			t.Errorf("%q made", line)
		}
	}
}

// TestMarkedMarkerLaidLast: everything of a restored tree is in place before its marker is: a
// restore cut short at any point before (a crash) leaves a tree without one, which the next
// build removes and restores again rather than taking it for whole.
func TestMarkedMarkerLaidLast(t *testing.T) {
	r := newMarkedRig(t)
	first := r.checkout("first")
	npmTree(t, first)
	want := snapshot(t, filepath.Join(first, "node_modules"))
	r.store(r.install(first, nil))
	second := r.checkout("second")
	nm := filepath.Join(second, "node_modules")
	seen := false
	beforeMarkers = func(*PlannedAction) {
		seen = true
		got := snapshot(t, nm)
		if _, ok := got[".package-lock.json"]; ok {
			t.Error("the marker is in place before the rest of the tree is done")
		}
		if _, ok := got[".package-lock.json.jk-restore"]; !ok {
			t.Error("the marker is not staged beside its place")
		}
		delete(got, ".package-lock.json.jk-restore")
		w := maps.Clone(want)
		delete(w, ".package-lock.json")
		sameSnapshot(t, "before the marker", got, w)
	}
	defer func() { beforeMarkers = nil }()
	if !r.check(r.install(second, nil)) {
		t.Fatal("missed")
	}
	if !seen {
		t.Fatal("the restore did not reach its markers")
	}
	sameSnapshot(t, "restored", snapshot(t, nm), want)
}
