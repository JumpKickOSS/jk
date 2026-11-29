package tools

import (
	"context"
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
