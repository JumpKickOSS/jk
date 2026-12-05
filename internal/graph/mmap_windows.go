//go:build windows

package graph

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

// mapFile maps the file at path read-only, as on Unix: the pages are the file cache's and count
// against no heap. The file is opened sharing delete (osfile), so the snapshot can still be
// replaced by a rename and swept while mapped (Windows 10 1809+ on NTFS; measured on Windows 11
// 26300). release unmaps it.
func mapFile(path string) (data []byte, release func(), err error) {
	f, err := osfile.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	size := info.Size()
	if size == 0 || int64(int(size)) != size {
		data, err := os.ReadFile(path)
		return data, nil, err
	}
	m, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY,
		uint32(uint64(size)>>32), uint32(size), nil)
	if err != nil {
		return nil, nil, &os.PathError{Op: "CreateFileMapping", Path: path, Err: err}
	}
	defer windows.CloseHandle(m)
	addr, err := windows.MapViewOfFile(m, windows.FILE_MAP_READ, 0, 0, uintptr(size))
	if err != nil {
		return nil, nil, &os.PathError{Op: "MapViewOfFile", Path: path, Err: err}
	}
	// addr is memory the kernel mapped, never Go's heap: converting through a pointer to it keeps
	// vet's uintptr check satisfied without changing what is pointed at.
	data = unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&addr))), int(size))
	return data, track(data, func() { _ = windows.UnmapViewOfFile(addr) }), nil
}

// dropResident takes data's mapped pages out of this process's working set (they stay in the
// file cache and fault back in when read): VirtualUnlock on pages that are not locked does that.
func dropResident(data []byte) {
	if len(data) > 0 {
		_ = windows.VirtualUnlock(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	}
}
