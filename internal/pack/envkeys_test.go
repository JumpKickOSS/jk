package pack

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// Key material that took a value from the environment, and an env input, keep the value out of
// every record whatever the setting or the variable is called and however short the value is, with
// no value masked. Under the team's seed the result is shared and a second machine replays it; with
// no seed, or of a variable that is a credential by its name or by what the job makes of it, it
// stays on this machine and nothing asks the service about its key.
func TestWhatTookTheEnvironmentIsSealedOrStaysHome(t *testing.T) {
	const step = "lib:toy:compile"
	item := func(name, text string, env ...string) func(*PlannedAction) {
		return func(pa *PlannedAction) {
			pa.Key.Material = append(pa.Key.Material, protocol.KeyItem{Name: name, Value: &text, Env: env})
		}
	}
	digest := func(text string, env ...string) func(*PlannedAction) {
		return func(pa *PlannedAction) {
			pa.Key.Material = append(pa.Key.Material, protocol.KeyItem{Name: "spec", Digest: action.EnvDigest(text), Env: env})
		}
	}
	input := func(name string) func(*PlannedAction) {
		return func(pa *PlannedAction) { pa.Inputs = append(pa.Inputs, protocol.Input{Role: "env", Env: name}) }
	}
	personal := func(pa *PlannedAction) {
		pa.Key.Material = append(pa.Key.Material, protocol.KeyItem{Name: "user-config", Digest: action.EnvDigest("zq9x7"), Personal: true})
	}
	held := secrets.New()
	held.Add(nil, []string{"CI_VALUE"})
	env := map[string]string{"CI_X": "zq9x7", "CI_PASSWORD": "zq9x7", "CI_VALUE": "zq9x7"}
	for _, tc := range []struct {
		name   string
		mark   func(*PlannedAction)
		shared bool // under a seed
	}{
		{"a url", item("env", "DATABASE_URL=postgres://u:zq9x7@db\n", "CI_X"), true},
		{"a short token", item("env", "API_TOKEN=zq9x7\n", "CI_VALUE"), false},
		{"a digest over a token", digest("zq9x7", "CI_X", "CI_VALUE"), false},
		{"a token's variable, read by itself", input("CI_VALUE"), false},
		{"a file that may hold a login", personal, true},
		{"a digest", digest("zq9x7", "CI_X"), true},
		{"an env input", input("CI_X"), true},
		{"several, one a credential's", item("env", "A=zq9x7 B=zq9x7", "CI_X", "CI_PASSWORD"), false},
		{"a credential's env input", input("CI_PASSWORD"), false},
	} {
		for _, seeded := range []bool{true, false} {
			t.Run(tc.name+map[bool]string{true: ", a seed", false: ", no seed"}[seeded], func(t *testing.T) {
				srv := cachetest.New()
				defer srv.Close()
				if seeded {
					srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
				}
				home := func(write bool) (*ws, func() string) {
					w := newWS(t, []string{"toy"}, withRemote(srv.URL, write))
					lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
					p := w.plan(lib)
					tc.mark(p.Actions[step])
					return w, func() string {
						r, err := w.m.Run(action.Uploading(context.Background(), w.uploads), w.s, "job", p,
							RunOptions{Sink: w, Secrets: held, LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }}, nil, sched.KeepGoing)
						if err != nil || !r.Success {
							t.Fatalf("run: %v %v", err, statuses(r))
						}
						return statuses(r)[step]
					}
				}
				a, run := home(true)
				if st := run(); st != "succeeded" {
					t.Fatalf("first run: %s", st)
				}
				if st := run(); st != "cache-hit" {
					t.Errorf("second run: %s, want a hit on this machine", st)
				}
				flushUploads(t, a.cache)
				_ = filepath.WalkDir(filepath.Join(a.root, ".cache", "actions"), func(f string, d fs.DirEntry, err error) error {
					if err == nil && d.Type().IsRegular() {
						if b, _ := os.ReadFile(f); strings.Contains(string(b), "zq9x7") {
							t.Errorf("a record here holds the value:\n%s", b)
						}
					}
					return nil
				})
				shared := seeded && tc.shared
				if (srv.Records() > 0) != shared || !shared && srv.Count("records/lookup") > 0 {
					t.Errorf("the service holds %d records and answered %d lookups, want shared %v", srv.Records(), srv.Count("records/lookup"), shared)
				}
				for _, k := range srv.RecordKeys() {
					if text := srv.Record(k); strings.Contains(text, "zq9x7") || strings.Contains(text, "hmac:") || strings.Contains(text, action.EnvDigest("zq9x7")) {
						t.Errorf("the service holds the value or a digest of it:\n%s", text)
					}
				}
				_, runB := home(false)
				if st := runB(); (st == "cache-hit") != shared {
					t.Errorf("another machine: %s, want a replay %v", st, shared)
				}
			})
		}
	}
}

