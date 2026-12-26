package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// formProject is a project under a temporary directory with a lock of lockForm (-1: none) and an
// AGENTS.md marked guideForm (-1: none), and a jk.toml when manifest; the working directory is a
// directory two levels below (with a jk.toml), else the root itself (a project jk.toml does not
// mark is checked where it is run).
func formProject(t *testing.T, lockForm, guideForm int, manifest bool) (root, wd string) {
	t.Helper()
	root, wd = t.TempDir(), ""
	if manifest {
		wd = filepath.Join(root, "a", "b")
		if err := os.MkdirAll(wd, 0o755); err != nil {
			t.Fatal(err)
		}
		writeForm(t, filepath.Join(root, "jk.toml"), "")
	} else {
		wd = root
	}
	if lockForm >= 0 {
		text := "# lock\n"
		if lockForm > 0 {
			text += "form = " + strconv.Itoa(lockForm) + "\n"
		}
		writeForm(t, filepath.Join(root, workspace.LockName), text)
	}
	if guideForm >= 0 {
		text := "# AGENTS.md\n\n" + agents.BeginAt(guideForm) + "\nx\n" + agents.End + "\n"
		if guideForm == 0 {
			text = "# AGENTS.md\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"
		}
		writeForm(t, filepath.Join(root, agents.GuideFile), text)
	}
	return root, wd
}

