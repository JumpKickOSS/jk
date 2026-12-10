//go:build !linux

package graph

// residentReadable: the file-backed resident set is read on Linux only; elsewhere the trimmer
// does not run and the passes' own drops remain.
func residentReadable() bool { return false }

func fileResident() (int64, bool) { return 0, false }

// residentBytes: not read here (Linux only); a mapping's resident pages count as none.
func residentBytes([]byte) int64 { return 0 }