// What an earlier run read is valued now into a key that is looked up here; the service is asked
// for it only under a seed, for without one the key is a plain digest over the value.
func TestAKeyOverReadsIsAskedOfTheServiceOnlyUnderASeed(t *testing.T) {
	for _, seeded := range []bool{true, false} {
		srv := cachetest.New()
		if seeded {
			srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
		}
		w, p := remoteHome(t, srv, true, "one\n")
		w.runWith(p, map[string]string{"TOY_READ": "a"})
		flushUploads(t, w.cache)
		before := srv.Count("records/lookup")
		w.runWith(p, map[string]string{"TOY_READ": "b"}) // the read set is this machine's, its key new
		// One lookup is the planned key's, which holds no value.
		n := srv.Count("records/lookup") - before
		if seeded && n < 2 || !seeded && n != 1 {
			t.Errorf("seed %v: %d lookups", seeded, n)
		}
		srv.Close()
	}
}

// A variable the job takes a credential from is one for every module: a read set that names it
// neither leaves this machine nor is taken from the service, under a seed too.
func TestAReadSetOverACredentialStaysHome(t *testing.T) {
	root := t.TempDir()
	pa := &PlannedAction{Root: root, Dir: filepath.Join(root, "b")}
	for _, credentials := range [][]string{nil, {"CI_VALUE"}} {
		held := secrets.New()
		held.Add(nil, credentials)
		x := &Executor{opts: RunOptions{Secrets: held, LookupEnv: func(string) (string, bool) { return "", false }}}
		_, leaves := x.toShared(pa, &protocol.ExecReads{Env: []string{"CI_VALUE"}})
		_, why := x.fromShared(pa, []byte(`{"env":["CI_VALUE"]}`))
		if want := credentials == nil; leaves != want || (why == "") != want {
			t.Errorf("credentials %q: leaves %v, refused %q", credentials, leaves, why)
		}
	}
}

// A run asks for the key seed once: its keys are all made alike, though the seed is issued anew
// while it runs.
func TestARunHasOneSeal(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	now := time.Now()
	w := newWS(t, []string{"toy"}, withRemote(srv.URL, false), func(_ *ws, cfg *Config) { action.WithClock(func() time.Time { return now })(cfg.Cache) })
	x := w.m.Executor(nil, RunOptions{})
	was := x.envSeal().Seal("V", "x")
	srv.Seed, srv.SeedID, now = []byte(strings.Repeat("next seed ", 4)), "s2", now.Add(2*time.Hour)
	if got := x.envSeal().Seal("V", "x"); got != was || srv.Count("key-seed") != 1 {
		t.Errorf("the run's seal moved from %s to %s (%d requests)", was, got, srv.Count("key-seed"))
	}
	if got := w.m.Executor(nil, RunOptions{}).envSeal().Seal("V", "x"); got == was {
		t.Error("the next run keeps the old seal")
	}
}
