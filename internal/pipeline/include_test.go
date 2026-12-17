package pipeline

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// TestWantOwn: with a project included from outside the workspace, a plan reads and resolves its
// members beside the selected ones, and keeps of its actions only what the workspace's own
// members consume; without one, or with -m narrowing the plan, nothing changes.
func TestWantOwn(t *testing.T) {
	base := t.TempDir()
	for rel, text := range map[string]string{
		"ws/jk.toml":     "name = \"ws\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\"app\", \"cli\"]\n",
		"ws/app/jk.toml": "name = \"app\"\n",
		"ws/cli/jk.toml": "name = \"cli\"\n",
		"lib/jk.toml":    "name = \"lib\"\n",
	} {
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w, err := workspace.Load(filepath.Join(base, "ws"), workspace.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := w.Include([]protocol.Include{{Name: "lib", Dir: filepath.Join(base, "lib")}}, workspace.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		w         *workspace.Workspace
		ids, want []string
		ids2      []string // withIncluded
		wantOwn   []string
	}{
		{"no include", w, []string{"app"}, nil, []string{"app"}, nil},
		{"an include", wi, []string{"app", "cli"}, nil, []string{"app", "cli", "@lib"}, []string{"app", "cli"}},
		{"-m narrowed", wi, []string{"app"}, []string{"app"}, []string{"app", "@lib"}, []string{"app"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids := withIncluded(tc.w, tc.ids)
			if !slices.Equal(ids, tc.ids2) {
				t.Errorf("withIncluded = %v, want %v", ids, tc.ids2)
			}
			if got := wantOwn(tc.w, ids, tc.want); !slices.Equal(got, tc.wantOwn) {
				t.Errorf("wantOwn = %v, want %v", got, tc.wantOwn)
			}
		})
	}
}
