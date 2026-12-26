package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/releasetest"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// trialHome is a home whose background update just swapped this version in over 0.9.0.
func trialHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	bin := "jk"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	for _, v := range []string{"0.9.0", version} {
		dir := filepath.Join(home, "versions", v, "bin")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, bin), []byte(v), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := releasetest.SealInstalled(filepath.Dir(dir), "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
			t.Fatal(err)
		}
		if err := releasetest.TrustKey(filepath.Dir(filepath.Dir(filepath.Dir(dir))), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
	}
	if err := release.Activate(ownT(t, home), "0.9.0", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "versions", "staged"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sw, err := release.SwapStaged(ownT(t, home)); err != nil || sw.To != version {
		t.Fatalf("swap: %+v, %v", sw, err)
	}
	return home
}

// A version on trial: a dial allowed to start a daemon that succeeds ends the trial; one that
// fails rolls back to the version before, refuses nothing yet, and runs the command again with the
// restored executable, which runs the probe; a dial that may not start a daemon, or that this
// command cancelled, decides nothing.
func TestTrialDial(t *testing.T) {
	failed := errors.New("transport: spawned jkd stopped answering")
	for _, tc := range []struct {
		name     string
		spawn    bool
		err      error
		cancel   bool
		current  string
		kind     string // the trial file's kind afterwards ("" none)
		reran    bool
		errMatch string
	}{
		{"reached its daemon", true, nil, false, version, "", false, ""},
		{"no daemon started", true, failed, false, "0.9.0", "probe", true, "jk 0.9.0, restored, tries the same"},
		{"a probe decides nothing", false, failed, false, version, "trial", false, "stopped answering"},
		{"a cancelled dial decides nothing", true, context.Canceled, true, version, "trial", false, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := trialHome(t)
			var reran string
			c := &client{trial: readSelfTrial(ownT(t, home))}
			if c.trial == nil {
				t.Fatal("no trial read")
			}
			c.trial.rerun = func(exe string, _ []string) error { reran = exe; return errors.New("not here") }
			dial := c.trialDial(func(context.Context, DialRequest) (Daemon, *protocol.HelloResult, error) { return nil, nil, tc.err })
			ctx, cancel := context.WithCancel(context.Background())
			if tc.cancel {
				cancel()
			}
			defer cancel()
			_, _, err := dial(ctx, DialRequest{Spawn: tc.spawn})
			if tc.errMatch == "" && err != nil || tc.errMatch != "" && (err == nil || !strings.Contains(err.Error(), tc.errMatch)) {
				t.Errorf("dial: %v, want %q", err, tc.errMatch)
			}
			if st := release.State(home); st.Current != tc.current {
				t.Errorf("current %q, want %q", st.Current, tc.current)
			}
			if tr, _ := release.ReadTrial(home); tr.Kind != tc.kind {
				t.Errorf("trial %+v; want kind %q", tr, tc.kind)
			}
			if (reran != "") != tc.reran || tc.reran && !release.SameDir(filepath.Dir(reran), filepath.Join(home, "bin")) {
				t.Errorf("reran %q", reran)
			}
			if len(release.Refused(home)) != 0 {
				t.Errorf("refused on one sample: %v", release.Refused(home))
			}
		})
	}
}

