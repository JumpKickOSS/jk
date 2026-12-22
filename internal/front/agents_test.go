package front

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/protocol"
)

// packsOnly is a pipeline that knows the workspace's member packs and nothing a pack host says.
type packsOnly struct {
	root  string
	packs []string
	err   error
	dirs  map[string]string // pack -> agents directory
	asked int
	// atRelease is a root that is a release's checkout.
	atRelease bool
}

func (p *packsOnly) AtRelease(context.Context, string) bool { return p.atRelease }

func (p *packsOnly) Root(string) (string, error)   { return p.root, p.err }
func (p *packsOnly) Journal() *journal.Journal     { return nil }
func (p *packsOnly) ToolchainKinds() []string      { return nil }
func (p *packsOnly) PackAgents() map[string]string { return p.dirs }
func (p *packsOnly) Toolchains(context.Context, string, bool) ([]pipeline.ToolchainRow, error) {
	return nil, nil
}
func (p *packsOnly) MemberPacks(string) (string, []string, error) {
	p.asked++
	return p.root, p.packs, p.err
}

// The AGENTS.md refresh after a build takes the members' packs from the workspace alone: the front
// here has no daemon, so a refresh that asked for project/info (a pack host's reading of a member,
// JK-XHNTM) would panic. It writes the packs' lines the workspace uses, and leaves a file without
// jk's markers, or a workspace that does not load, alone.
func TestAgentsRefreshAsksNoPackHost(t *testing.T) {
	sections := t.TempDir()
	for pk, text := range map[string]string{"alpha": "- alpha's line", "beta": "- beta's line"} {
		if err := os.MkdirAll(filepath.Join(sections, pk), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sections, pk, "section.md"), []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	marked := "# notes\n\n" + agents.Begin + "\n" + agents.End + "\n"
	for _, tc := range []struct {
		name      string
		file      string
		packs     []string
		err       error
		want, not []string
		atRelease bool
		results   string // what the log lines that end two refreshes in a row say
	}{
		{name: "one pack", file: marked, packs: []string{"alpha"}, want: []string{"## JumpKick", "alpha's line"}, not: []string{"beta's line"}, results: "updated unchanged"},
		{name: "a release's checkout", file: marked, packs: []string{"alpha"}, atRelease: true, not: []string{"## JumpKick"}, results: "a release's checkout a release's checkout"},
		{name: "both packs", file: marked, packs: []string{"beta", "alpha"}, want: []string{"alpha's line", "beta's line"}, results: "updated unchanged"},
		{name: "an older form's section is the lock's job's to regenerate", file: "# notes\n\n" + agents.BeginAt(0) + "\n" + agents.End + "\n", packs: []string{"alpha"}, not: []string{"## JumpKick"}, results: "unchanged unchanged"},
		{name: "no markers", file: "# notes\n", packs: []string{"alpha"}, not: []string{"## JumpKick"}, results: "no section no section"},
		{name: "a workspace that does not load", file: marked, packs: []string{"alpha"}, err: errors.New("bad jk.toml"), not: []string{"## JumpKick"}, results: "no workspace no workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			guide := filepath.Join(root, agents.GuideFile)
			if err := os.WriteFile(guide, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			pl := &packsOnly{root: root, packs: tc.packs, err: tc.err, atRelease: tc.atRelease,
				dirs: map[string]string{"alpha": filepath.Join(sections, "alpha"), "beta": filepath.Join(sections, "beta")}}
			var logged bytes.Buffer
			f := &Front{cfg: Config{Pipeline: pl}, log: slog.New(slog.NewJSONHandler(&logged, nil))}
			f.agents = &agentsService{f: f}
			f.agents.set = tools.New(f.mcpBackends())
			f.agents.refresh(7, filepath.Join(root, "sub"), nil)
			if pl.asked != 1 {
				t.Errorf("the workspace's packs were asked %d times, want 1", pl.asked)
			}
			b, _ := os.ReadFile(guide)
			f.agents.refresh(8, filepath.Join(root, "sub"), nil)
			// Each refresh ends with one line naming its job and what it did, so a reader can tell
			// it is over.
			var results []string
			for i, l := range strings.Split(strings.TrimSpace(logged.String()), "\n") {
				var line struct {
					Msg, Result string
					Job         int64
				}
				if err := json.Unmarshal([]byte(l), &line); err != nil || line.Msg != RefreshEnded || line.Job != int64(7+i) {
					t.Errorf("log line %d: %s", i, l)
				}
				results = append(results, line.Result)
			}
			if got := strings.Join(results, " "); got != tc.results {
				t.Errorf("refreshes ended %q, want %q", got, tc.results)
			}
			for _, w := range tc.want {
				if !strings.Contains(string(b), w) {
					t.Errorf("AGENTS.md lacks %q:\n%s", w, b)
				}
			}
			for _, w := range tc.not {
				if strings.Contains(string(b), w) {
					t.Errorf("AGENTS.md has %q:\n%s", w, b)
				}
			}
		})
	}
}

// A daemon of a newer form re-applies each user-level wiring the home's record lists, once, and
// stamps the record; a record of its form, or of a newer one, is left alone.
func TestHomeFormReappliesTheUserWiring(t *testing.T) {
	for _, tc := range []struct {
		name    string
		form    int
		rewires bool
	}{
		{"older", 0, true},
		{"this form", release.Form, false},
		{"newer", release.Form + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jkHome, user := t.TempDir(), t.TempDir()
			if err := os.MkdirAll(filepath.Join(user, ".codex"), 0o755); err != nil {
				t.Fatal(err)
			}
			rec := agents.Record{Form: tc.form}
			rec.Note(true, user, agents.Detect, nil)
			if err := rec.Save(filepath.Join(jkHome, agents.RecordFile)); err != nil {
				t.Fatal(err)
			}
			f := &Front{cfg: Config{Home: jkHome}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			f.agents = &agentsService{f: f}
			f.agents.homeForm()
			_, err := os.Stat(filepath.Join(user, ".codex", "config.toml"))
			if (err == nil) != tc.rewires {
				t.Fatalf("codex's user file: %v, want rewired %v", err, tc.rewires)
			}
			back, _ := agents.LoadRecord(filepath.Join(jkHome, agents.RecordFile))
			if want := max(tc.form, release.Form); back.Form != want {
				t.Errorf("record form %d, want %d", back.Form, want)
			}
		})
	}
}

// The job that writes a lock at this form regenerates an older wiring beside it (rewire): only
// what is jk's already (agents.Regenerate): the section, and the files of an agent one of whose
// files holds jk's entry (a deleted one written again); a directory of another agent is no
// consent; a root with no section of jk's is left alone.
func TestRewireRegeneratesAnOlderWiring(t *testing.T) {
	older := "# notes\n\n" + agents.BeginAt(0) + "\nold\n" + agents.End + "\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string
		not   []string
	}{
		{name: "the section alone", files: map[string]string{agents.GuideFile: older}, want: []string{"AGENTS.md"}, not: []string{".mcp.json", "CLAUDE.md"}},
		{name: "claude wired, its .mcp.json deleted, a .vscode directory",
			files: map[string]string{agents.GuideFile: older, "CLAUDE.md": "@AGENTS.md\n", ".vscode/settings.json": "{}\n"},
			want:  []string{"AGENTS.md"}, not: []string{".mcp.json", ".vscode/mcp.json"}},
		{name: "claude wired by its .mcp.json, its settings deleted",
			files: map[string]string{agents.GuideFile: older, ".mcp.json": `{"mcpServers": {"jk": {"command": "jk"}}}` + "\n"},
			want:  []string{"AGENTS.md"}, not: []string{".claude/settings.json", "CLAUDE.md"}},
		{name: "no wiring", files: map[string]string{agents.GuideFile: "# notes\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, jkHome := t.TempDir(), t.TempDir()
			for f, text := range tc.files {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, f), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			f := &Front{cfg: Config{Home: jkHome, Pipeline: &packsOnly{root: root}}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			f.agents = &agentsService{f: f}
			f.agents.set = tools.New(f.mcpBackends())
			rw, err := f.agents.rewire(context.Background(), root)
			files := rw.Files
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !slices.Contains(files, w) {
					t.Errorf("rewrote %v, want %s among them", files, w)
				}
			}
			for _, w := range tc.not {
				if _, err := os.Stat(filepath.Join(root, w)); err == nil || slices.Contains(files, w) {
					t.Errorf("wrote %s (%v)", w, files)
				}
			}
			if len(tc.want) == 0 && len(files) > 0 {
				t.Errorf("rewrote %v, want nothing", files)
			}
		})
	}
}

