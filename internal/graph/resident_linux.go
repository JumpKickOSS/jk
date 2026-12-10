package graph

import (
	"bytes"
	"encoding/binary"
	"os"
	"strconv"
	"sync"
	"unsafe"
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

// pagemap is /proc/self/pagemap, opened once: eight bytes a virtual page, bit 63 set while the
// page is in this process's resident set (readable without privilege; the frame numbers are not).
var pagemap struct {
	once sync.Once
	f    *os.File
}

// residentBytes is how many bytes of the mapping data are in this process's resident set now.
func residentBytes(data []byte) int64 {
	if len(data) == 0 {
		return 0
	}
	pagemap.once.Do(func() { pagemap.f, _ = os.Open("/proc/self/pagemap") })
	if pagemap.f == nil {
		return 0
	}
	start := uintptr(unsafe.Pointer(&data[0])) / uintptr(pageSize)
	end := (uintptr(unsafe.Pointer(&data[0])) + uintptr(len(data)) + uintptr(pageSize) - 1) / uintptr(pageSize)
	var buf [8 << 10]byte
	var n int64
	for p := start; p < end; {
		k := min(int(end-p), len(buf)/8)
		got, err := pagemap.f.ReadAt(buf[:k*8], int64(p)*8)
		for i := 0; i+8 <= got; i += 8 {
			if binary.LittleEndian.Uint64(buf[i:])&(1<<63) != 0 {
				n++
			}
		}
		if err != nil || got < k*8 {
			break
		}
		p += uintptr(k)
	}
	return n * pageSize
}
