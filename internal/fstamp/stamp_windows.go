package fstamp

import (
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileBasicInfo is FILE_BASIC_INFO (GetFileInformationByHandleEx, class FileBasicInfo).
type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

// platform opens path for its attributes only (sharing everything, so it never blocks a writer)
// and reads the volume serial number and file index (the identity) and ChangeTime. A path that
// cannot be opened keeps the size and modification time only.
func platform(s *Stamp, path string, _ fs.FileInfo) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var bi windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &bi) == nil {
		s.Dev = uint64(bi.VolumeSerialNumber)
		s.Ino = uint64(bi.FileIndexHigh)<<32 | uint64(bi.FileIndexLow)
	}
	var basic fileBasicInfo
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) == nil {
		// 100 ns intervals since 1601 → Unix nanoseconds.
		s.Ctime = (basic.ChangeTime - 116444736000000000) * 100
	}
}
