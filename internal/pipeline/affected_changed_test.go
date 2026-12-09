package pipeline

import (
	"context"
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
