package pack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// victimTree is a directory outside the workspace laid out like an output tree (a file where
// each member's outputs would go); intact reports whether it is still all there.
func victimTree(t *testing.T) (dir string, intact func() bool) {
	t.Helper()
	dir = t.TempDir()
	var files []string
	for _, m := range []string{"lib", "app"} {
		f := filepath.Join(dir, m, "precious.txt")
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return dir, func() bool {
		for _, f := range files {
			if b, err := os.ReadFile(f); err != nil || string(b) != "keep\n" {
				return false
			}
		}
		ents, _ := os.ReadDir(filepath.Join(dir, "lib"))
		return len(ents) == 1
	}
}

func failedWith(r *sched.Result, text string) bool {
	if r.Success {
		return false
	}
	for _, n := range r.Nodes {
		if n.Err != nil && strings.Contains(n.Err.Error(), text) {
			return true
		}
	}
	return false
}

// A link anywhere between the workspace root and an output (the output root itself, a member's
// directory in it, a directory an earlier run left there) refuses the action before anything is
// cleared, run or restored through it: nothing outside the workspace is touched. A link into a
// directory the user named in their own configuration passes.
func TestOutputsNeverThroughALink(t *testing.T) {
	cases := []struct {
		name string
		link func(ws, victim string) error
	}{
		{"output root", func(ws, victim string) error { return os.Symlink(victim, filepath.Join(ws, "target")) }},
		{"member directory", func(ws, victim string) error {
			if err := os.MkdirAll(filepath.Join(ws, "target"), 0o755); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(victim, "lib"), filepath.Join(ws, "target", "lib"))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWS(t, []string{"toy"})
			lib, app := libApp(w, "toy")
			victim, intact := victimTree(t)
			if err := tc.link(filepath.Join(w.root, "ws"), victim); err != nil {
				t.Skip("no links here:", err)
			}
			r := w.run(context.Background(), w.plan(lib, app))
			if !intact() {
				t.Fatalf("a build cleared or wrote through a link out of the workspace: %v", statuses(r))
			}
			if !failedWith(r, "is a link") {
				t.Fatalf("a build through a link: %v", statuses(r))
			}
		})
	}

	// A cache restore (outputs gone, then the directory replaced by a link) is judged the same.
	t.Run("restore", func(t *testing.T) {
		w := newWS(t, []string{"toy"})
		lib, app := libApp(w, "toy")
		if r := w.run(context.Background(), w.plan(lib, app)); !r.Success {
			t.Fatalf("first run: %v", statuses(r))
		}
		victim, intact := victimTree(t)
		target := filepath.Join(w.root, "ws", "target")
		if err := os.RemoveAll(target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, target); err != nil {
			t.Skip("no links here:", err)
		}
		r := w.run(context.Background(), w.plan(lib, app))
		if !intact() || !failedWith(r, "is a link") {
			t.Fatalf("a restore through a link: intact %v, %v", intact(), statuses(r))
		}
	})

	t.Run("user's own disk", func(t *testing.T) {
		fast := t.TempDir()
		w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.OutputLinksInto = []string{fast} }))
		lib, app := libApp(w, "toy")
		if err := os.Symlink(fast, filepath.Join(w.root, "ws", "target")); err != nil {
			t.Skip("no links here:", err)
		}
		if r := w.run(context.Background(), w.plan(lib, app)); !r.Success {
			t.Fatalf("a build into the user's named directory: %v", statuses(r))
		}
		if _, err := os.Stat(filepath.Join(fast, "app", "pkg.txt")); err != nil {
			t.Fatal(err)
		}
	})
}

// An output its tool updates in place (store digest) is judged by its kind: a file output that
// is a regular file passes (the install marker an earlier install left, under this home or one
// since deleted: JK-MHQCT), one that is a link is refused, as is a directory output that is a
// link or a file.
func TestInPlaceOutputJudgedByKind(t *testing.T) {
	ws := t.TempDir()
	web := filepath.Join(ws, "web")
	if err := os.MkdirAll(filepath.Join(web, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: Config{WorkspaceRoot: ws}}
	pa := &PlannedAction{Dir: web, Root: ws}
	pa.ID = "web:node:install"
	file := protocol.OutputDecl{Name: "modules", Path: "node_modules/.package-lock.json", Kind: "file", Base: protocol.BaseMember, Store: protocol.StoreDigest}
	marker := filepath.Join(web, "node_modules", ".package-lock.json")
	if err := m.judgeOutput(pa, file); err != nil {
		t.Fatalf("an absent marker: %v", err)
	}
	if err := os.WriteFile(marker, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.judgeOutput(pa, file); err != nil {
		t.Fatalf("a marker an earlier install left is refused: %v", err)
	}
	dir := protocol.OutputDecl{Name: "d", Path: "node_modules/.package-lock.json", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest}
	if err := m.judgeOutput(pa, dir); err == nil {
		t.Fatal("a directory output that is a file passed")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "victim"), marker); err != nil {
		t.Skip("no links here:", err)
	}
	if err := m.judgeOutput(pa, file); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("a marker that is a link: %v", err)
	}
}

// A kept report is not cleared before a run, so its tool writes it in place and jkd removes what
// is stale in it after: a report directory that is a link is refused, as a store-digest output's.
func TestKeptReportJudgedInPlace(t *testing.T) {
	ws := t.TempDir()
	proj := filepath.Join(ws, "core")
	if err := os.MkdirAll(filepath.Join(proj, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: Config{WorkspaceRoot: ws}}
	out := protocol.OutputDecl{Name: "results", Path: "build/test-results", Kind: "dir", Base: protocol.BaseMember}
	pa := &PlannedAction{Dir: proj, Root: ws}
	pa.ID, pa.Outputs = "core:test", []protocol.OutputDecl{out}
	pa.Run.Exec = &protocol.Exec{Argv: []string{"tool"}}
	pa.Reports = []protocol.Report{{Output: "results", Format: "junit", Kept: &protocol.KeptReport{}}}
	if err := os.Symlink(t.TempDir(), filepath.Join(proj, "build", "test-results")); err != nil {
		t.Skip("no links here:", err)
	}
	if err := m.judgeOutput(pa, out); err == nil {
		t.Fatal("a kept report directory that is a link passed")
	}
	pa.Reports[0].Kept = nil // cleared before a run: the link itself is removed, not followed
	if err := m.judgeOutput(pa, out); err != nil {
		t.Fatalf("a cleared report directory that is a link: %v", err)
	}
}

// JudgeOutputPath anchors at the first root that holds the path: the workspace for its own
// output tree, the output tree itself when it lies under jk's home.
func TestJudgeOutputPathAnchors(t *testing.T) {
	base := t.TempDir()
	ws, home := filepath.Join(base, "ws"), filepath.Join(base, "home")
	out := filepath.Join(home, "out", "ws-123")
	for _, d := range []string{ws, out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := JudgeOutputPath("x", filepath.Join(out, "app", "classes"), false, nil, ws, out); err != nil {
		t.Fatalf("an output tree under the home: %v", err)
	}
	if err := JudgeOutputPath("x", filepath.Join(base, "elsewhere"), false, nil, ws, out); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("a path under no root: %v", err)
	}
	if err := os.Symlink(base, filepath.Join(out, "app")); err != nil {
		t.Skip("no links here:", err)
	}
	if err := JudgeOutputPath("x", filepath.Join(out, "app", "classes"), false, nil, ws, out); err == nil {
		t.Fatal("a link inside the output tree under the home passed")
	}
}
