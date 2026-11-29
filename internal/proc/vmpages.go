package proc

// MachPages are the page counts macOS's vm sysctls report (vm.page_*_count).
type MachPages struct {
	Free, Speculative, Purgeable uint64
	// External are the file-backed pages (vm.page_pageable_external_count): the page cache,
	// which the kernel drops before it compresses or swaps anything, as Linux counts its
	// reclaimable cache in MemAvailable.
	External uint64
}

// Available is what the host can hand out without compressing or swapping: free, speculative,
// purgeable and file-backed pages. Anonymous inactive pages are not counted (reclaiming them
// costs compression), so this still reads low rather than high.
func (p MachPages) Available(pageSize uint64) int64 {
	return int64((p.Free + p.Speculative + p.Purgeable + p.External) * pageSize)
}
