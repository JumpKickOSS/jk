//go:build unix

package osfile

import (
	"io/fs"
	"syscall"
)

func hardLinkID(fi fs.FileInfo) (LinkID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink < 2 {
		return LinkID{}, false
	}
	return LinkID{Dev: uint64(st.Dev), Ino: uint64(st.Ino)}, true // their types differ between systems
}

func diskBytes(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512 // st_blocks counts 512-byte units on every unix
	}
	return fi.Size()
}
