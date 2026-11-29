package javatest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssembled(t *testing.T) {
	for _, c := range []struct {
		name    string
		parts   []string
		ok      bool
		problem string
	}{
		{"nothing", nil, false, ""},
		{"all", []string{"lib/jk-pack-host.jar", "describe.json", "plugins/", "bin/"}, true, ""},
		// What a worktree that copied only lib and describe.json had (wave D, branch surface).
		{"no plugins", []string{"lib/jk-pack-host.jar", "describe.json", "bin/"}, false, "no plugins"},
		{"lib and describe only", []string{"lib/jk-pack-host.jar", "describe.json"}, false, "no plugins, bin"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, p := range c.parts {
				f := filepath.Join(dir, filepath.FromSlash(p))
				if strings.HasSuffix(p, "/") {
					if err := os.MkdirAll(f, 0o755); err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ok, problem := Assembled(dir)
			if ok != c.ok || (c.problem == "") != (problem == "") || !strings.Contains(problem, c.problem) {
				t.Errorf("Assembled = %v, %q; want %v, %q", ok, problem, c.ok, c.problem)
			}
		})
	}
}
