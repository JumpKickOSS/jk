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

// TestRemoteWriteDefault: with neither JK_CACHE_REMOTE_WRITE nor [cache] remote-write, a machine
// uploads only where CI itself is set (ci.Declared: a CI's own variable alone, which a developer
// may export for another tool, is not enough) and never for a pull or merge request; the setting
// outranks the default either way.
func TestRemoteWriteDefault(t *testing.T) {
	remote := "https://cache.example/jk"
	for _, c := range []struct {
		name   string
		env    map[string]string
		config string
		want   bool
	}{
		{"a developer's machine", nil, "", false},
		{"CI=true", map[string]string{"CI": "true"}, "", true},
		{"CI=false", map[string]string{"CI": "false"}, "", false},
		{"CI=github", map[string]string{"CI": "github"}, "", true},
		{"JENKINS_URL alone", map[string]string{"JENKINS_URL": "http://ci/"}, "", false},
		{"TF_BUILD alone", map[string]string{"TF_BUILD": "True"}, "", false},
		{"CI=off", map[string]string{"CI": "off"}, "", false},
		{"BUILD_NUMBER is not a CI", map[string]string{"BUILD_NUMBER": "17"}, "", false},
		{"a pull request on CI", map[string]string{"CI": "true", "GITHUB_EVENT_NAME": "pull_request"}, "", false},
		{"remote-write false on CI", map[string]string{"CI": "true"}, "[cache]\nremote-write = false\n", false},
		{"JK_CACHE_REMOTE_WRITE on a developer's machine", map[string]string{"JK_CACHE_REMOTE_WRITE": "1"}, "", true},
		{"remote-write true where only JENKINS_URL is set", map[string]string{"JENKINS_URL": "http://ci/"}, "[cache]\nremote-write = true\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			env := map[string]string{"JK_CACHE_REMOTE": remote}
			for k, v := range c.env {
				env[k] = v
			}
			s, err := ReadRemote(home, func(k string) string { return env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if s.Write != c.want {
				t.Errorf("write %v, want %v", s.Write, c.want)
			}
		})
	}
}
