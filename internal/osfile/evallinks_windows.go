package osfile

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// volumeNameDOS is FILE_NAME_NORMALIZED | VOLUME_NAME_DOS (both 0), which x/sys does not declare.
const volumeNameDOS = 0

// evalLinks is p with every link resolved, junctions too: filepath.EvalSymlinks no longer follows
// mount points (junctions) since Go 1.23, so a junction inside a root that leads out of it was
// taken as inside, and one into a directory the user allows was refused. The system resolves the
// whole path: p opened (which follows every reparse point on the way), its final path read back.
// It fails when p does not exist.
func evalLinks(p string) (string, error) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(u, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: p, Err: err}
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameDOS)
		if err != nil {
			return "", &os.PathError{Op: "GetFinalPathNameByHandle", Path: p, Err: err}
		}
		if int(n) < len(buf) {
			s := windows.UTF16ToString(buf[:n])
			if strings.HasPrefix(s, `\\?\UNC\`) {
				s = `\\` + s[len(`\\?\UNC\`):]
			} else {
				s = strings.TrimPrefix(s, `\\?\`)
			}
			return filepath.Clean(s), nil
		}
		buf = make([]uint16, n)
	}
}
