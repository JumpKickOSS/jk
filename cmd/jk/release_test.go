package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The version arithmetic and tag template of the Java engine's ReleaseVersionTest, and its
// CiPublishScan: a pipeline that runs jk publish counts, one that only tests or mentions it in a
// comment does not.
func TestNextVersion(t *testing.T) {
	for _, c := range []struct{ in, seg, want, err string }{
		{"1.4.7", "patch", "1.4.8", ""},
		{"1.4.7", "minor", "1.5.0", ""},
		{"1.4.7", "major", "2.0.0", ""},
		{"1.4.7-SNAPSHOT", "patch", "", "is a snapshot; write `1.4.7`"},
		{"1.4.7-rc1", "patch", "", "MAJOR.MINOR.PATCH"},
		{"1.4", "patch", "", "MAJOR.MINOR.PATCH"},
	} {
		got, err := nextVersion(c.in, c.seg)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s %s: %v, want %q", c.in, c.seg, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s %s: %q %v, want %q", c.in, c.seg, got, err, c.want)
		}
	}
	if got := releaseTag("", "1.4.7"); got != "v1.4.7" {
		t.Errorf("default tag %q", got)
	}
	if got := releaseTag("widget-{version}", "1.4.7"); got != "widget-1.4.7" {
		t.Errorf("template tag %q", got)
	}
}

func TestCIRunsPublish(t *testing.T) {
	for _, c := range []struct {
		file, body string
		want       bool
	}{
		{".github/workflows/p.yml", "jobs:\n  p:\n    steps:\n      - run: jk publish\n", true},
		{".github/workflows/p.yml", "      - run: jk -S publish -R central\n", true},
		{".gitlab-ci.yml", "test:\n  script: jk test\n", false},
		{".gitlab-ci.yml", "# jk publish later\n", false},
		{"Jenkinsfile", "sh 'jk publish'\n", true},
		{"README.md", "run jk publish\n", false},
	} {
		root := t.TempDir()
		p := filepath.Join(root, filepath.FromSlash(c.file))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := ciRunsPublish(root); got != c.want {
			t.Errorf("%s %q: %v, want %v", c.file, c.body, got, c.want)
		}
	}
}

func TestReadRelease(t *testing.T) {
	s, err := readRelease("name = \"w\"\nversion = \"1.0.0\"\n\n[release]\ntag = \"w-{version}\"\npublish = \"local\"\nfiles = [{ path = \"FLOOR.txt\", pattern = 'floor=\"([^\"]+)\"' }]\n")
	if err != nil {
		t.Fatal(err)
	}
	if s.Tag != "w-{version}" || s.Publish != "local" || len(s.Files) != 1 || s.Files[0].Path != "FLOOR.txt" {
		t.Errorf("%+v", s)
	}
}

func TestPackageManaged(t *testing.T) {
	// packageManaged answers with links resolved, and the temporary directory is under one on
	// macOS (/var is /private/var).
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"home/bin", "home/packs", "home/versions/1.0.0/bin", "home/versions/1.0.0/packs", "cellar/libexec/bin", "cellar/libexec/packs", "dev/bin"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(root, "home")
	for exe, want := range map[string]string{
		filepath.Join(home, "bin", "jk"):                      "",
		filepath.Join(home, "versions", "1.0.0", "bin", "jk"): "",
		filepath.Join(root, "cellar", "libexec", "bin", "jk"): filepath.Join(root, "cellar", "libexec"),
		filepath.Join(root, "dev", "bin", "jk"):               "", // a development build: no packs beside it
	} {
		if got := packageManaged(exe, home); got != want {
			t.Errorf("packageManaged(%s) = %q, want %q", exe, got, want)
		}
	}
}
