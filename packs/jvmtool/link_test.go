package jvmtool

import (
	"path/filepath"
	"runtime"
	"testing"

	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/protocol"
)

// A tool on PATH through a link to its install (Scoop's apps\gradle\current is a junction) is
// named by the install's real directory.
func TestAnInstallOnPathThroughALink(t *testing.T) {
	base := realDir(t)
	want := install(t, gradle, filepath.Join(base, "9.1.0"), "9.1.0")
	osfiletest.DirLink(t, want, filepath.Join(base, "current"))
	plat := protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	homes := gradle.Homes(map[string]string{"PATH": filepath.Join(base, "current", "bin")}, plat)
	if len(homes) == 0 || homes[0] != want {
		t.Errorf("homes %q, want %q first", homes, want)
	}
}
