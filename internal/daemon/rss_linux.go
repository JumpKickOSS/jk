package daemon

import (
	"bytes"
	"os"
	"strconv"
)

// selfRSS is this process's resident set in bytes, from /proc/self/statm; -1 when unreadable.
func selfRSS() int64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return -1
	}
	f := bytes.Fields(b)
	if len(f) < 2 {
		return -1
	}
	pages, err := strconv.ParseInt(string(f[1]), 10, 64)
	if err != nil {
		return -1
	}
	return pages * int64(os.Getpagesize())
}
