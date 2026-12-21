package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The team's key seed: JK_CACHE_KEY_SEED, else the file [cache] key-seed-file names; off takes
// none; a short one, or a file that cannot be read, takes none and says why (never the seed).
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
	config("[cache]\nkey-seed-file = \"" + filepath.ToSlash(filepath.Join(home, "absent")) + "\"\n")
	if s, err := ReadRemote(home, env(remote)); !s.SeedOff || err == nil {
		t.Errorf("an unreadable seed file: off %v, err %v", s.SeedOff, err)
	}
}

// TestRemoteUploads is whether a job uploads: JK_CACHE_REMOTE_WRITE (the job's client
// environment, else jkd's), else [cache] remote-write, else only on a real CI's own variable
// (ci.Hosted: CI or CONTINUOUS_INTEGRATION set by hand, as a coding agent's verification build
// does, or JENKINS_URL, which a developer exports for the Jenkins CLI, is no evidence), and never
// for a pull or merge request. Only a CI the default leaves without uploads gets the info note.
func TestRemoteUploads(t *testing.T) {
	const remote = "https://cache.example/jk"
	for _, c := range []struct {
		name     string
		job, jkd map[string]string
		config   string
		want     bool
		note     string // the cause the note names, "" for no note
	}{
		{name: "a developer's machine"},
		{name: "CI=true alone", job: map[string]string{"CI": "true"}, note: "CI=true"},
		{name: "CONTINUOUS_INTEGRATION alone", job: map[string]string{"CONTINUOUS_INTEGRATION": "1"}, note: "CONTINUOUS_INTEGRATION=1"},
		{name: "JENKINS_URL alone", job: map[string]string{"JENKINS_URL": "http://ci/"}, note: "JENKINS_URL=http://ci/"},
		{name: "CI=false", job: map[string]string{"CI": "false"}},
		{name: "BUILD_NUMBER is not a CI", job: map[string]string{"BUILD_NUMBER": "17"}},
		{name: "GitHub Actions", job: map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}, want: true},
		{name: "Azure Pipelines", job: map[string]string{"TF_BUILD": "True"}, want: true},
		{name: "GITHUB_ACTIONS=false", job: map[string]string{"CI": "true", "GITHUB_ACTIONS": "false"}, note: "CI=true"},
		{name: "a hosted CI in jkd's environment", jkd: map[string]string{"GITLAB_CI": "true"}, want: true},
		{name: "a pull request on a hosted CI", job: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request"}},
		{name: "a merge request with JK_CACHE_REMOTE_WRITE=1", job: map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_SOURCE": "merge_request_event", "JK_CACHE_REMOTE_WRITE": "1"}},
		{name: "a pull request with remote-write true", job: map[string]string{"BUILDKITE_PULL_REQUEST": "12"}, config: "[cache]\nremote-write = true\n"},
		{name: "JK_CACHE_REMOTE_WRITE=1 on a developer's machine", job: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "JK_CACHE_REMOTE_WRITE=1 in jkd's environment", jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "JK_CACHE_REMOTE_WRITE=1 under CI=true alone", job: map[string]string{"CI": "true", "JK_CACHE_REMOTE_WRITE": "1"}, want: true},
		{name: "JK_CACHE_REMOTE_WRITE=0 on a hosted CI", job: map[string]string{"GITHUB_ACTIONS": "true", "JK_CACHE_REMOTE_WRITE": "0"}},
		{name: "the job's JK_CACHE_REMOTE_WRITE=0 over jkd's 1", job: map[string]string{"JK_CACHE_REMOTE_WRITE": "0"}, jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}},
		{name: "remote-write true on a developer's machine", config: "[cache]\nremote-write = true\n", want: true},
		{name: "remote-write true under CI=true alone", job: map[string]string{"CI": "true"}, config: "[cache]\nremote-write = true\n", want: true},
		{name: "remote-write false on a hosted CI", job: map[string]string{"GITHUB_ACTIONS": "true"}, config: "[cache]\nremote-write = false\n"},
		{name: "remote-write false under CI=true alone", job: map[string]string{"CI": "true"}, config: "[cache]\nremote-write = false\n"},
		{name: "JK_CACHE_REMOTE_WRITE=0 over remote-write true", job: map[string]string{"JK_CACHE_REMOTE_WRITE": "0"}, config: "[cache]\nremote-write = true\n"},
		{name: "JK_CACHE_REMOTE_WRITE=1 over remote-write false", jkd: map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, config: "[cache]\nremote-write = false\n", want: true},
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
			env := p.jobGetenv(c.job)
			if got := s.Uploads(env); got != c.want {
				t.Errorf("uploads %v, want %v", got, c.want)
			}
			note := s.UploadsNote(env)
			if (note != "") != (c.note != "") || c.note != "" && !strings.Contains(note, c.note+" alone") {
				t.Errorf("note %q, want one naming %q", note, c.note)
			}
			if note != "" && (!strings.Contains(note, "JK_CACHE_REMOTE_WRITE=1") || !strings.Contains(note, "[cache] remote-write = true")) {
				t.Errorf("note %q names neither switch", note)
			}
		})
	}
	// No remote cache: nothing uploads and nothing is said.
	var none RemoteSettings
	env := func(k string) string { return map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}[k] }
	if none.Uploads(env) || none.UploadsNote(env) != "" {
		t.Error("no remote cache uploads or speaks")
	}
}
