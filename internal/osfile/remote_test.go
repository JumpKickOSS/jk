package osfile

import (
	"runtime"
	"testing"
)

// The rule for Windows paths on a share, a device or in the \\?\ and \??\ namespaces, parsed the
// same on every system (the table runs everywhere; RemoteVolume applies it on Windows only).
func TestWindowsRemoteVolume(t *testing.T) {
	for _, tc := range []struct{ p, want string }{
		// Drives, rooted and relative paths: not remote (a mapped drive letter is a drive).
		{`C:\w\ws`, ""},
		{`c:/w/ws`, ""},
		{`Z:\on-a-mapped-share`, ""},
		{`C:ws`, ""},
		{`\`, ""},
		{`\w\ws`, ""},
		{`..\ws`, ""},
		{`/home/w`, ""},
		{``, ""},
		// Shares, however spelled: keyed \\host\share.
		{`\\192.0.2.1\share\ws`, `\\192.0.2.1\share`},
		{`\\192.0.2.1\share`, `\\192.0.2.1\share`},
		{`\\192.0.2.1\share\..\..\other`, `\\192.0.2.1\share`},
		{`\\192.0.2.1`, `\\192.0.2.1`},
		{`\\`, `\\`},
		{`//192.0.2.1/share/ws`, `\\192.0.2.1\share`},
		{`\/192.0.2.1\share`, `\\192.0.2.1\share`},
		{`  \\host\share\x  `, `\\host\share`},
		{`\\?\UNC\192.0.2.1\share\ws`, `\\192.0.2.1\share`},
		{`\\?\unc\host\share`, `\\host\share`},
		{`\\.\UNC\host\share\x`, `\\host\share`},
		{`\??\UNC\host\share\x`, `\\host\share`},
		{`\\?\UNC\host`, `\\host`},
		// Devices and the namespaces: remote (refused unless allowed), never a drive.
		{`\\.\NUL`, `\\.\NUL`},
		{`\\.\COM1`, `\\.\COM1`},
		{`\\.\pipe\jk-x`, `\\.\pipe`},
		{`\\?\C:\w\ws`, `\\?\C:`},
		{`\??\C:\w\ws`, `\\?\C:`},
		{`\\?\Volume{0b1c2d3e-0000-0000-0000-000000000000}\w`, `\\?\Volume{0b1c2d3e-0000-0000-0000-000000000000}`},
		{`\\?\GLOBALROOT\Device\Mup\host\share`, `\\?\GLOBALROOT`},
	} {
		if got := windowsRemoteVolume(tc.p); got != tc.want {
			t.Errorf("windowsRemoteVolume(%q) = %q, want %q", tc.p, got, tc.want)
		}
	}
}

func TestSameRemoteVolume(t *testing.T) {
	if runtime.GOOS != "windows" {
		// Elsewhere \\host\share is a relative name like any other: nothing is remote.
		if RemoteVolume(`\\192.0.2.1\share`) != "" || !SameRemoteVolume(`\\192.0.2.1\share\ws`) {
			t.Error("a Windows share spelling is remote off Windows")
		}
		return
	}
	for _, tc := range []struct {
		p     string
		roots []string
		want  bool
	}{
		{`C:\w`, nil, true},
		{`\\192.0.2.1\share\ws`, nil, false},
		{`\\192.0.2.1\share\ws`, []string{`C:\w`}, false},
		{`\\192.0.2.1\share\ws`, []string{`\\192.0.2.1\other`}, false},
		{`\\192.0.2.1\share\ws`, []string{`C:\w`, `\\192.0.2.1\SHARE\team`}, true},
		{`\\?\UNC\192.0.2.1\share\ws`, []string{`\\192.0.2.1\share`}, true},
		{`\\.\pipe\x`, []string{`\\192.0.2.1\share`}, false},
	} {
		if got := SameRemoteVolume(tc.p, tc.roots...); got != tc.want {
			t.Errorf("SameRemoteVolume(%s, %v) = %v, want %v", tc.p, tc.roots, got, tc.want)
		}
	}
}
