package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/release"
)

func TestReleasePacks(t *testing.T) {
	// PacksBeside answers with links resolved, and the temporary directory is under one on macOS
	// (/var is /private/var).
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libexec := filepath.Join(root, "libexec")
	for _, d := range []string{"libexec/bin", "libexec/packs/java", "prefix/bin", "home/packs", "nopacks/bin"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	jkd := filepath.Join(libexec, "bin", "jkd")
	_ = os.WriteFile(jkd, nil, 0o755)
	if got := release.PacksBeside(jkd); got != filepath.Join(libexec, "packs") {
		t.Errorf("releasePacks = %q", got)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "prefix", "bin", "jkd")
		if err := os.Symlink(jkd, link); err != nil {
			t.Fatal(err)
		}
		if got, want := release.PacksBeside(link), filepath.Join(libexec, "packs"); got != want {
			t.Errorf("through a symlink: %q, want %q", got, want)
		}
	}
	if got := release.PacksBeside(filepath.Join(root, "nopacks", "bin", "jkd")); got != "" {
		t.Errorf("no packs: %q", got)
	}
	if got := release.PacksBeside(filepath.Join(root, "jkd")); got != "" {
		t.Errorf("not in a bin: %q", got)
	}
	home := filepath.Join(root, "home", "packs")
	rel := filepath.Join(libexec, "packs")
	for _, c := range []struct {
		dirs []string
		rel  string
		want []string
	}{
		{[]string{"/dev/packs", home}, rel, []string{"/dev/packs", rel, home}},
		{[]string{home}, "", []string{home}},
		{[]string{home}, home, []string{home}}, // install.sh: the release's packs are the home's
		{[]string{"/x"}, rel, []string{"/x", rel}},
	} {
		if got := insertReleasePacks(c.dirs, home, c.rel); !slices.Equal(got, c.want) {
			t.Errorf("insertReleasePacks(%v, %q) = %v, want %v", c.dirs, c.rel, got, c.want)
		}
	}
}
