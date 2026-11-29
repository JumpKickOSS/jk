package fstamp

import (
	"io/fs"
	"syscall"
)

func platform(s *Stamp, _ string, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.Ctime = st.Ctim.Sec*1e9 + st.Ctim.Nsec
		s.Dev, s.Ino = uint64(st.Dev), st.Ino
	}
}
