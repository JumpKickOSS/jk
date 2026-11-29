package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

// ReadHostMemory reads hw.memsize and what is available as MachPages counts it from the vm
// sysctls: free, speculative, purgeable and file-backed pages.
func ReadHostMemory() HostMemory {
	m := HostMemory{Total: -1, Available: -1}
	if total, err := unix.SysctlUint64("hw.memsize"); err == nil {
		m.Total = int64(total)
	}
	page, err := unix.SysctlUint32("vm.pagesize")
	if err != nil {
		return m
	}
	var p MachPages
	readAny := false
	for name, into := range map[string]*uint64{"vm.page_free_count": &p.Free, "vm.page_speculative_count": &p.Speculative,
		"vm.page_purgeable_count": &p.Purgeable, "vm.page_pageable_external_count": &p.External} {
		if v, err := unix.SysctlUint32(name); err == nil {
			*into = uint64(v)
			readAny = true
		}
	}
	if readAny {
		m.Available = p.Available(uint64(page))
	}
	return m
}

// LiveRSS cannot read another process's resident set here without cgo (proc_pid_rusage).
type LiveRSS struct{}

// TreeRSS is not supported on macOS yet.
func (LiveRSS) TreeRSS(int) (int64, error) { return -1, errors.ErrUnsupported }