// signingPacks is a pipeline whose packs' rules say which of them change functions' parameters.
type signingPacks struct {
	packsOnly
	signing []string
}

func (p *signingPacks) Signatures(pack string) bool { return slices.Contains(p.signing, pack) }

// everyRefactoring serves every refactoring tool.
type everyRefactoring struct{ tools.NoRefactor }

func (everyRefactoring) Available(string) bool { return true }

// The AGENTS.md section names signature only where a pack the workspace builds with declares that
// jkd changes its functions' parameters; rename wherever the tool set serves it.
func TestCapsByTheWorkspacesPacks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		pipeline  any
		used      []string
		signature bool
	}{
		{"a pack that changes parameters", &signingPacks{signing: []string{"alpha"}}, []string{"beta", "alpha"}, true},
		{"none of the workspace's packs does", &signingPacks{signing: []string{"alpha"}}, []string{"beta"}, false},
		{"no packs", &signingPacks{signing: []string{"alpha"}}, nil, false},
		{"a pipeline that cannot say", &packsOnly{}, []string{"alpha"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &Front{cfg: Config{Pipeline: tc.pipeline.(Pipeline)}, log: slog.New(slog.DiscardHandler)}
			f.agents = &agentsService{f: f}
			b := f.mcpBackends()
			b.Refactor = everyRefactoring{}
			f.agents.set = tools.New(b)
			got := f.agents.caps(tc.used)
			if !got.Rename || got.Signature != tc.signature {
				t.Errorf("caps %+v, want rename and signature %v", got, tc.signature)
			}
		})
	}
}

