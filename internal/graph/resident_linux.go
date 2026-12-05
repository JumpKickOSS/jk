package graph

import (
	"bytes"
	"os"
	"strconv"
)

var pageSize = int64(os.Getpagesize())

// residentReadable reports whether fileResident reads anything here.
func residentReadable() bool { _, ok := fileResident(); return ok }

// fileResident is the process's file-backed (and shared) resident bytes: /proc/self/statm's
// third field, pages.
func fileResident() (int64, bool) {
	var buf [128]byte
	f, err := os.Open("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	n, _ := f.Read(buf[:])
	f.Close()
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
