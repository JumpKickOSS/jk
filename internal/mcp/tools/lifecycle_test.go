package tools

import (
	"context"
	"path/filepath"
	"testing"
)

// fakeLifecycle serves the tools in serves and answers nothing else.
type fakeLifecycle struct{ serves map[string]bool }

func (f fakeLifecycle) Serves(tool string) bool { return f.serves[tool] }
func (fakeLifecycle) Templates(context.Context, string, string) ([]TemplateRow, error) {
	return nil, nil
}
func (fakeLifecycle) New(context.Context, NewProject) (NewAnswer, error) { return NewAnswer{}, nil }
func (fakeLifecycle) Import(context.Context, ImportBuild) (ImportAnswer, error) {
	return ImportAnswer{}, nil
}

// new and import are listed only when a loaded pack serves them: a jkd whose packs make no
// projects (no project/new) or import nothing (no project/import) would only answer "not
// available".
func TestNewAndImportListedOnlyWhenAPackServesThem(t *testing.T) {
	listed := func(l Lifecycle) map[string]bool {
		got := map[string]bool{}
		for _, tl := range New(Backends{Lifecycle: l}).Tools() {
			got[tl.Spec().Name] = true
		}
		return got
	}
	if got := listed(nil); got["new"] || got["import"] {
		t.Errorf("no lifecycle backend, listed %v", got)
	}
	if got := listed(fakeLifecycle{map[string]bool{"new": true}}); !got["new"] || got["import"] {
		t.Errorf("a pack serving project/new only: new %v, import %v", got["new"], got["import"])
	}
	if got := listed(fakeLifecycle{map[string]bool{}}); got["new"] || got["import"] {
		t.Errorf("no pack serving either: new %v, import %v", got["new"], got["import"])
	}
}

// recordingLifecycle serves new and keeps what it was asked to make.
type recordingLifecycle struct {
	fakeLifecycle
	made *[]NewProject
}

func (r recordingLifecycle) New(_ context.Context, p NewProject) (NewAnswer, error) {
	*r.made = append(*r.made, p)
	return NewAnswer{Dir: p.Target, Template: p.Template}, nil
}

// new's name and template are paths: an agent's new stays in the session's workspace, as its dir
// does (an absolute or climbing name once rendered a project, and wrote agent files, anywhere).
func TestNewStaysInTheWorkspace(t *testing.T) {
	r := newRig(t)
	var made []NewProject
	r.b.Lifecycle = recordingLifecycle{fakeLifecycle{map[string]bool{"new": true}}, &made}
	outside := t.TempDir()
	cl, _ := r.client(t, "http", nil)
	for _, args := range []map[string]any{
		{"name": filepath.Join(outside, "evil")},
		{"name": "../evil"},
		{"name": "sub/../../evil"},
		{"name": "ok", "template": outside},
		{"name": "ok", "template": "../tmpl"},
		{"name": "ok", "template": "~/tmpl"},
	} {
		args["dir"] = r.dir
		if res := cl.Tool("new", args); !res.IsError {
			t.Errorf("new %v: not refused: %q", args, res.Text)
		}
	}
	if len(made) != 0 {
		t.Fatalf("made outside the workspace: %+v", made)
	}
	if res := cl.Tool("new", map[string]any{"dir": r.dir, "name": "svc/api", "template": "app"}); res.IsError {
		t.Fatalf("a project under dir: %q", res.Text)
	}
	if len(made) != 1 || made[0].Target != filepath.Join(r.dir, "svc", "api") {
		t.Fatalf("made %+v", made)
	}
}