// jk agents never writes over a newer jk's wiring (docs/design/project-form.md): an AGENTS.md
// marker or a lock of a newer form refuses a project's setup, a record of a newer form the home's
// user-level one; this form, an older one, or none is written as ever.
func TestAgentsSetupLeavesANewerForm(t *testing.T) {
	newer := strconv.Itoa(release.Form + 1)
	for _, tc := range []struct {
		name        string
		guide, lock string
		global      bool
		remove      bool
		recForm     int
		want        string // what the refusal says, "" for none
	}{
		{name: "nothing there"},
		{name: "an older marker", guide: agents.BeginAt(0) + "\n" + agents.End + "\n"},
		{name: "this form's marker", guide: agents.Begin + "\n" + agents.End + "\n"},
		{name: "a newer marker", guide: agents.BeginAt(release.Form+1) + "\n" + agents.End + "\n", want: "AGENTS.md is at form " + newer + " and this jk (9.9.9) reads form " + strconv.Itoa(release.Form) + " at most: run jk -C <root> agents, which updates jk first"},
		{name: "a newer marker, taken out", guide: agents.BeginAt(release.Form+1) + "\n" + agents.End + "\n", remove: true, want: "run jk -C <root> agents -R, which updates jk first"},
		{name: "an older marker, taken out", guide: agents.BeginAt(0) + "\n" + agents.End + "\n", remove: true},
		{name: "a newer lock, no marker", lock: "# h\nform = " + newer + "\n", want: "jk-lock.toml is at form " + newer},
		{name: "a lock of this form", lock: "# h\nform = " + strconv.Itoa(release.Form) + "\n"},
		{name: "the home, a record of this form", global: true, recForm: release.Form},
		{name: "the home, a record of a newer form", global: true, recForm: release.Form + 1, want: "agents.json is at form " + newer + " and this jk (9.9.9) reads form " + strconv.Itoa(release.Form) + " at most: update jk (jk self update) and run jk agents -g again"},
		{name: "the home, a record of a newer form, taken out", global: true, remove: true, recForm: release.Form + 1, want: "run jk agents -g -R again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.guide != "" {
				if err := os.WriteFile(filepath.Join(root, agents.GuideFile), []byte(tc.guide), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.lock != "" {
				if err := os.WriteFile(filepath.Join(root, "jk-lock.toml"), []byte(tc.lock), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			f := &Front{cfg: Config{Home: t.TempDir()}, log: slog.New(slog.DiscardHandler)}
			a := &agentsService{f: f}
			got := a.newerWiring(root, tc.global, tc.remove, agents.Record{Form: tc.recForm}, "9.9.9")
			if tc.want == "" && got != "" || !strings.Contains(got, strings.ReplaceAll(tc.want, "<root>", root)) {
				t.Errorf("refusal %q, want %q", got, tc.want)
			}
		})
	}
}

// frozenPacks is packsOnly that says a job's environment freezes the project when it sets CI.
type frozenPacks struct{ packsOnly }

func (*frozenPacks) FormFrozen(env map[string]string) string {
	if env["CI"] != "" {
		return "CI=" + env["CI"]
	}
	return ""
}

// The refresh after a build is an implicit write: where the job's environment freezes the
// project (CI, the off switch) it writes nothing, a hand edit inside the section included.
func TestAgentsRefreshWritesNothingFrozen(t *testing.T) {
	edited := "# notes\n\n" + agents.Begin + "\nmy hand edit\n" + agents.End + "\n"
	for _, tc := range []struct {
		name string
		env  map[string]string
		kept bool
	}{
		{"CI", map[string]string{"CI": "true"}, true},
		{"a developer's machine", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			guide := filepath.Join(root, agents.GuideFile)
			if err := os.WriteFile(guide, []byte(edited), 0o644); err != nil {
				t.Fatal(err)
			}
			f := &Front{cfg: Config{Pipeline: &frozenPacks{packsOnly{root: root}}}, log: slog.New(slog.DiscardHandler)}
			f.agents = &agentsService{f: f}
			f.agents.set = tools.New(f.mcpBackends())
			f.agents.refresh(1, root, tc.env)
			b, _ := os.ReadFile(guide)
			if (string(b) == edited) != tc.kept {
				t.Errorf("kept %v, want %v:\n%s", string(b) == edited, tc.kept, b)
			}
		})
	}
}

// A form notice of a job an MCP call started ends the answer of whichever tool ran it, once, in
// the job's directory or one related to it; an answer that says it already (build's verdict) is
// not told again; a notice of another code, or another severity, is never kept.
func TestFormNoticesReachEveryTool(t *testing.T) {
	ev := func(code, sev, msg string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"type": "diagnostic", "diagnostic": map[string]any{"severity": sev, "code": code, "message": msg}})
		return b
	}
	msg := "rewrote AGENTS.md for form 2 (jk 9.9.9): commit it"
	var n formNotices
	n.heard("/w/p", ev(release.FormCode, "notice", msg))
	n.heard("/w/p", ev(release.FormCode, "notice", msg)) // once
	n.heard("/w/p", ev("core:lock", "notice", "other"))
	n.heard("/w/p", ev(release.FormCode, "info", "a fact"))
	if got := n.postscript("/elsewhere", "answer"); got != "" {
		t.Errorf("an unrelated directory was told %q", got)
	}
	if got := n.postscript("/w/p/sub", "Renamed a to b (check passed)\n"); got != "notice: "+msg+"\n" {
		t.Errorf("rename's answer: %q", got)
	}
	if got := n.postscript("/w/p", "anything"); got != "" {
		t.Errorf("told twice: %q", got)
	}
	n.heard("/w/p", ev(release.FormCode, "notice", msg))
	if got := n.postscript("/w", "OK build p\nnotice: "+msg+"\n"); got != "" {
		t.Errorf("build's verdict says it already: %q", got)
	}
	if got := n.postscript("/w/p", "x"); got != "" {
		t.Errorf("held after build's verdict told it: %q", got)
	}
}

