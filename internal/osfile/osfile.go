// Package osfile opens files so that, on every platform, an open file can be deleted or renamed
// over: the Unix semantics the rest of jkd assumes. On Unix it is package os. On Windows a file
// opened through package os refuses both while the handle lives, so a spill file, a mapped
// snapshot or a reader's blob would block its own replacement and its directory's removal;
// here every handle shares read, write and delete, and Windows 10 1809+ on NTFS then deletes and
// renames with POSIX semantics (the name goes at once, open handles keep reading).
package osfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Open opens path for reading.
func Open(path string) (*os.File, error) { return OpenFile(path, os.O_RDONLY, 0) }

// Create creates or truncates path for reading and writing.
func Create(path string) (*os.File, error) {
	return OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// Rename is os.Rename, except that on Windows it replaces a destination another handle holds
// open (sharing delete, as every handle from this package does) where os.Rename is refused.
func Rename(src, dst string) error { return rename(src, dst) }

// OpenFile is os.OpenFile with the semantics above.
func OpenFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	return openFile(path, flag, perm)
}

var seq atomic.Uint64

// CreateTemp is os.CreateTemp (a "*" in pattern is replaced by a random string) with the
// semantics above.
func CreateTemp(dir, pattern string) (*os.File, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	if strings.ContainsRune(pattern, filepath.Separator) || strings.ContainsRune(pattern, '/') {
		return nil, &fs.PathError{Op: "createtemp", Path: pattern, Err: errors.New("pattern contains path separator")}
	}
	prefix, suffix, _ := strings.Cut(pattern, "*")
	if !strings.Contains(pattern, "*") {
		suffix = ""
	}
	for try := 0; ; try++ {
		r := uint64(time.Now().UnixNano()) ^ seq.Add(0x9e3779b97f4a7c15) ^ uint64(os.Getpid())<<32
		name := filepath.Join(dir, prefix+strconv.FormatUint(r%1e10, 10)+suffix)
		f, err := OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && try < 10000 {
			continue
		}
		return f, err
	}
}
