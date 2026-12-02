// Package fstamp is the one stat stamp every cache of file facts in jkd is checked against: a
// file's size, modification time, change time and identity (device and inode, or volume and file
// index on Windows), as Git's index stamps a file.
//
// Size and modification time alone are not enough: cp -p, rsync -a, tar, unzip and editors that
// preserve timestamps write new content under the old mtime, and same-size edits are common
// (return 1 → return 2). The change time cannot be set from user space and moves on every write,
// rename and chmod; the identity moves when a file is replaced by a rename. Where a platform does
// not give one of them it is zero, and the stamp is as strong as what remains.
package fstamp

import (
	"encoding/binary"
	"io/fs"
	"os"
	"time"
)

// Stamp is a file's (or directory's) stat at one moment. Equal stamps mean the file was not
// written in between, except within the racy window of the stamp's own times (Racy).
type Stamp struct {
	Size  int64
	Mtime int64 // modification time, UnixNano
	Ctime int64 // status change time, UnixNano (ChangeTime on Windows)
	Dev   uint64
	Ino   uint64
	Dir   bool
}

// Of is the stamp of path, whose stat (os.Stat or a DirEntry's Info) is fi. On Windows path is
// opened for its attributes, since a FileInfo carries neither the change time nor the file index.
func Of(path string, fi fs.FileInfo) Stamp {
	s := Stamp{Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Dir: fi.IsDir()}
	if s.Dir {
		s.Size = 0 // a directory's size says nothing portable
	}
	platform(&s, path, fi)
	return s
}

// Stat stats path (following links) and stamps it.
func Stat(path string) (Stamp, fs.FileInfo, error) {
	if s, fi, ok := statFast(path); ok {
		return s, fi, nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return Stamp{}, nil, err
	}
	return Of(path, fi), fi, nil
}

// Changed is the later of the stamp's modification and change times: the last moment the file
// is known to have been written.
func (s Stamp) Changed() time.Time { return time.Unix(0, max(s.Mtime, s.Ctime)) }

// Racy reports whether a stamp taken at taken is too close to the file's last write to vouch
// for content read then: a write in the same clock tick can leave every field unchanged (Git's
// racy-clean rule). A racy stamp may be compared but what was read under it is not remembered.
func (s Stamp) Racy(taken time.Time, window time.Duration) bool {
	return taken.Sub(s.Changed()) <= window
}

// Append appends the stamp's fields to b in a fixed binary form, for hashing many stamps.
func (s Stamp) Append(b []byte) []byte {
	b = binary.LittleEndian.AppendUint64(b, uint64(s.Size))
	b = binary.LittleEndian.AppendUint64(b, uint64(s.Mtime))
	b = binary.LittleEndian.AppendUint64(b, uint64(s.Ctime))
	b = binary.LittleEndian.AppendUint64(b, s.Dev)
	b = binary.LittleEndian.AppendUint64(b, s.Ino)
	if s.Dir {
		return append(b, 'd')
	}
	return append(b, 'f')
}

// DefaultRacyWindow is the racy window callers use: two seconds covers the coarsest common
// timestamp granularity (FAT's two seconds; HFS+ and some network filesystems one).
const DefaultRacyWindow = 2 * time.Second

// Fold is the stamp folded to one non-zero 64-bit number (FNV-1a of Append), for a record that
// keeps one integer per file: equal stamps fold equal, and a moved stamp folds differently but for
// a 2⁻⁶⁴ chance.
func (s Stamp) Fold() int64 {
	var buf [41]byte
	h := uint64(14695981039346656037)
	for _, c := range s.Append(buf[:0]) {
		h ^= uint64(c)
		h *= 1099511628211
	}
	if h == 0 {
		h = 1
	}
	return int64(h)
}
