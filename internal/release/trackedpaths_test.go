package release

import (
	"bytes"
	"os/exec"
	"path"
	"strings"
	"testing"
)

// Windows, without core.longpaths, creates no file whose full path exceeds 259 characters
// (MAX_PATH less the terminating NUL) and no directory past 247 (CreateDirectory keeps room for
// an 8.3 name): git's checkout fails with "Filename too long", as CI's Windows jobs did when the
// shipped giter8 templates, whose conditional directory names are long, came in under
// src/main/resources. The tracked paths keep within those limits less checkoutPrefix, the
// characters a checkout's own directory may add: GitHub's runners check out to D:\a\jk\jk\ (11),
// a developer to C:\Users\<name>\src\jk\ or the like.
const (
	windowsMaxFile = 259
	windowsMaxDir  = 247
	checkoutPrefix = 26
)

func TestTrackedPathsFitWindows(t *testing.T) {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not a git checkout (a source archive, or no git): %v", err)
	}
	ls := exec.Command("git", "ls-files", "-z")
	ls.Dir = strings.TrimSpace(string(top))
	out, err := ls.Output()
	if err != nil {
		t.Fatal(err)
	}
	longestFile, longestDir := "", ""
	for _, rel := range bytes.Split(out, []byte{0}) {
		if len(rel) == 0 {
			continue
		}
		p := string(rel)
		if len(p) > len(longestFile) {
			longestFile = p
		}
		if d := path.Dir(p); len(d) > len(longestDir) {
			longestDir = d
		}
		if len(p) > windowsMaxFile-checkoutPrefix {
			t.Errorf("tracked path of %d characters, over %d (Windows' %d less %d for the checkout's own directory): %s",
				len(p), windowsMaxFile-checkoutPrefix, windowsMaxFile, checkoutPrefix, p)
		}
		if d := path.Dir(p); len(d) > windowsMaxDir-checkoutPrefix {
			t.Errorf("tracked directory of %d characters, over %d (Windows' %d less %d for the checkout's own directory): %s",
				len(d), windowsMaxDir-checkoutPrefix, windowsMaxDir, checkoutPrefix, d)
		}
	}
	if longestFile == "" {
		t.Skip("git lists no tracked files here")
	}
	t.Logf("longest tracked path %d characters (%s), longest directory %d", len(longestFile), longestFile, len(longestDir))
}
