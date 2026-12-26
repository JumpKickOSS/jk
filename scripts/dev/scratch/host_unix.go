//go:build unix

package main

import (
	"io/fs"
	"os"
	"syscall"
	"time"
)

// refusedAsOpen: an open file refuses no rename here; openPaths finds it.
func refusedAsOpen(error) bool { return false }

func ours(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// lastUse is the newest of a file's times: written, changed (a copy that kept the old times), and,
// with read, read.
func lastUse(fi fs.FileInfo, read bool) time.Time {
	t := fi.ModTime()
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		a, c := statTimes(st)
		if c.After(t) {
			t = c
		}
		if read && a.After(t) {
			t = a
		}
	}
	return t
}
