package pipeline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Outside a repository the change cannot be read from git: the error says what to do in one
// line, not git's usage screen.
func TestChangedFilesOutsideARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	env := append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	_, err := changedFiles(context.Background(), dir, "", env)
	if err == nil {
		t.Fatal("no error outside a repository")
	}
	if msg := err.Error(); strings.Contains(msg, "\n") || !strings.Contains(msg, "--files") {
		t.Errorf("error %q", msg)
	}
}

// When git cannot read the repository, the error says why: no repository when no directory from
// the root up holds .git; git's own reason when one does; and, for a repository an elevated
// terminal made (git refuses it to an unelevated jkd), that cause and its remedy whole.
func TestNotARepositorySaysWhy(t *testing.T) {
	gitErr := errors.New("git rev-parse --git-dir: fatal: detected dubious ownership in repository at 'C:/r'")
	const elevated = `C:\r belongs to BUILTIN\Administrators, as what an elevated terminal makes does, and jkd runs unelevated; make it yours from an elevated terminal: icacls "C:\r" /setowner "PC\ann" /t /c /q`
	for _, tc := range []struct {
		name      string
		repo      bool   // .git above the root
		owner     string // which path elevatedOwner refuses: "top", "git" or none
		want, not []string
	}{
		{name: "no repository", want: []string{"no git repository: name the changed files with --files"}, not: []string{"dubious"}},
		{name: "git's reason", repo: true, want: []string{gitErr.Error(), "name the changed files with --files"}, not: []string{"no git repository", "Administrators"}},
		{name: "made elevated", repo: true, owner: "top", want: []string{gitErr.Error(), elevated, "or name the changed files with --files"}, not: []string{"no git repository"}},
		{name: "git directory made elevated", repo: true, owner: "git", want: []string{elevated}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			top := filepath.Join(t.TempDir(), "r")
			root := filepath.Join(top, "a", "b")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.repo {
				if err := os.Mkdir(filepath.Join(top, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			refused := map[string]string{"top": top, "git": filepath.Join(top, ".git")}[tc.owner]
			was := elevatedOwner
			t.Cleanup(func() { elevatedOwner = was })
			elevatedOwner = func(p string) string {
				if p == refused {
					return elevated
				}
				return ""
			}
			msg := notARepository(root, gitErr).Error()
			for _, w := range tc.want {
				if !strings.Contains(msg, w) {
					t.Errorf("%q lacks %q", msg, w)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(msg, n) {
					t.Errorf("%q has %q", msg, n)
				}
			}
			if strings.Contains(msg, "\n") {
				t.Errorf("%q is more than one line", msg)
			}
		})
	}
}
