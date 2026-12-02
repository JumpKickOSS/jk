package fstamp

import (
	"io/fs"
	"path/filepath"
	"time"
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

// fileStatBasic is FILE_STAT_BASIC_INFORMATION (GetFileInformationByName, class
// FileStatBasicByNameInfo).
type fileStatBasic struct {
	FileID                int64
	CreationTime          int64
	LastAccessTime        int64
	LastWriteTime         int64
	ChangeTime            int64
	AllocationSize        int64
	EndOfFile             int64
	FileAttributes        uint32
	ReparseTag            uint32
	NumberOfLinks         uint32
	DeviceType            uint32
	DeviceCharacteristics uint32
	_                     uint32
	VolumeSerialNumber    int64
	FileID128             [16]byte
}

const fileStatBasicByNameInfo = 3 // FILE_INFO_BY_NAME_CLASS

// getFileInformationByName (Windows 11 24H2, build 26100, and later) reads a file's attributes,
// times, size, identity and volume by its name, without opening it: one call where the handle
// route takes an open, two queries and a close (measured 5 µs a file against 30–70 µs with
// os.Stat on an NTFS tree of 18,000 files, which made a no-op build's checks 16 times Linux's).
var getFileInformationByName = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetFileInformationByName")

var haveByName = getFileInformationByName.Find() == nil

func byName(path string, sb *fileStatBasic) bool {
	if !haveByName {
		return false
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	r, _, _ := getFileInformationByName.Call(uintptr(unsafe.Pointer(p)), fileStatBasicByNameInfo,
		uintptr(unsafe.Pointer(sb)), unsafe.Sizeof(*sb))
	return r != 0
}

// fromFiletime is 100 ns intervals since 1601 as Unix nanoseconds.
func fromFiletime(t int64) int64 { return (t - 116444736000000000) * 100 }

// statFast is the stamp and a FileInfo from one GetFileInformationByName. A reparse point (a
// link, a junction: os.Stat follows them) or a system without the call takes the ordinary route.
func statFast(path string) (Stamp, fs.FileInfo, bool) {
	var sb fileStatBasic
	if !byName(path, &sb) || sb.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return Stamp{}, nil, false
	}
	dir := sb.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	fi := &byNameInfo{name: filepath.Base(path), size: sb.EndOfFile, mtime: fromFiletime(sb.LastWriteTime), mode: 0o666}
	if sb.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		fi.mode = 0o444
	}
	if dir {
		fi.mode |= fs.ModeDir | 0o111
	}
	s := Stamp{Size: sb.EndOfFile, Mtime: fi.mtime, Dir: dir, Ctime: fromFiletime(sb.ChangeTime),
		Dev: uint64(uint32(sb.VolumeSerialNumber)), Ino: uint64(sb.FileID)}
	if dir {
		s.Size = 0
	}
	return s, fi, true
}

// byNameInfo is the fs.FileInfo statFast gives, with os.Stat's mode on Windows (0666, 0444 when
// read-only, a directory's ModeDir|0777 or 0555).
type byNameInfo struct {
	name  string
	size  int64
	mtime int64
	mode  fs.FileMode
}

func (f *byNameInfo) Name() string       { return f.name }
func (f *byNameInfo) Size() int64        { return f.size }
func (f *byNameInfo) Mode() fs.FileMode  { return f.mode }
func (f *byNameInfo) ModTime() time.Time { return time.Unix(0, f.mtime) }
func (f *byNameInfo) IsDir() bool        { return f.mode.IsDir() }
func (f *byNameInfo) Sys() any           { return nil }

// platform reads the volume serial number and file index (the identity) and ChangeTime: by name
// where the system can (statFast's call), else by opening path for its attributes only (sharing
// everything, so it never blocks a writer). The volume is its low 32 bits either way, as
// GetFileInformationByHandle gives it, so stamps of one file agree whichever route took them. A
// path that cannot be read keeps the size and modification time only. A reparse point takes the
// handle route, which follows it, as os.Stat does.
func platform(s *Stamp, path string, _ fs.FileInfo) {
	var sb fileStatBasic
	if byName(path, &sb) && sb.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		s.Dev = uint64(uint32(sb.VolumeSerialNumber))
		s.Ino = uint64(sb.FileID)
		s.Ctime = fromFiletime(sb.ChangeTime)
		return
	}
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
		s.Ctime = fromFiletime(basic.ChangeTime)
	}
}
