package httpapi

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// On Windows a short (8.3) spelling of the workspace is the workspace, and the short spelling of a
// sibling is not: the check compares the real paths (GetFinalPathNameByHandle), not the text.
func TestConfinedShortNames(t *testing.T) {
	parent := t.TempDir()
	ws := filepath.Join(parent, "a-long-workspace-name")
	sib := filepath.Join(parent, "a-long-workspace-name-sibling")
	for _, d := range []string{ws, sib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	short := func(p string) string {
		u, _ := windows.UTF16PtrFromString(p)
		buf := make([]uint16, windows.MAX_PATH)
		n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return ""
		}
		return windows.UTF16ToString(buf[:n])
	}
	sws, ssib := short(ws), short(sib)
	if sws == "" || ssib == "" || strings.EqualFold(sws, ws) {
		t.Skip("no 8.3 names on this volume")
	}
	_, ts, _ := testServer(t, func(o *Options) { o.Confine = confineTo(ws) })
	if resp := req(t, ts, "GET", "/api/project?dir="+url.QueryEscape(sws), "", nil); resp.StatusCode != 200 {
		t.Errorf("the workspace by its short name %s: %d %s", sws, resp.StatusCode, readAll(t, resp))
	}
	if resp := req(t, ts, "GET", "/api/project?dir="+url.QueryEscape(ssib), "", nil); resp.StatusCode != 403 {
		t.Errorf("the sibling by its short name %s: %d %s", ssib, resp.StatusCode, readAll(t, resp))
	}
}
