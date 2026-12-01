package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Manifests in the format of jk 0.60 and earlier (shapes from jk-examples at its upstream pins)
// are recognised as such and refused with one message naming jk migrate, never half-read; a file
// already in this jk's format with one slip keeps the slip's own did-you-mean.
func TestLegacyManifest(t *testing.T) {
	cases := []struct {
		name, src string
		found     []string // nil: not the old format
		at        string
	}{
		{"jk-examples java-workspace root", "# A workspace\n\ngroup   = \"dev.jkexamples\"\nname    = \"links\"\nversion = \"0.1.0\"\njava    = 25\n\n[workspace]\nmodules = [\"api\", \"store\", \"cli\"]\n\n[workspace.dependencies]\njspecify = \"1.0.1\"\n\n[test.suites.slow]\ntags = [\"slow\"]\n\n[format]\nstyle = \"standard\"\n",
			[]string{"`group`", "`java = 25`", "`workspace.modules`", "[workspace.dependencies]"}, "jk.toml:3:1"},
		{"member with an inherited toolchain", "name = \"api\"\njava = { workspace = true }\n\n[dependencies]\njspecify.workspace = true\n",
			[]string{"`java = { workspace = true }`", "[dependencies]"}, "jk.toml:2:1"},
		{"string toolchain", "name = \"a\"\njava = \"25\"\n", []string{"`java = \"25\"`"}, "jk.toml:2:1"},
		{"jvm half of test", "name = \"a\"\n\n[test]\njvm-args = [\"-ea\"]\n\n[test.suites.it]\ntags = [\"it\"]\nclasses = [\"*IT\"]\n",
			[]string{"`test.jvm-args`", "`test.suites.it.classes`"}, "jk.toml:4:1"},
		{"profile javac", "name = \"a\"\n[profiles.strict]\njavac = [\"-Werror\"]\n", []string{"`profiles.strict.javac`"}, "jk.toml:3:1"},
		{"plugin table only", "name = \"a\"\n[application]\nmain = \"a.Main\"\n", []string{"[application]"}, "jk.toml:2:2"},
		{"slip in a current file", "name = \"a\"\ngroup = \"g\"\n[java]\nversion = 25\n", nil, ""},
		{"typo in test", "[test]\nguard-suits = []\n", nil, ""},
		{"no pack key at all", "name = \"a\"\nfrobnicate = 3\n", nil, ""},
		{"boolean toolchain", "name = \"a\"\njava = true\n", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseManifest("jk.toml", []byte(c.src), testClaims(t))
			if err == nil {
				t.Fatal("parsed")
			}
			var le *LegacyManifestError
			if !errors.As(err, &le) {
				if c.found != nil {
					t.Fatalf("not recognised as the old format: %v", err)
				}
				return
			}
			if c.found == nil {
				t.Fatalf("taken for the old format: %v", err)
			}
			if strings.Join(le.Found, " ") != strings.Join(c.found, " ") {
				t.Errorf("found %q, want %q", le.Found, c.found)
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, c.at+": this jk.toml is in the format of jk 0.60 and earlier") || !strings.Contains(msg, "`jk migrate`") || !strings.Contains(msg, "one-way") {
				t.Errorf("message %q", msg)
			}
		})
	}
}

// A current manifest never reaches the scan: it parses.
func TestLegacyScanNotOnCurrent(t *testing.T) {
	src := "name = \"a\"\n\n[java]\nversion = 25\ngroup = \"g\"\n\n[java.dependencies]\ngson = \"2.15.0\"\n\n[test]\nsuites = {}\n"
	if _, err := ParseManifest("jk.toml", []byte(src), testClaims(t)); err != nil {
		t.Fatal(err)
	}
}

// A lock written by jk 0.60 or earlier (a jk-examples lock, cut short) is a *LegacyLockError
// naming its writer and jk migrate; another tool's file is the plain refusal; this jk's lock reads.
func TestLegacyLock(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "legacy", "jk-lock.toml"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = ParseLock("jk-lock.toml", data)
	var le *LegacyLockError
	if !errors.As(err, &le) {
		t.Fatalf("not recognised: %v", err)
	}
	if le.GeneratedBy != "jk 0.53.0" || string(le.Data) != string(data) {
		t.Errorf("writer %q", le.GeneratedBy)
	}
	if msg := err.Error(); !strings.Contains(msg, "written by jk 0.53.0") || !strings.Contains(msg, "`jk migrate`") {
		t.Errorf("message %q", msg)
	}
	dir := t.TempDir()
	f := filepath.Join(dir, LockName)
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if LegacyLock(f) == nil {
		t.Error("LegacyLock did not recognise the file")
	}
	for name, other := range map[string]string{
		"another tool's":          "lockfileVersion = 3\n",
		"generated-by in a table": "[meta]\ngenerated-by = \"jk 0.53.0\"\nversion = 1\n",
		"not jk":                  "version = 1\ngenerated-by = \"cargo 1.80\"\n",
	} {
		_, err := ParseLock("jk-lock.toml", []byte(other))
		if err == nil || errors.As(err, &le) {
			t.Errorf("%s: %v", name, err)
		}
	}
	l := &Lock{Inputs: map[string]string{"java": "sha256:" + strings.Repeat("a", 64)}}
	b, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if LegacyLock(f) != nil {
		t.Error("this jk's lock taken for an old one")
	}
}
