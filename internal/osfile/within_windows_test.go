//go:build windows

package osfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Within on Windows-shaped paths: the workspace by its 8.3 short name is the workspace, a
// sibling's short name is not, another drive is outside, and a share, a device or a \\?\ path is
// outside without being opened (opening \\host\share connects to host).
func TestWithinWindowsVolumes(t *testing.T) {
	parent := t.TempDir()
	ws := filepath.Join(parent, "a-long-workspace-name")
	sib := ws + "-sibling"
	for _, d := range []string{filepath.Join(ws, "sub"), sib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vol := filepath.VolumeName(RealPath(ws))
	other := "D:"
	if strings.EqualFold(vol, other) {
		other = "E:"
	}
	type tc struct {
		p    string
		want bool
	}
	cases := []tc{
		{ws, true},
		{strings.ToUpper(ws), true},
		{filepath.Join(ws, "sub"), true},
		{filepath.Join(ws, "sub", "not", "yet"), true},
		{sib, false},
		{vol + `\`, false},
		{other + `\elsewhere`, false},
		{other + strings.TrimPrefix(ws, vol), false}, // the same path on another drive
		{`\\?\` + ws, false},                         // fails closed: not a drive-letter volume
		{`\\.\NUL`, false},
		{`\\.\pipe\jk-within-test`, false},
	}
	if s := shortName(t, ws); strings.Contains(s, "~") {
		cases = append(cases, tc{s, true}, tc{filepath.Join(s, "sub"), true}, tc{shortName(t, sib), false})
	} else {
		t.Logf("no 8.3 short names on this volume: %s", s)
	}
	for _, c := range cases {
		if got := Within(ws, c.p); got != c.want {
			t.Errorf("Within(%s, %s) = %v, want %v", ws, c.p, got, c.want)
		}
	}
	// TEST-NET-1 (RFC 5737) routes nowhere: opening a path there waits for SMB's timeout.
	for _, share := range []string{`\\192.0.2.1\share\ws`, `\\192.0.2.1`, `//192.0.2.1/share/ws`, `\\192.0.2.1\share\..\..\ws`, `\\?\UNC\192.0.2.1\share\ws`, `\??\UNC\192.0.2.1\share\ws`} {
		start := time.Now()
		if Within(ws, share) {
			t.Errorf("%s was taken as inside", share)
		}
		d := time.Since(start)
		t.Logf("%s: outside in %s", share, d)
		if d > 2*time.Second {
			t.Errorf("Within took %s over %s: it tried to open it", d, share)
		}
	}
}