// A shell's job told its own person: its notice is never held for an MCP answer (N17).
func TestFormNoticesOnlyOfMCPJobs(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"type": "diagnostic", "diagnostic": map[string]any{"severity": "notice", "code": release.FormCode, "message": "rewrote AGENTS.md"}})
	for _, tc := range []struct {
		origin string
		want   string
	}{{"cli", ""}, {"mcp", "notice: rewrote AGENTS.md\n"}} {
		f := &Front{}
		f.heardForm(&daemon.Job{Origin: tc.origin, Dir: "/w"}, protocol.EvDiagnostic, raw)
		if got := f.formTold.postscript("/w", ""); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.origin, got, tc.want)
		}
	}
}

// jk agents -R that could not take a listed file out answers with a warning carrying its remedy
// (run -R again), keeps AGENTS.md's section and list, and keeps the record's directories for the
// next -R; once fixed, the next -R is whole and forgets them.
func TestAgentsRemoveNotWholeWarnsAndKeepsTheRecord(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	f := &Front{cfg: Config{Home: home, Pipeline: &packsOnly{root: root}}, log: slog.New(slog.DiscardHandler)}
	f.agents = &agentsService{f: f}
	f.agents.set = tools.New(f.mcpBackends())
	if _, err := f.agents.AgentsSetup(context.Background(), protocol.AgentsSetupParams{Dir: root, Mode: "none"}); err != nil {
		t.Fatal(err)
	}
	rec, _ := agents.LoadRecord(filepath.Join(home, agents.RecordFile))
	rec.Note(false, root, agents.None, []string{".made"})
	if err := rec.Save(filepath.Join(home, agents.RecordFile)); err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(root, agents.GuideFile)
	b, _ := os.ReadFile(guide)
	text := strings.Replace(string(b), agents.Begin, agents.BeginWith(release.Form, []agents.WiringFile{{Path: "conf/x.jsonc"}}), 1)
	if err := os.WriteFile(guide, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(root, "conf", "x.jsonc")
	if err := os.MkdirAll(filepath.Dir(conf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("// mine\n{\"servers\": {\"jk\": {\"command\": \"jk\", \"args\": [\"mcp\"]}}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := f.agents.AgentsSetup(context.Background(), protocol.AgentsSetupParams{Dir: root, Remove: true})
	if err != nil || len(out.Warnings) != 1 || !strings.HasSuffix(out.Warnings[0], "then run jk agents -R again") || slices.Contains(out.Notes, out.Warnings[0]) {
		t.Fatalf("-R: %v %+v", err, out)
	}
	if got, _ := os.ReadFile(guide); string(got) != text {
		t.Errorf("AGENTS.md lost its section or list:\n%s", got)
	}
	if rec, _ := agents.LoadRecord(filepath.Join(home, agents.RecordFile)); !slices.Equal(rec.Projects[root].Dirs, []string{".made"}) {
		t.Errorf("the record forgot the directories: %+v", rec)
	}
	if err := os.WriteFile(conf, []byte("// mine\n{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := f.agents.AgentsSetup(context.Background(), protocol.AgentsSetupParams{Dir: root, Remove: true}); err != nil || len(out.Warnings) != 0 {
		t.Fatalf("-R again: %v %+v", err, out)
	}
	if rec, _ := agents.LoadRecord(filepath.Join(home, agents.RecordFile)); len(rec.Projects) != 0 {
		t.Errorf("the record kept the root after a whole -R: %+v", rec)
	}
}