// The restored version runs the same dial. When it reaches its daemon the new version gets a second
// try: refused (and the version before says so once) only when that fails too; passed, nothing is
// refused. When the restored version fails as well (the machine's doing), the new one is put back
// and the person sees the new one's failure, once, as this command's error.
func TestProbeDial(t *testing.T) {
	failed := errors.New("transport: the socket directory is not private")
	for _, tc := range []struct {
		name     string
		probe    error // the restored version's dial
		retry    error // the new version's second try (when the probe passed)
		current  string
		refused  bool
		probeErr string
	}{
		{"the restored version passes, the second try fails", nil, failed, version, true, ""},
		{"the restored version passes, the second try passes", nil, nil, "9.9.9", false, ""},
		{"the restored version fails as well", failed, nil, version, false, "jk 9.9.9 could not reach its daemon (jkd: exit status 2), and neither can jk " + version},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			for _, v := range []string{version, "9.9.9"} {
				dir := filepath.Join(home, "versions", v, "bin")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, filepath.Base(homeExe(ownT(t, home)))), []byte(v), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := releasetest.SealInstalled(filepath.Dir(dir), "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
					t.Fatal(err)
				}
				if err := releasetest.TrustKey(filepath.Dir(filepath.Dir(filepath.Dir(dir))), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
					t.Fatal(err)
				}
			}
			if err := release.Activate(ownT(t, home), version, nil, nil); err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(home, "versions", "staged"), []byte("9.9.9\n"), 0o644)
			if _, err := release.SwapStaged(ownT(t, home)); err != nil {
				t.Fatal(err)
			}
			if _, err := release.RollBack(ownT(t, home), "9.9.9", "jkd: exit status 2"); err != nil {
				t.Fatal(err)
			}
			c := &client{trial: readSelfTrial(ownT(t, home))}
			if c.trial == nil || c.trial.Kind != "probe" {
				t.Fatalf("no probe read: %+v", c.trial)
			}
			var ranAs string
			c.trial.rerun = func(exe string, _ []string) error { ranAs = exe; return errors.New("not run in a test") }
			dial := c.trialDial(func(context.Context, DialRequest) (Daemon, *protocol.HelloResult, error) { return nil, nil, tc.probe })
			_, _, err := dial(context.Background(), DialRequest{Spawn: true})
			switch {
			case tc.probeErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.probeErr) {
					t.Errorf("the probe's dial: %v, want %q", err, tc.probeErr)
				}
			case err == nil || !strings.Contains(err.Error(), "tried a second time") || ranAs != homeExe(ownT(t, home)):
				// The probe passed: the new version runs the command again, its second try.
				t.Errorf("the probe's dial: %v, ran as %q, want the new version run again as %s", err, ranAs, homeExe(ownT(t, home)))
			}
			if tc.probe == nil {
				if tr, _ := release.ReadTrial(home); tr.Kind != "retry" || release.State(home).Current != "9.9.9" || len(release.Refused(home)) != 0 {
					t.Fatalf("one sample decided: trial %+v, %+v, refused %v", tr, release.State(home), release.Refused(home))
				}
				// The second try, by 9.9.9.
				defer func(v string) { version = v }(version)
				restored := version
				version = "9.9.9"
				c = &client{trial: readSelfTrial(ownT(t, home))}
				dial = c.trialDial(func(context.Context, DialRequest) (Daemon, *protocol.HelloResult, error) { return nil, nil, tc.retry })
				_, _, _ = dial(context.Background(), DialRequest{Spawn: true})
				version = restored
			}
			if st := release.State(home); st.Current != tc.current {
				t.Errorf("current %q, want %q", st.Current, tc.current)
			}
			// Both failing is the machine's doing: the version before the trial stays, and the new
			// one waits a day, neither refused nor current.
			if deferred := slices.Contains(release.Deferred(home, time.Now()), "9.9.9"); deferred != (tc.probe != nil) {
				t.Errorf("deferred %v, want %v", release.Deferrals(home), tc.probe != nil)
			}
			if _, ok := release.ReadTrial(home); ok && tc.probe != nil {
				t.Error("a trial left after both versions failed")
			}
			rs := release.Refusals(home)
			if (len(rs) == 1 && rs[0].Version == "9.9.9" && strings.HasPrefix(rs[0].Why, "jkd: exit status 2; again: ")) != tc.refused || !tc.refused && len(rs) > 0 {
				t.Errorf("refusals %+v", rs)
			}
			// What the next invocation of this version says.
			var out, errb bytes.Buffer
			c = &client{trial: readSelfTrial(ownT(t, home))}
			d := output.Decision{}
			con := tui.NewConsole(&out, &errb, tui.ThemeFor(d.Out, d.Nerd), tui.ThemeFor(d.Err, d.Nerd))
			c.sayTrial(con, d, &out)
			said := strings.Contains(out.String()+errb.String(), "skipped until a newer release")
			if said != tc.refused {
				t.Errorf("said %q", out.String()+errb.String())
			}
		})
	}
}

// The first console of the new version says, once, that jk was updated: a dim line on stderr, or a
// self-updated record under -O jsonl.
func TestTrialNotice(t *testing.T) {
	for _, tc := range []struct {
		name    string
		machine bool
		passed  bool // the trial passed before the notice was said (an invocation found the lock busy)
	}{
		{"human", false, false},
		{"machine", true, false},
		{"human, the trial over", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := trialHome(t)
			o := ownT(t, home)
			if tc.passed {
				if err := release.PassTrial(o, version); err != nil {
					t.Fatal(err)
				}
			}
			var out, errb bytes.Buffer
			c := &client{own: o, trial: readSelfTrial(o)}
			d := output.Decision{Machine: tc.machine}
			for range 2 {
				con := tui.NewConsole(&out, &errb, tui.ThemeFor(d.Out, d.Nerd), tui.ThemeFor(d.Err, d.Nerd))
				if tc.machine {
					con.Machine(output.NewPrinter(&out))
				}
				c.sayTrial(con, d, &out)
				c.trialSaid = sync.Once{} // a second invocation: the file was taken
			}
			got := out.String() + errb.String()
			want := "jk " + version + " (was 0.9.0)"
			if tc.machine {
				want = `"type":"self-updated","from":"0.9.0","to":"` + version + `"`
			}
			if strings.Count(got, want) != 1 {
				t.Errorf("%q, want %q once", got, want)
			}
		})
	}
}

