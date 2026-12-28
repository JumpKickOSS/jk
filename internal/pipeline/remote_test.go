package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/protocol"
)

// The team's key seed: JK_CACHE_KEY_SEED, else the file [cache] key-seed-file names; off takes
// none; one other users can read is used, with a warning; a short one, or a file that cannot be read, takes none and says why (never the seed).
func TestRemoteKeySeedSettings(t *testing.T) {
	home := t.TempDir()
	seedFile := filepath.Join(home, "seed")
	if err := os.WriteFile(seedFile, []byte("a seed from a file, long enough\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	remote := map[string]string{"JK_CACHE_REMOTE": "https://cache.example/jk"}
	with := func(k, v string) map[string]string {
		m := map[string]string{k: v}
		for a, b := range remote {
			m[a] = b
		}
		return m
	}

	config("")
	if s, err := ReadRemote(home, env(remote)); err != nil || s.KeySeed != nil || s.SeedOff {
		t.Errorf("no seed set: %+v %v", s, err)
	}
	if s, err := ReadRemote(home, env(with("JK_CACHE_KEY_SEED", "a team seed in the environment"))); err != nil || string(s.KeySeed) != "a team seed in the environment" {
		t.Errorf("the environment's seed: %v", err)
	}
	if s, _ := ReadRemote(home, env(with("JK_CACHE_KEY_SEED", "off"))); !s.SeedOff || s.KeySeed != nil {
		t.Errorf("off: %+v", s.SeedOff)
	}
	s, err := ReadRemote(home, env(with("JK_CACHE_KEY_SEED", "short")))
	if !s.SeedOff || s.KeySeed != nil || err == nil || strings.Contains(err.Error(), "short") {
		t.Errorf("a short seed: off %v, err %v", s.SeedOff, err)
	}
	config("[cache]\nkey-seed-file = \"" + filepath.ToSlash(seedFile) + "\"\n")
	if s, err := ReadRemote(home, env(remote)); err != nil || string(s.KeySeed) != "a seed from a file, long enough" {
		t.Errorf("the file's seed: %v", err)
	}
	if runtime.GOOS != "windows" { // one other users can read is used, and said
		if err := os.Chmod(seedFile, 0o644); err != nil {
			t.Fatal(err)
		}
		if s, err := ReadRemote(home, env(remote)); s.KeySeed == nil || !errors.Is(err, creds.ErrInsecure) || !strings.Contains(err.Error(), "key-seed-file") || strings.Contains(err.Error(), "long enough") {
			t.Errorf("a seed file others can read: seed %v, err %v", s.KeySeed != nil, err)
		}
	}
	config("[cache]\nkey-seed-file = \"" + filepath.ToSlash(filepath.Join(home, "absent")) + "\"\n")
	if s, err := ReadRemote(home, env(remote)); !s.SeedOff || err == nil {
		t.Errorf("an unreadable seed file: off %v, err %v", s.SeedOff, err)
	}
}

// TestRemoteUploads is whether a job uploads: JK_CACHE_REMOTE_WRITE, else [cache] remote-write,
// else only on a hosted CI's own variable (ci.Hosted: CI or CONTINUOUS_INTEGRATION set by hand,
// as a coding agent's verification build does, JENKINS_URL, which a developer exports for the
// Jenkins CLI, and TEAMCITY_VERSION and CIRCLECI, whose pull requests jk cannot always tell, are
// none), and never for
// a pull or merge request. The job's variables are its client's environment alone; jkd's only
// for a job that carries none. Only a CI the default leaves without uploads gets the info note,
// which names the variable, never its value.
func TestRemoteUploads(t *testing.T) {
	const remote = "https://cache.example/jk"
	none := map[string]string{} // a job carrying an environment with none of these set
	for _, c := range []struct {
		name     string
		job, jkd map[string]string // nil job: a job that carries no environment
		config   string
		want     bool
		note     string // the variable the note names, "" for no note
	}{
		{name: "a developer's machine", job: none},
		{name: "CI=true alone", job: map[string]string{"CI": "true"}, note: "CI"},
		{name: "CONTINUOUS_INTEGRATION alone", job: map[string]string{"CONTINUOUS_INTEGRATION": "1"}, note: "CONTINUOUS_INTEGRATION"},
		{name: "JENKINS_URL alone", job: map[string]string{"JENKINS_URL": "https://user:token@ci.example/"}, note: "JENKINS_URL"},
		{name: "TEAMCITY_VERSION alone", job: map[string]string{"TEAMCITY_VERSION": "2025.1"}, note: "TEAMCITY_VERSION"},
		{name: "CircleCI alone", job: map[string]string{"CI": "true", "CIRCLECI": "true"}, note: "CI"},
		{name: "a CircleCI pull request with JK_CACHE_REMOTE_WRITE=1", job: map[string]string{"CIRCLECI": "true", "CIRCLE_PULL_REQUEST": "https://github.com/o/r/pull/1", "JK_CACHE_REMOTE_WRITE": "1"}},
		{name: "a CircleCI branch build with JK_CACHE_REMOTE_WRITE=1", job: map[string]string{"CIRCLECI": "true", "JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "CI=false", job: map[string]string{"CI": "false"}},
		{name: "BUILD_NUMBER is not a CI", job: map[string]string{"BUILD_NUMBER": "17"}},
		{name: "GitHub Actions", job: map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}, want: true},
		{name: "a merge queue", job: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "merge_group"}, want: true},
		{name: "Azure Pipelines", job: map[string]string{"TF_BUILD": "True"}, want: true},
		{name: "GITHUB_ACTIONS=false", job: map[string]string{"CI": "true", "GITHUB_ACTIONS": "false"}, note: "CI"},
		{name: "a hosted CI in jkd's environment, a job carrying none", jkd: map[string]string{"GITLAB_CI": "true"}, want: true},
		{name: "a hosted CI in jkd's environment, a job carrying its own", job: none, jkd: map[string]string{"GITLAB_CI": "true"}},
		{name: "a pull request on a hosted CI", job: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request"}},
		{name: "a pull_request_target run", job: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request_target"}},
		{name: "a merge request with JK_CACHE_REMOTE_WRITE=1", job: map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_SOURCE": "merge_request_event", "JK_CACHE_REMOTE_WRITE": "1"}},
		{name: "a Travis pull request with remote-write true", job: map[string]string{"TRAVIS": "true", "TRAVIS_PULL_REQUEST": "4"}, config: "[cache]\nremote-write = true\n"},
		{name: "a Buildkite branch build", job: map[string]string{"BUILDKITE": "true", "BUILDKITE_PULL_REQUEST": "false"}, want: true},
		{name: "JK_CACHE_REMOTE_WRITE=1 on a developer's machine", job: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "jkd's JK_CACHE_REMOTE_WRITE=1, a job carrying none", jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "jkd's JK_CACHE_REMOTE_WRITE=1, a job carrying its own", job: none, jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}},
		{name: "jkd's JK_CACHE_REMOTE_WRITE=1, an agent's CI=true build", job: map[string]string{"CI": "true"}, jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, note: "CI"},
		{name: "JK_CACHE_REMOTE_WRITE=1 under CI=true alone", job: map[string]string{"CI": "true", "JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "JK_CACHE_REMOTE_WRITE=0 on a hosted CI", job: map[string]string{"GITHUB_ACTIONS": "true", "JK_CACHE_REMOTE_WRITE": "0"}},
		{name: "remote-write true on a developer's machine", job: none, config: "[cache]\nremote-write = true\n", want: true},
		{name: "remote-write true under CI=true alone", job: map[string]string{"CI": "true"}, config: "[cache]\nremote-write = true\n", want: true},
		{name: "remote-write false on a hosted CI", job: map[string]string{"GITHUB_ACTIONS": "true"}, config: "[cache]\nremote-write = false\n"},
		{name: "remote-write false under CI=true alone", job: map[string]string{"CI": "true"}, config: "[cache]\nremote-write = false\n"},
		{name: "JK_CACHE_REMOTE_WRITE=0 over remote-write true", job: map[string]string{"JK_CACHE_REMOTE_WRITE": "0"}, config: "[cache]\nremote-write = true\n"},
		{name: "JK_CACHE_REMOTE_WRITE=1 over remote-write false", job: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, config: "[cache]\nremote-write = false\n", want: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			jkd := map[string]string{"JK_CACHE_REMOTE": remote}
			for k, v := range c.jkd {
				jkd[k] = v
			}
			p := &Pipeline{cfg: Config{LookupEnv: func(k string) (string, bool) { v, ok := jkd[k]; return v, ok }}}
			s, err := ReadRemote(home, p.getenv)
			if err != nil {
				t.Fatal(err)
			}
			lookup := p.lookupFor(c.job)
			env := func(k string) string { v, _ := lookup(k); return v }
			if got := s.Uploads(env); got != c.want {
				t.Errorf("uploads %v, want %v", got, c.want)
			}
			note := s.UploadsNote(env)
			if (note != "") != (c.note != "") || c.note != "" && !strings.Contains(note, ": "+c.note+" alone does not turn uploads on") {
				t.Errorf("note %q, want one naming %q", note, c.note)
			}
			if note != "" && (!strings.Contains(note, "this build does not upload") || !strings.Contains(note, "JK_CACHE_REMOTE_WRITE=1") ||
				!strings.Contains(note, "[cache] remote-write = true") || strings.Contains(note, "=true") || strings.Contains(note, "token")) {
				t.Errorf("note %q", note)
			}
		})
	}
	// No remote cache: nothing uploads and nothing is said.
	var off RemoteSettings
	env := func(k string) string { return map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}[k] }
	if off.Uploads(env) || off.UploadsNote(env) != "" {
		t.Error("no remote cache uploads or speaks")
	}
}

// TestJobUploadsThroughRun runs real builds (the Go pack, in process) through Pipeline.Run with a
// remote cache: the job's own decision reaches the stores of its steps. CI=true alone uploads
// nothing and says why on the job's channel; a hosted CI's variable in the job's environment
// uploads although jkd's has none; JK_CACHE_REMOTE_WRITE=1 jkd was started with does not outlive
// the command that started it (a later job carrying its own environment does not upload); a job
// carrying none takes jkd's; a job jkd starts by itself never uploads, whatever its environment.
func TestJobUploadsThroughRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	goroot := filepath.Dir(filepath.Dir(goBin))
	if out, err := exec.Command(goBin, "env", "GOROOT").Output(); err == nil {
		goroot = strings.TrimSpace(string(out))
	}
	inst, ok := gopack.InspectHome(goroot)
	if !ok {
		t.Skipf("no Go install at %s", goroot)
	}
	opts := gopack.Options{Installs: func() []protocol.Install { return []protocol.Install{inst} }}
	const note = "remote cache: this build does not upload: CI alone does not turn uploads on"
	for _, c := range []struct {
		name     string
		job, jkd map[string]string // nil job: a job that carries no environment
		trigger  string
		uploads  bool
		note     bool
	}{
		{name: "CI=true alone", job: map[string]string{"CI": "true"}, note: true},
		{name: "a hosted CI in the job's environment", job: map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}, uploads: true},
		{name: "a hosted CI's pull request", job: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request_target"}},
		{name: "jkd started with JK_CACHE_REMOTE_WRITE=1, a later job without it", job: map[string]string{}, jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}},
		{name: "jkd started on a hosted CI, a later job without it", job: map[string]string{}, jkd: map[string]string{"GITHUB_ACTIONS": "true"}},
		{name: "a job carrying no environment takes jkd's", jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, uploads: true},
		{name: "a job jkd starts by itself", job: map[string]string{"GITHUB_ACTIONS": "true", "JK_CACHE_REMOTE_WRITE": "1"}, trigger: protocol.TriggerJkd},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := cachetest.New()
			defer srv.Close()
			base := t.TempDir()
			root := filepath.Join(base, "ws")
			writeFiles(t, root, map[string]string{
				"jk.toml": "name = \"m\"\n",
				"go.mod":  "module m\n\ngo 1.22\n",
				"a.go":    "package m\n\nfunc Hello() string { return \"hi\" }\n",
			})
			t.Setenv("JK_CEILING_DIRECTORIES", base)
			jkd := map[string]string{"JK_CACHE_REMOTE": srv.URL}
			for k, v := range c.jkd {
				jkd[k] = v
			}
			p, err := New(Config{Home: filepath.Join(base, "jkhome"), HelperDir: t.TempDir(), Packs: []string{},
				LookupEnv: func(k string) (string, bool) { v, ok := jkd[k]; return v, ok },
				InProcess: []InProcessPack{{Descriptor: gopack.New(opts).Descriptor(), New: func() InProcessHost { return gopack.New(opts) }}}})
			if err != nil {
				t.Fatal(err)
			}
			var env map[string]string
			if c.job != nil {
				env = map[string]string{"HOME": filepath.Join(base, "home"), "PATH": filepath.Join(goroot, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"),
					"GOPATH": filepath.Join(base, "gopath"), "GOCACHE": filepath.Join(base, "gocache"), "GOFLAGS": "", "GOTOOLCHAIN": "local", "GOPROXY": "off", "JK_CACHE_REMOTE": srv.URL}
				for k, v := range c.job {
					env[k] = v
				}
			}
			job := &daemon.Job{Verb: "build", Dir: root, Request: protocol.SubmitParams{Verb: "build", Dir: root, Env: env, Trigger: c.trigger,
				Build: &protocol.BuildRequest{}}}
			var said []string
			out, err := p.Run(context.Background(), job, func(e protocol.JobEvent) {
				if n, ok := e.(*protocol.Note); ok {
					said = append(said, n.Text)
				}
			})
			if err != nil || out.Status != protocol.JobSucceeded {
				t.Fatalf("build: %v %+v", err, out)
			}
			if err := p.Close(context.Background()); err != nil { // flushes the uploads
				t.Fatal(err)
			}
			if got := srv.Records() > 0; got != c.uploads {
				t.Errorf("uploaded %d records, want uploads %v (calls %v)", srv.Records(), c.uploads, srv.Calls)
			}
			told := strings.Contains(strings.Join(said, "\n"), note)
			if told != c.note {
				t.Errorf("the note told %v, want %v: %q", told, c.note, said)
			}
		})
	}
}

// A job's remote cache is the one its client's environment and the config.toml of now name, one view
// for each service, credential, seed and proxy; the views past maxTiers go, the least used first; and
// no log line holds what a setting must not say.
func TestJobCacheIsTheAskers(t *testing.T) {
	var log bytes.Buffer
	home := t.TempDir()
	started := map[string]string{"JK_CACHE_REMOTE": "https://started.example/jk", "HTTPS_PROXY": "http://ann:proxy-word@proxy:3128"}
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), Packs: []string{}, Logger: slog.New(slog.NewTextHandler(&log, nil)),
		Env:       func() []string { return []string{"PATH=/bin", "HTTPS_PROXY=http://ann:proxy-word@proxy:3128"} },
		LookupEnv: func(k string) (string, bool) { v, ok := started[k]; return v, ok },
		InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	if got := p.sharedEnv(); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("the environment of what serves every job: %q", got)
	}
	of := func(env map[string]string) (*action.Cache, RemoteSettings) {
		lookup := p.lookupFor(env)
		return p.jobCache(env, func(k string) string { v, _ := lookup(k); return v })
	}
	one := map[string]string{"JK_CACHE_REMOTE": "https://one.example/jk", "JK_CACHE_REMOTE_TOKEN": "tok-secret-1"}
	first, s := of(one)
	if s.URL != "https://one.example/jk" || !first.HasRemote() {
		t.Fatalf("the asker's service: %+v", s)
	}
	if again, _ := of(maps.Clone(one)); again != first {
		t.Error("the same settings made another view")
	}
	for name, change := range map[string][2]string{"token": {"JK_CACHE_REMOTE_TOKEN", "tok-secret-2"}, "proxy": {"HTTPS_PROXY", "http://ann:proxy-word@other:3128"},
		"seed": {"JK_CACHE_KEY_SEED", "0123456789abcdef-seed"}} {
		env := maps.Clone(one)
		env[change[0]] = change[1]
		if c, _ := of(env); c == first {
			t.Errorf("another %s, the same view", name)
		}
	}
	if c, s := of(map[string]string{}); c != p.cache || c.HasRemote() || s.URL != "" {
		t.Errorf("a client that names no service gets %+v", s)
	}
	if _, s := of(nil); s.URL != started["JK_CACHE_REMOTE"] {
		t.Errorf("a request with no environment gets %+v", s)
	}
	config := filepath.Join(home, "config.toml")
	if err := os.WriteFile(config, []byte("[cache]\nremote = \"https://file.example/jk\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, s := of(map[string]string{}); s.URL != "https://file.example/jk" {
		t.Errorf("config.toml, written since: %+v", s)
	}
	if c, _ := of(map[string]string{"JK_CACHE_REMOTE": "off"}); c.HasRemote() {
		t.Error("off asks config.toml's service")
	}
	for i := range 2 * maxTiers {
		of(map[string]string{"JK_CACHE_REMOTE": fmt.Sprintf("https://s%d.example/jk", i)})
	}
	if n := len(p.tiers.by); n != maxTiers {
		t.Errorf("%d views kept, want %d", n, maxTiers)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config, 0o700); err != nil { // there and not readable
		t.Fatal(err)
	}
	of(map[string]string{})
	of(map[string]string{})
	if n := strings.Count(log.String(), "remote cache settings"); n != 1 {
		t.Errorf("a config.toml that cannot be read is said %d times, want once:\n%s", n, log.String())
	}
	for _, secret := range []string{"proxy-word", "tok-secret", "0123456789abcdef"} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("the log holds %q:\n%s", secret, log.String())
		}
	}
}
