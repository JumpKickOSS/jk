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