func writeForm(t testing.TB, file, text string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The form check before every command (docs/design/project-form.md).
func TestFormCheck(t *testing.T) {
	cur, next := release.Form, release.Form+1
	changes := []protocol.AgentsFileChange{{File: "AGENTS.md", Change: "updated"}, {File: ".mcp.json", Change: "updated"}}
	for _, tc := range []struct {
		name            string
		lock, guide     int
		manifest        bool // a jk.toml at the root, the command run two levels below
		config          string
		rerunOf         string // JK_FORM_RERUN as the process started with it
		noUpdate        bool   // the check must not fetch
		argv            []string
		env             map[string]string
		update          error                  // the fake update's error
		answer          *protocol.UpdateResult // the daemon's answer (nil: swapped to 9.9.9)
		wantCode        int
		wantRerun       bool
		wantOut, wantNo string // in stdout+stderr
	}{
		{name: "this form: nothing", lock: cur, guide: cur, manifest: true, argv: []string{"config"}},
		{name: "no record: nothing", lock: -1, guide: -1, manifest: true, argv: []string{"config"}},
		{name: "a newer lock updates and runs again", lock: next, guide: -1, manifest: true, argv: []string{"config"}, wantRerun: true},
		{name: "a newer marker updates and runs again", lock: -1, guide: next, manifest: true, argv: []string{"-u", "config"}, wantRerun: true},
		{name: "a newer marker past an older lock", lock: 0, guide: next, manifest: true, argv: []string{"config"}, wantRerun: true},
		{name: "a lock of this form vouches for the marker", lock: cur, guide: next, manifest: true, argv: []string{"config"}},
		{name: "a failed update is one plain error", lock: next, guide: -1, manifest: true, argv: []string{"config"}, update: errors.New("offline"), wantCode: tui.ExitConfig,
			wantOut: "jk-lock.toml is at form " + strconv.Itoa(next) + " and this jk (" + version + ") reads form " + strconv.Itoa(cur) + " at most; updating jk failed: offline"},
		{name: "no release writes it yet", lock: next, guide: -1, manifest: true, argv: []string{"config"}, answer: &protocol.UpdateResult{State: "none", At: time.Now().Add(-12 * time.Minute).UnixMilli()}, wantCode: tui.ExitConfig,
			wantOut: "no release writes form " + strconv.Itoa(next) + " yet (last checked 12 min ago)", wantNo: "9.9.9"},
		{name: "no release, the last check failed", lock: next, guide: -1, manifest: true, argv: []string{"config"}, answer: &protocol.UpdateResult{State: "none", At: time.Now().UnixMilli(), Why: "connection refused"}, wantCode: tui.ExitConfig,
			wantOut: "(the last check, just now, failed: connection refused)"},
		{name: "the release that writes it is refused here", lock: next, guide: -1, manifest: true, argv: []string{"config"}, answer: &protocol.UpdateResult{State: "refused", Version: "9.9.9", At: time.Now().Add(-3 * time.Hour).UnixMilli(), Why: "jk --version failed"}, wantCode: tui.ExitConfig,
			wantOut: "jk 9.9.9, which writes it, is refused on this machine since 3 h ago (jk --version failed): jk self update 9.9.9 installs it all the same"},
		{name: "the daemon does not update", lock: next, guide: -1, manifest: true, argv: []string{"config"}, answer: &protocol.UpdateResult{State: "off", Why: "this jk is not the one installed in its home (not run from a home's bin)"}, wantCode: tui.ExitConfig,
			wantOut: "here: this jk is not the one installed in its home (not run from a home's bin). Run the jk installed in the home, or install a jk that reads form " + strconv.Itoa(next)},
		{name: "offline fetches nothing", lock: next, guide: -1, manifest: true, argv: []string{"config"}, env: map[string]string{"JK_OFFLINE": "1"}, wantCode: tui.ExitConfig, noUpdate: true,
			wantOut: "here: offline (JK_OFFLINE, or [config] offline). Run the command again online"},
		{name: "a rerun child never updates again", lock: next, guide: -1, manifest: true, argv: []string{"config"}, rerunOf: strconv.Itoa(next), wantCode: tui.ExitConfig, noUpdate: true,
			wantOut: "jk-lock.toml at form " + strconv.Itoa(next) + "; jk " + version + ", which another jk ran for form " + strconv.Itoa(next) + ", reads form"},
		{name: "a rerun child of another form never updates either", lock: next, guide: -1, manifest: true, argv: []string{"config"}, rerunOf: strconv.Itoa(next + 1), wantCode: tui.ExitConfig, noUpdate: true,
			wantOut: "which another jk ran for form " + strconv.Itoa(next+1)},
		{name: "on CI a newer form fetches nothing", lock: next, guide: -1, manifest: true, argv: []string{"config"}, env: map[string]string{"CI": "true"}, wantCode: tui.ExitConfig, noUpdate: true,
			wantOut: "jk fetches no release by itself here: CI=true. Install jk in the pipeline with its installer, which then runs the release that reads form " + strconv.Itoa(next), wantNo: "turn updates on"},
		{name: "with updates off a newer form fetches nothing", lock: next, guide: -1, manifest: true, argv: []string{"config"}, env: map[string]string{"JK_AUTO_UPDATE": "0"}, wantCode: tui.ExitConfig, noUpdate: true,
			wantOut: "auto-update is off (JK_AUTO_UPDATE). Install a jk that reads form " + strconv.Itoa(next) + " (jk self update does), or turn updates on", wantNo: "CI"},
		{name: "with updates off in config.toml a newer form fetches nothing", lock: next, guide: -1, manifest: true, argv: []string{"config"}, config: "[config]\nauto-update = false\n", wantCode: tui.ExitConfig, noUpdate: true,
			wantOut: "auto-update is off ("},
		{name: "no jk.toml: an older wiring is never written by the check", lock: -1, guide: 0, argv: []string{"config"}},
		{name: "beside a jk.toml the wiring is the job's", lock: -1, guide: 0, manifest: true, argv: []string{"config"}},
		{name: "beside an older lock the wiring is the job's", lock: 0, guide: 0, argv: []string{"config"}},
		{name: "an older lock is the next job's", lock: 0, guide: -1, manifest: true, argv: []string{"config"}},
		{name: "exempt: version", lock: next, guide: next, manifest: true, argv: []string{"version"}},
		{name: "exempt: self", lock: next, guide: -1, manifest: true, argv: []string{"self", "status"}},
		{name: "exempt: help", lock: next, guide: -1, manifest: true, argv: []string{"--help"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, wd := formProject(t, tc.lock, tc.guide, tc.manifest)
			h := newHarness(t, tc.env)
			if tc.config != "" {
				writeForm(t, filepath.Join(h.c.jkHome(), "config.toml"), tc.config)
			}
			h.c.getwd = func() (string, error) { return wd, nil }
			h.d.agentChanges = changes
			h.c.formRerun = tc.rerunOf
			updated := false
			h.c.formUpdate = func(_ context.Context, form int) (protocol.UpdateResult, error) {
				updated = true
				if form != next {
					t.Errorf("the update was asked for form %d, want %d", form, next)
				}
				if tc.answer != nil {
					return *tc.answer, nil
				}
				return protocol.UpdateResult{State: "swapped", Version: "9.9.9"}, tc.update
			}
			var rerun string
			h.c.rerun = func(exe string, _ []string) error {
				rerun = exe
				if got := os.Getenv(formRerunVar); got != strconv.Itoa(next) {
					t.Errorf("the run again has %s=%q, want %d", formRerunVar, got, next)
				}
				return errors.New("not here")
			}
			code := h.run(tc.argv...)
			if tc.wantCode != 0 && code != tc.wantCode {
				t.Fatalf("exit %d, want %d: %s%s", code, tc.wantCode, h.out.String(), h.err.String())
			}
			if (rerun != "") != tc.wantRerun || tc.wantRerun && filepath.Base(filepath.Dir(rerun)) != "bin" {
				t.Errorf("rerun %q, want %v", rerun, tc.wantRerun)
			}
			if tc.wantRerun && !strings.Contains(h.out.String()+h.err.String(), "jk 9.9.9 is current, and running it failed: not here") {
				t.Errorf("a run again that failed is not said:\n%s%s", h.out.String(), h.err.String())
			}
			if v, ok := os.LookupEnv(formRerunVar); ok {
				t.Errorf("%s=%s is left in this process's environment", formRerunVar, v)
			}
			if updated && tc.noUpdate {
				t.Errorf("the check fetched a release")
			}
			if len(h.d.setups) > 0 {
				t.Fatalf("the check wrote the wiring: %+v", h.d.setups)
			}
			all := h.out.String() + h.err.String()
			if tc.wantNo != "" && strings.Contains(all, tc.wantNo) {
				t.Errorf("output holds %q:\n%s", tc.wantNo, all)
			}
			if tc.wantOut != "" && !strings.Contains(all, tc.wantOut) {
				t.Errorf("output lacks %q:\n%s", tc.wantOut, all)
			}
			if strings.Contains(all, "rewrote") {
				t.Errorf("a notice without a regeneration:\n%s", all)
			}
			if tc.wantCode == tui.ExitConfig && (!strings.Contains(all, release.FormCode) && !strings.Contains(all, "error: Form: ") || strings.Contains(all, "Form >")) {
				t.Errorf("the refusal is not the job's diagnostic (%s):\n%s", release.FormCode, all)
			}
		})
	}
}

// Where jk may not write the project's files, a form this jk does not read is the chosen
// release's to run (docs/design/project-form.md, "In CI the project chooses the jk"): fetched only
// in CI and online, said in one notice line, run with the re-run's guard; each refusal is one
// error coded core:form, exit 2.
func TestFormSelect(t *testing.T) {
	next := release.Form + 1
	for _, tc := range []struct {
		name        string
		env         map[string]string
		rerunOf     string
		jsonl       bool
		choose      error // the fake choice's error
		wantFetch   bool
		wantNoFetch string
		wantChoose  bool
		wantRerun   bool
		wantOut     string    // in stderr (stdout under -O jsonl)
		guide       int       // the AGENTS.md marker's form (0: none)
		last        time.Time // when withdrawals were last checked, for a choice that did not check (no fetch)
	}{
		{name: "CI fetches and runs the chosen release", env: map[string]string{"CI": "true"}, wantChoose: true, wantFetch: true, wantRerun: true,
			wantOut: "jk 9.8.7 runs this project (form " + strconv.Itoa(next) + "); installed " + version},
		{name: "-O jsonl: which release ran and that it was fetched", env: map[string]string{"CI": "1"}, jsonl: true, wantChoose: true, wantFetch: true, wantRerun: true,
			wantOut: `"type":"form-release","file":"jk-lock.toml","form":` + strconv.Itoa(next) + `,"version":"9.8.7","installed":"` + version + `","fetched":true,"withdrawalsCheckedNow":true,"withdrawalsLastChecked":""`},
		{name: "-O jsonl: the notice is a diagnostic record too", env: map[string]string{"CI": "1"}, jsonl: true, wantChoose: true, wantFetch: true, wantRerun: true,
			wantOut: `"message":"jk 9.8.7 runs this project (form ` + strconv.Itoa(next) + `); installed ` + version + `"`},
		{name: "CI offline fetches nothing", env: map[string]string{"CI": "true", "JK_OFFLINE": "1"}, wantChoose: true, wantNoFetch: "offline", wantRerun: true},
		{name: "the off switch fetches nothing, on CI too", env: map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}, wantChoose: true, wantNoFetch: "auto-update is off (JK_AUTO_UPDATE)", wantRerun: true},
		{name: "a retired form", env: map[string]string{"CI": "true"}, wantChoose: true, wantFetch: true,
			choose:  &release.RetiredError{Form: next, Since: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)},
			wantOut: "jk-lock.toml: form " + strconv.Itoa(next) + " is retired since 2027-01-02: run jk locally and commit the regenerated files"},
		{name: "none installed where nothing is fetched names the release that would", env: map[string]string{"JK_AUTO_UPDATE": "0"}, wantChoose: true, wantNoFetch: "auto-update is off",
			choose:  &release.FetchOffError{Form: next, Would: "9.8.7", Why: "auto-update is off (JK_AUTO_UPDATE)"},
			wantOut: "jk fetches no release by itself here: auto-update is off (JK_AUTO_UPDATE). Install a jk that reads form " + strconv.Itoa(next) + " (jk self update does), or turn updates on, and run the command again (jk 9.8.7 reads form " + strconv.Itoa(next) + ")"},
		{name: "no release reads it", env: map[string]string{"CI": "true"}, wantChoose: true, wantFetch: true,
			choose:  &release.NoReaderError{Form: next, Checked: time.Now()},
			wantOut: "no release writes form " + strconv.Itoa(next) + " yet (last checked just now)"},
		{name: "the chosen jk does not read it either", env: map[string]string{"CI": "true"}, rerunOf: strconv.Itoa(next),
			wantOut: "jk-lock.toml at form " + strconv.Itoa(next) + "; jk " + version + ", which another jk ran for form " + strconv.Itoa(next) + ", reads"},
		{name: "a chosen jk that meets a marker of another form: one error naming both", env: map[string]string{"CI": "true"}, rerunOf: strconv.Itoa(next), guide: next + 1,
			wantOut: "jk-lock.toml at form " + strconv.Itoa(next) + " and AGENTS.md at form " + strconv.Itoa(next+1) + "; jk " + version + ", which another jk ran for form " + strconv.Itoa(next)},
		{name: "offline with no index: the notice says withdrawals were never checked", env: map[string]string{"CI": "true", "JK_OFFLINE": "1"}, wantChoose: true, wantNoFetch: "offline", wantRerun: true,
			wantOut: "installed " + version + "; withdrawals last checked never"},
		{name: "offline: the notice says when withdrawals were last checked", env: map[string]string{"CI": "true", "JK_OFFLINE": "1"}, wantChoose: true, wantNoFetch: "offline", wantRerun: true,
			last: time.Date(2026, 12, 18, 14, 2, 0, 0, time.Local), wantOut: "installed " + version + "; withdrawals last checked 2026-12-18 14:02"},
		{name: "-O jsonl, offline: the record says when withdrawals were last checked", env: map[string]string{"CI": "true", "JK_OFFLINE": "1"}, jsonl: true, wantChoose: true, wantNoFetch: "offline", wantRerun: true,
			last:    time.Date(2026, 12, 18, 14, 2, 0, 0, time.UTC),
			wantOut: `"fetched":false,"withdrawalsCheckedNow":false,"withdrawalsLastChecked":"2026-12-18T14:02:00Z"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guide := -1
			if tc.guide > 0 {
				guide = tc.guide
			}
			_, wd := formProject(t, next, guide, true)
			h := newHarness(t, tc.env)
			h.c.getwd = func() (string, error) { return wd, nil }
			h.c.formRerun = tc.rerunOf
			h.c.formUpdate = func(context.Context, int) (protocol.UpdateResult, error) {
				t.Error("frozen, the daemon was asked to update")
				return protocol.UpdateResult{}, nil
			}
			chose := false
			h.c.formChoose = func(_ context.Context, form int, fetch bool, noFetch string) (release.Selection, error) {
				chose = true
				if form != next || fetch != tc.wantFetch || !strings.Contains(noFetch, tc.wantNoFetch) || fetch && noFetch != "" {
					t.Errorf("chose for form %d, fetch %v (%q); want %d, %v (%q)", form, fetch, noFetch, next, tc.wantFetch, tc.wantNoFetch)
				}
				return release.Selection{Version: "9.8.7", Exe: filepath.Join(t.TempDir(), "versions", "9.8.7", "bin", "jk"), Fetched: fetch, CheckedNow: fetch, LastChecked: tc.last}, tc.choose
			}
			var rerun string
			h.c.rerun = func(exe string, _ []string) error {
				rerun = exe
				if got := os.Getenv(formRerunVar); got != strconv.Itoa(next) {
					t.Errorf("the run has %s=%q, want %d", formRerunVar, got, next)
				}
				return errors.New("not here")
			}
			argv := []string{"config"}
			if tc.jsonl {
				argv = []string{"-O", "jsonl", "config"}
			}
			code := h.run(argv...)
			if code != tui.ExitConfig {
				t.Fatalf("exit %d, want %d: %s%s", code, tui.ExitConfig, h.out.String(), h.err.String())
			}
			if chose != tc.wantChoose || (rerun != "") != tc.wantRerun || tc.wantRerun && !strings.HasSuffix(filepath.ToSlash(rerun), "versions/9.8.7/bin/jk") {
				t.Errorf("chose %v, ran %q; want %v, %v", chose, rerun, tc.wantChoose, tc.wantRerun)
			}
			if tc.wantRerun && !strings.Contains(h.out.String()+h.err.String(), "running jk 9.8.7, which reads it, failed: not here") {
				t.Errorf("a run that failed is not said:\n%s%s", h.out.String(), h.err.String())
			}
			where := h.err.String()
			if tc.jsonl {
				where = h.out.String()
				if h.err.String() != "" {
					t.Errorf("-O jsonl wrote stderr:\n%s", h.err.String())
				}
			} else if tc.wantRerun && h.out.String() != "" {
				t.Errorf("stdout holds:\n%s", h.out.String())
			}
			if tc.wantOut != "" && !strings.Contains(where, tc.wantOut) {
				t.Errorf("lacks %q:\n%s", tc.wantOut, where)
			}
			if v, ok := os.LookupEnv(formRerunVar); ok {
				t.Errorf("%s=%s is left in this process's environment", formRerunVar, v)
			}
		})
	}
}

// A lock older than this jk reads, frozen: the verbs whose purpose is to write it run on this jk with
// updates off, whichever releases are installed; every other verb, and a CI (the off switch set too
// or not), goes to the release the form chose.
func TestFormOlderWriters(t *testing.T) {
	old := release.ReadsSince - 1
	off := map[string]string{"JK_AUTO_UPDATE": "0"}
	onCI := map[string]string{"CI": "true"}
	both := map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}
	for _, tc := range []struct {
		argv   []string
		env    map[string]string
		choose bool
	}{
		{[]string{"lock"}, off, false}, {[]string{"update"}, off, false}, {[]string{"agents"}, off, false},
		{[]string{"config"}, off, true}, {[]string{"build"}, off, true}, {[]string{"add", "x"}, off, true},
		{[]string{"lock"}, onCI, true}, {[]string{"update"}, onCI, true}, {[]string{"agents"}, onCI, true},
		{[]string{"lock"}, both, true}, {[]string{"update"}, both, true}, {[]string{"build"}, both, true},
	} {
		_, wd := formProject(t, old, -1, true)
		h := newHarness(t, tc.env)
		h.c.getwd = func() (string, error) { return wd, nil }
		chose := false
		h.c.formChoose = func(_ context.Context, form int, _ bool, _ string) (release.Selection, error) {
			chose = true
			return release.Selection{}, &release.FetchOffError{Form: form, Would: "9.8.7", Why: "off"}
		}
		code := h.run(tc.argv...)
		if chose != tc.choose || chose && code != tui.ExitConfig {
			t.Errorf("jk %v with %v: chose %v (exit %d), want %v: %s", tc.argv, tc.env, chose, code, tc.choose, h.err.String())
		}
	}
}

// Where the record is read: the root of the nearest jk.toml, or the next jk.toml up when that one
// holds no lock (a member's), bounded by the ceilings; with no jk.toml, the start directory alone.
// The marker is read only past a lock of another form than this jk's.
func TestFormRecordAt(t *testing.T) {
	root, wd := formProject(t, cur(), 0, true)
	member := filepath.Join(root, "a")
	writeForm(t, filepath.Join(member, "jk.toml"), "")
	r := formRecordAt(wd, filepath.Join(member, "jk.toml"), "")
	if r.root != root || !r.hasLock || r.lock != release.Form || r.guideRead {
		t.Errorf("from a member: %+v", r)
	}
	if r := formRecordAt(wd, filepath.Join(member, "jk.toml"), root); r.root != member || r.hasLock || !r.guideRead || r.wired {
		t.Errorf("the ceiling stops the step up: %+v", r)
	}
	if r := formRecordAt(wd, "", ""); r.root != wd || r.hasLock || r.wired {
		t.Errorf("no jk.toml reads the start directory alone: %+v", r)
	}
	writeForm(t, filepath.Join(root, workspace.LockName), "# lock\n")
	if r := formRecordAt(wd, filepath.Join(root, "jk.toml"), ""); !r.guideRead || !r.wired || r.guide != 0 || r.lock != 0 {
		t.Errorf("past an older lock the marker is read: %+v", r)
	}
}

func cur() int { return release.Form }

// The check's cost per invocation, from a working directory six levels below the project's root
// and from the root: the settings search for jk.toml (which the verb's output decision would do
// anyway, timed apart as "search") and the read of the lock's head; the marker is not read past
// a lock of this form.
func BenchmarkFormCheck(b *testing.B) {
	root := b.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		b.Fatal(err)
	}
	writeForm(b, filepath.Join(root, "jk.toml"), "")
	writeForm(b, filepath.Join(root, workspace.LockName), "# h\nform = 1\n\n[inputs]\n"+strings.Repeat("x = \"y\"\n", 200))
	if _, err := agents.SyncGuide(root, agents.Section(agents.Caps{Rename: true}, nil)); err != nil {
		b.Fatal(err)
	}
	for _, at := range []struct{ name, dir string }{{"deep", deep}, {"root", root}} {
		b.Run(at.name+"/search+record", func(b *testing.B) {
			for b.Loop() {
				if r := formRecordAt(at.dir, clientcfg.FindProject(at.dir, ""), ""); r.root != root || r.guideRead {
					b.Fatal(r)
				}
			}
		})
		project := clientcfg.FindProject(at.dir, "")
		b.Run(at.name+"/record", func(b *testing.B) {
			for b.Loop() {
				if r := formRecordAt(at.dir, project, ""); r.root != root || r.guideRead {
					b.Fatal(r)
				}
			}
		})
	}
}
