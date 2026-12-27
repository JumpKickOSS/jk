package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// An edit whose lock job does not succeed is taken back byte for byte, with the file's mode, and the
// job says so; one that is locked stands, and so does what somebody wrote after the edit.
func TestFailedLockTakesTheEditBack(t *testing.T) {
	const before = "name = \"app\"\r\npack = \"demo\" # kept\n\n"
	for _, c := range []struct {
		name  string
		ok    bool
		later string // written after the edit, before the lock job ends
		want  string
		said  string
	}{
		{"locked", true, "", before + "# x\n", ""},
		{"not locked", false, "", before, "core:edit-undone"},
		{"not locked, changed since", false, "theirs\n", "theirs\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, manifest := editingPipeline(t, func(string) {})
			if err := errors.Join(os.WriteFile(manifest, []byte(before), 0o600), os.Chmod(manifest, 0o600)); err != nil {
				t.Fatal(err)
			}
			r, err := p.DepsEdit(context.Background(), protocol.DepsEditParams{Dir: filepath.Dir(manifest), Remove: []string{"x"}})
			if err != nil || r.Undo == "" {
				t.Fatalf("%+v, %v", r, err)
			}
			if c.later != "" {
				if err := os.WriteFile(manifest, []byte(c.later), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var said []string
			emit := func(e protocol.JobEvent) {
				if d, ok := e.(*protocol.DiagnosticEvent); ok {
					said = append(said, d.Diagnostic.Code)
				}
			}
			p.settleEdits(filepath.Dir(manifest), []string{r.Undo}, c.ok, emit)
			if b, err := os.ReadFile(manifest); err != nil || string(b) != c.want {
				t.Errorf("%q, %v; want %q", b, err, c.want)
			}
			if fi, err := os.Stat(manifest); err != nil || fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
				t.Errorf("the mode is %v, %v", fi.Mode(), err)
			}
			if got := strings.Join(said, ","); got != c.said {
				t.Errorf("said %q, want %q", got, c.said)
			}
			if p.undo.take(r.Undo) != nil {
				t.Error("the edit is still kept")
			}
		})
	}
}

// The lock job itself takes the edit it was given back when it fails, whatever made it fail.
func TestLockJobSettlesItsEdits(t *testing.T) {
	p, manifest := editingPipeline(t, func(string) {})
	before, _ := os.ReadFile(manifest)
	r, err := p.DepsEdit(context.Background(), protocol.DepsEditParams{Dir: filepath.Dir(manifest), Remove: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	job := &daemon.Job{ID: 1, Verb: "lock", Dir: filepath.Dir(manifest), Request: protocol.SubmitParams{
		Build: &protocol.BuildRequest{Undo: []string{r.Undo}, Members: []string{"nosuch"}}}}
	out, err := p.Run(context.Background(), job, func(protocol.JobEvent) {})
	if err == nil && out.Status == protocol.JobSucceeded {
		t.Fatalf("a lock of no member succeeded: %+v", out)
	}
	if b, _ := os.ReadFile(manifest); string(b) != string(before) {
		t.Errorf("the edit stayed:\n%s", b)
	}
}

// The edits nobody locks do not pile up.
func TestUndoLogIsBounded(t *testing.T) {
	var l undoLog
	first := l.keep([]undoFile{{path: "a"}})
	for range undoKept {
		l.keep([]undoFile{{path: "b"}})
	}
	if l.take(first) != nil || len(l.edits) != undoKept || len(l.order) != undoKept {
		t.Errorf("%d edits, %d in order, the first %v", len(l.edits), len(l.order), l.take(first))
	}
	if l.keep(nil) != "" {
		t.Error("an edit of nothing has an id")
	}
}

// What a jk run without a program says is the pack's own word for what makes one, and never names
// another pack's.
func TestNoProgramSaysWhatMakesOne(t *testing.T) {
	plan := &pack.Plan{Members: map[string]pack.PlannedMember{"app": {Pack: "demo"}}}
	none := func(string) string { return "" }
	for hint, want := range map[string]string{
		"":                       "nothing to run: the selected members build no program",
		"name it in [demo] main": "nothing to run: the selected members build no program; name it in [demo] main",
	} {
		_, err := program(plan, nil, nil, none, func(string) string { return hint })
		if err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
	}
	if _, err := program(plan, []string{"./cmd/x"}, nil, none, none); err == nil || !strings.Contains(err.Error(), "no program in cmd/x") {
		t.Errorf("a named one: %v", err)
	}
}
