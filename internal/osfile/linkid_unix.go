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
