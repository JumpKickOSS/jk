package graph

import (
	"bytes"
	"os"
	"strconv"
	"sync"
)

var pageSize = int64(os.Getpagesize())

// residentReadable reports whether fileResident reads anything here.
func residentReadable() bool { _, ok := fileResident(); return ok }

// statm is /proc/self/statm, opened once: reading it again from its start (pread) costs a
// fifth of opening it each time.
var statm struct {
	once sync.Once
	f    *os.File
}

// fileResident is the process's file-backed (and shared) resident bytes: /proc/self/statm's
// third field, pages.
func fileResident() (int64, bool) {
	statm.once.Do(func() { statm.f, _ = os.Open("/proc/self/statm") })
	if statm.f == nil {
		return 0, false
	}
	var buf [128]byte
	n, _ := statm.f.ReadAt(buf[:], 0)
	fs := bytes.Fields(buf[:n])
	if len(fs) < 3 {
		return 0, false
	}
	v, err := strconv.ParseInt(string(fs[2]), 10, 64)
	if err != nil {
		return 0, false
	}
	return v * pageSize, true
}
