package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

// A path argument with a `..` after a link is judged where the kernel takes it: `l/../secret`,
// l a link out of the workspace, is the secret beside l's target, not <workspace>/secret.
func TestPathArgumentsJudgedAsTheKernelWalksThem(t *testing.T) {
	r := newRig(t)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "deep"), filepath.Join(r.dir, "l")); err != nil {
		t.Skip("no links here:", err)
	}
	cl, _ := r.client(t, "http", nil)
	if runtime.GOOS == "windows" {
		// Windows drops `..` by the text before it walks: l/../secret is <workspace>/secret there.
		if res := cl.Tool("run", map[string]any{"dir": r.dir, "action": "logs", "log": "l/../secret"}); res.IsError && strings.Contains(res.Text, "refused") {
			t.Fatalf("the workspace's own file, as Windows opens l/../secret: %q", res.Text)
		}
		return
	}
	if res := cl.Tool("run", map[string]any{"dir": r.dir, "action": "logs", "log": "l/../secret"}); !res.IsError || !strings.Contains(res.Text, "refused") {
		t.Fatalf("a log through a link and back up: %q", res.Text)
	}
	if len(r.apps.reqs) != 0 {
		t.Fatalf("the app backend was asked: %+v", r.apps.reqs)
	}
	if res := cl.Tool("run", map[string]any{"dir": r.dir, "action": "logs", "log": "sub/../app.log"}); res.IsError && strings.Contains(res.Text, "refused") {
		t.Fatalf("a log inside: %q", res.Text)
	}
}

// recordingImports serves import and counts the calls that reached it.
type recordingImports struct {
	fakeLifecycle
	calls *int
}

func (r recordingImports) Import(_ context.Context, i ImportBuild) (ImportAnswer, error) {
	*r.calls++
	return ImportAnswer{Source: i.Dir, Wrote: []string{filepath.Join(i.Dir, "jk.toml")}}, nil
}

// An import runs the project's own build to read its model: on the agent channel, where nobody was
// asked, it is refused (preview too) and the agent is told to ask the person, until the operator
// allows it ([agent] import = true, Backends.AllowImport).
func TestImportIsRefusedOnTheAgentChannelUnlessTheOperatorAllowsIt(t *testing.T) {
	for _, allow := range []bool{false, true} {
		r := newRig(t)
		calls := 0
		r.b.Lifecycle = recordingImports{fakeLifecycle{map[string]bool{"import": true}}, &calls}
		r.b.AllowImport = allow
		cl, _ := r.client(t, "http", nil)
		for _, preview := range []bool{true, false} {
			res := cl.Tool("import", map[string]any{"dir": r.dir, "preview": preview})
			refused := res.IsError && strings.Contains(res.Text, "jk import") && strings.Contains(res.Text, "[agent] import = true")
			if refused == allow {
				t.Errorf("allow %v, preview %v: %v %q", allow, preview, res.IsError, res.Text)
			}
		}
		if want := map[bool]int{false: 0, true: 2}[allow]; calls != want {
			t.Errorf("allow %v: the backend was asked %d times, want %d", allow, calls, want)
		}
	}
}

// joinPath keeps one separator style: a Windows dir's target uses backslashes throughout.
func TestJoinPathSeparators(t *testing.T) {
	for _, tc := range [][3]string{
		{`C:\ws`, "svc/api", `C:\ws\svc\api`},
		{`C:\ws\`, `svc\api`, `C:\ws\svc\api`},
		{"/ws", "svc/api", "/ws/svc/api"},
		{"/ws/", `C:\abs`, `C:\abs`},
	} {
		if got := joinPath(tc[0], tc[1]); got != tc[2] {
			t.Errorf("joinPath(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}
