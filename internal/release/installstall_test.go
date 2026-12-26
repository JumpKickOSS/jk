package release

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestInstallShGivesUpOnAStalledServer: a server that takes the request and never answers ends
// install.sh with an error; it does not hang it.
func TestInstallShGivesUpOnAStalledServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for Linux and macOS")
	}
	for _, tool := range []string{"sh", "ssh-keygen", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	over := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-over:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(over)
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", filepath.Join("..", "..", "install.sh"))
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "JK_HOME=" + filepath.Join(home, "jk"), "TMPDIR=" + t.TempDir(),
		"JK_RELEASES_URL=" + srv.URL, "JK_INSTALL_STALL=1"}
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil {
		t.Fatalf("install.sh: %v (given a minute: %v)\n%s", err, ctx.Err(), out)
	}
	if !strings.Contains(string(out), srv.URL) {
		t.Errorf("the error does not name the server:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, "jk", "bin")); err == nil {
		t.Error("something was installed")
	}
}
