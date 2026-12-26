//go:build unix

package graph

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// mapFile maps the file at path read-only: its pages are the page cache's, shared with every
// process reading the file, and count against no heap. release unmaps it.
func mapFile(path string) (data []byte, release func(), err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.Size() == 0 || int64(int(info.Size())) != info.Size() {
		data, err := os.ReadFile(path)
		return data, nil, err
	}
	data, err = unix.Mmap(int(f.Fd()), 0, int(info.Size()), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return nil, nil, err
	}
	return data, track(data, func() { _ = unix.Munmap(data) }), nil
}

// dropResident tells the kernel the mapped pages of data are not needed now: they leave this
// process's resident set (they stay in the page cache) and fault back in when read. data may start
// inside its mapping (a delta's segment, past the header): the kernel takes whole pages, so the
// first one is let go too. data must be mapped, never the heap's.
func dropResident(data []byte) {
	if len(data) == 0 {
		return
	}
	first := unsafe.Pointer(&data[0])
	in := int(uintptr(first) & uintptr(os.Getpagesize()-1))
	_ = unix.Madvise(unsafe.Slice((*byte)(unsafe.Add(first, -in)), len(data)+in), unix.MADV_DONTNEED)
}
