//go:build windows

package osfile

import (
	"errors"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openFile is syscall.Open's translation of the flags, with FILE_SHARE_DELETE added.
func openFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(fixLong(path))
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	var access uint32
	switch flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR) {
	case os.O_RDONLY:
		access = windows.GENERIC_READ
	case os.O_WRONLY:
		access = windows.GENERIC_WRITE
	case os.O_RDWR:
		access = windows.GENERIC_READ | windows.GENERIC_WRITE
	}
	if flag&os.O_CREATE != 0 {
		access |= windows.GENERIC_WRITE
	}
	if flag&os.O_APPEND != 0 {
		access &^= windows.GENERIC_WRITE
		access |= windows.FILE_APPEND_DATA | windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA |
			windows.STANDARD_RIGHTS_WRITE | windows.SYNCHRONIZE
	}
	var create uint32
	switch {
	case flag&(os.O_CREATE|os.O_EXCL) == os.O_CREATE|os.O_EXCL:
		create = windows.CREATE_NEW
	case flag&(os.O_CREATE|os.O_TRUNC) == os.O_CREATE|os.O_TRUNC:
		create = windows.CREATE_ALWAYS
	case flag&os.O_CREATE == os.O_CREATE:
		create = windows.OPEN_ALWAYS
	case flag&os.O_TRUNC == os.O_TRUNC:
		create = windows.TRUNCATE_EXISTING
	default:
		create = windows.OPEN_EXISTING
	}
	attrs := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if flag&os.O_CREATE != 0 && perm&0o200 == 0 {
		attrs = windows.FILE_ATTRIBUTE_READONLY
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	h, err := windows.CreateFile(name, access, share, nil, create, attrs, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// fixLong gives an absolute path past MAX_PATH the \\?\ prefix CreateFile needs for it.
func fixLong(path string) string {
	if len(path) < 248 || len(path) < 2 || path[1] != ':' {
		return path
	}
	return `\\?\` + path
}

const (
	fileRenameInfoEx              = 22  // FILE_INFO_BY_HANDLE_CLASS FileRenameInfoEx
	fileRenameFlagReplaceIfExists = 0x1 // FILE_RENAME_FLAG_REPLACE_IF_EXISTS
	fileRenameFlagPOSIXSemantics  = 0x2 // FILE_RENAME_FLAG_POSIX_SEMANTICS
)

// rename renames with POSIX semantics (FileRenameInfoEx): the destination's name moves to src's
// file at once even while handles to the old file are open, as on Unix. MoveFileEx, which
// os.Rename uses, refuses that. Where the POSIX rename is refused, os.Rename is tried.
func rename(src, dst string) error {
	err := posixRename(src, dst)
	if err == nil {
		return nil
	}
	// Refused (a handle opened without sharing delete holds dst, or the file system has no POSIX
	// rename): MoveFileEx, as os.Rename, which a caller's retry may get through.
	if merr := os.Rename(src, dst); merr == nil {
		return nil
	} else if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		return merr
	}
	return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
}

func posixRename(src, dst string) error {
	from, err := windows.UTF16PtrFromString(fixLong(src))
	if err != nil {
		return err
	}
	to, err := windows.UTF16FromString(fixLong(dst))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(from, windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	// FILE_RENAME_INFO: a DWORD of flags (the union with ReplaceIfExists), a HANDLE RootDirectory
	// at its natural alignment, a DWORD FileNameLength in bytes, then the name.
	type renameInfo struct {
		Flags          uint32
		RootDirectory  windows.Handle
		FileNameLength uint32
	}
	head := int(unsafe.Offsetof(renameInfo{}.FileNameLength)) + 4
	buf := make([]uint64, (head+len(to)*2+7)/8+1) // 8-byte aligned
	info := (*renameInfo)(unsafe.Pointer(&buf[0]))
	info.Flags = fileRenameFlagReplaceIfExists | fileRenameFlagPOSIXSemantics
	info.FileNameLength = uint32((len(to) - 1) * 2)
	name := unsafe.Slice((*uint16)(unsafe.Add(unsafe.Pointer(&buf[0]), head)), len(to))
	copy(name, to)
	return windows.SetFileInformationByHandle(h, fileRenameInfoEx, (*byte)(unsafe.Pointer(&buf[0])), uint32(len(buf)*8))
}
