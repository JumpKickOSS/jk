//go:build darwin || freebsd || netbsd || dragonfly

package fstamp

import (
	"io/fs"
	"syscall"
)

func platform(s *Stamp, _ string, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.Ctime = int64(st.Ctimespec.Sec)*1e9 + int64(st.Ctimespec.Nsec)
		s.Dev, s.Ino = uint64(st.Dev), uint64(st.Ino)
	}
}
