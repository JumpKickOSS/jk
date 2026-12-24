package osfile

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// NetworkDrive reports whether p is on a drive letter mapped to a share: asking for a file there
// may wait on its server. It asks the system what the letter is, not the server.
func NetworkDrive(p string) bool {
	v := filepath.VolumeName(p)
	if len(v) != 2 || v[1] != ':' {
		return false
	}
	root, err := windows.UTF16PtrFromString(v + `\`)
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE
}
