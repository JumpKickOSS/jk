package osfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// volumeNameDOS is FILE_NAME_NORMALIZED | VOLUME_NAME_DOS (both 0), which x/sys does not declare.
const volumeNameDOS = 0

// EvalLinks is p with every link resolved, junctions too: filepath.EvalSymlinks no longer follows
// mount points (junctions) since Go 1.23, so a junction inside a root that leads out of it was
// taken as inside, and one into a directory the user allows was refused. The system resolves the
// whole path: p opened (which follows every reparse point on the way), its final path read back.
// It fails when p does not exist. A volume with no DOS name to give (a drive the mount manager does
// not know, one with neither a letter nor a folder) has p resolved name by name instead
// (evalByName), which fails at a junction; that failure is never os.ErrNotExist, since p was opened.
// Its volume GUID path would resolve junctions too, but is a \\?\ path, which the rest of jk takes
// for another machine's ([RemoteVolume]).
func EvalLinks(p string) (string, error) {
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
			r, werr := evalByName(p)
			if werr != nil {
				return "", fmt.Errorf("GetFinalPathNameByHandle %s: %v; %v", p, err, werr)
			}
			return r, nil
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

// evalByName is p with its symbolic links resolved by filepath.EvalSymlinks, and an error where a
// junction is on the way. EvalSymlinks itself refuses one only before the last element: a junction
// that is the last it returns unresolved, with no error. The error is never os.ErrNotExist, as which
// EvalSymlinks gives a junction on the way: p is there, its caller opened it.
func evalByName(p string) (string, error) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("resolving %s name by name: %v", p, err)
	}
	fi, err := os.Lstat(r)
	if err != nil {
		return "", err
	}
	if isLink(fi) {
		return "", fmt.Errorf("%s is a link that cannot be resolved on this volume", r)
	}
	return r, nil
}
