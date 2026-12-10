package osfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// readJunction is the target of the junction at p, when p is one: os.Readlink reads the
// junction's reparse data (and only a symbolic link's or a junction's), and p was not a symbolic
// link.
func readJunction(p string) (string, bool) {
	t, err := os.Readlink(p)
	if err != nil {
		return "", false
	}
	return t, true
}

// makeJunction writes a mount point reparse point (IO_REPARSE_TAG_MOUNT_POINT) onto a new empty
// directory at link: the substitute name is target in NT form (\??\C:\...), the print name target
// itself, as mklink /J writes them.
func makeJunction(target, link string) error {
	if !filepath.IsAbs(target) {
		return fmt.Errorf("junction %s: target %s is not absolute", link, target)
	}
	target = filepath.Clean(target)
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	if err := setMountPoint(link, target); err != nil {
		_ = os.Remove(link)
		return &os.LinkError{Op: "junction", Old: target, New: link, Err: err}
	}
	return nil
}

func setMountPoint(link, target string) error {
	sub := utf16.Encode([]rune(`\??\` + target))
	print := utf16.Encode([]rune(target))
	// The path buffer: the substitute name, a NUL, the print name, a NUL; lengths in bytes
	// without the NULs.
	path := make([]byte, 0, 2*(len(sub)+len(print)+2))
	for _, s := range [][]uint16{sub, print} {
		for _, c := range s {
			path = binary.LittleEndian.AppendUint16(path, c)
		}
		path = binary.LittleEndian.AppendUint16(path, 0)
	}
	if len(path)+8 > 0xffff {
		return errors.New("target too long for a junction")
	}
	buf := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(8+len(path)))  // ReparseDataLength
	buf = binary.LittleEndian.AppendUint16(buf, 0)                    // Reserved
	buf = binary.LittleEndian.AppendUint16(buf, 0)                    // SubstituteNameOffset
	buf = binary.LittleEndian.AppendUint16(buf, uint16(2*len(sub)))   // SubstituteNameLength
	buf = binary.LittleEndian.AppendUint16(buf, uint16(2*len(sub)+2)) // PrintNameOffset
	buf = binary.LittleEndian.AppendUint16(buf, uint16(2*len(print))) // PrintNameLength
	buf = append(buf, path...)
	u, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(u, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var n uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil)
}