// A jk the background update replaced while it ran runs itself again as the current version, or,
// relaying MCP, connects without draining and starts the current version's daemon; every dial says
// the client's off switch.
func TestHomeDial(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "versions"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, "versions", "current"), []byte("9.9.9\n"), 0o644)
	inBin := filepath.Join(home, "bin", "jk")
	defer func(e func() (string, error)) { executable = e }(executable)
	for _, tc := range []struct {
		name, exe     string
		relaying      bool
		env           []string
		reran         bool
		purpose, from string
		off           string
	}{
		{"not the home's jk", filepath.Join(t.TempDir(), "jk"), false, nil, false, protocol.PurposeConnect, "", ""},
		{"stale: runs again", inBin, false, nil, true, "", "", ""},
		{"stale relay: no drain", inBin, true, nil, false, protocol.PurposeProbe, homeExe(ownT(t, home)), ""},
		{"CI", filepath.Join(t.TempDir(), "jk"), false, []string{"CI=true"}, false, protocol.PurposeConnect, "", "CI=true"},
		{"JENKINS_URL alone", filepath.Join(t.TempDir(), "jk"), false, []string{"JENKINS_URL=http://ci/"}, false, protocol.PurposeConnect, "", "JENKINS_URL=http://ci/"},
		{"switch off", filepath.Join(t.TempDir(), "jk"), false, []string{"JK_AUTO_UPDATE=0", "CI=true"}, false, protocol.PurposeConnect, "", "JK_AUTO_UPDATE=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executable = func() (string, error) { return tc.exe, nil }
			var reran string
			var got DialRequest
			own, _ := release.Own(home, tc.exe) // as newClient decides it
			c := &client{homeDir: home, own: own, relaying: tc.relaying, environ: func() []string { return tc.env },
				rerun: func(exe string, _ []string) error { reran = exe; return errors.New("not here") }}
			dial := c.homeDial(func(_ context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
				got = r
				return nil, nil, nil
			})
			_, _, err := dial(context.Background(), DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
			defer os.Unsetenv(staleReexecEnv)
			if tc.reran {
				if reran != homeExe(ownT(t, home)) || err == nil || os.Getenv(staleReexecEnv) == "" {
					t.Errorf("reran %q, %v", reran, err)
				}
				return
			}
			if reran != "" || err != nil || got.Purpose != tc.purpose || got.Exe != tc.from || got.UpdatesOff != tc.off {
				t.Errorf("reran %q, err %v, request %+v", reran, err, got)
			}
		})
	}
}

// ownT is the test's home as a jk installed in it owns it (its bin made when absent).
func ownT(t testing.TB, home string) release.Owned {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	o, err := release.Own(home, filepath.Join(home, "bin", "jk"))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// testReleaseKey signs the SHA256SUMS of the versions the tests lay out by hand.
var testReleaseKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))

// A person's own activation skips the client's start-up recovery: its verb supersedes the record.
func TestExplicitActivation(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want bool
	}{
		{[]string{"self", "update"}, true},
		{[]string{"--no-ansi", "self", "update", "2.0.1"}, true},
		{[]string{"self", "rollback"}, true},
		{[]string{"self", "activate", "2.0.1"}, true},
		{[]string{"self", "status"}, false},
		{[]string{"build"}, false},
		{[]string{"update", "self"}, false},
		{nil, false},
	} {
		if got := explicitActivation(tc.argv); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.argv, got, tc.want)
		}
	}
}

// A self-update leaves the pack payloads of the versions it keeps: a project held to an older one
// still builds, offline too (release.Retain takes a payload with its version).
func TestUpdateKeepsOtherVersionsPayloads(t *testing.T) {
	home := t.TempDir()
	digest := strings.Repeat("a", 64)
	writeFile(t, filepath.Join(home, "packs", "demo", release.PayloadFile),
		`{"pack":"demo","version":"1.0.3","archive":"`+release.PackArchiveName("demo", "1.0.3")+`","sha256":"`+digest+`","size":1}`)
	for _, v := range []string{"1.0.1", "1.0.2", "1.0.3"} {
		writeFile(t, filepath.Join(home, "pack-payloads", "demo", v, ".payload"), digest+"\n")
	}
	var out, errb bytes.Buffer
	d := output.Decision{}
	con := tui.NewConsole(&out, &errb, tui.ThemeFor(d.Out, d.Nerd), tui.ThemeFor(d.Err, d.Nerd))
	(&client{}).updatePackPayloads(t.Context(), ownT(t, home), "http://127.0.0.1:1", con)
	for _, v := range []string{"1.0.1", "1.0.2", "1.0.3"} {
		if !fileExists(filepath.Join(home, "pack-payloads", "demo", v, ".payload")) {
			t.Errorf("%s's payload was removed", v)
		}
	}
	if said := out.String() + errb.String(); said != "" {
		t.Errorf("said %q", said)
	}
}
