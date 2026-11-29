package proc

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReadHostMemory reads /proc/meminfo's MemTotal and MemAvailable (free plus reclaimable cache, as
// "free" shows it), lowered to the tightest cgroup memory.max on this process's group or any group
// above it.
func ReadHostMemory() HostMemory { return linuxHostMemory("/") }

// LiveRSS reads process trees from /proc.
type LiveRSS struct{}

// TreeRSS is the resident set of pid and every descendant, from /proc/<pid>/statm.
func (LiveRSS) TreeRSS(pid int) (int64, error) {
	children := map[int][]int{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return -1, err
	}
	for _, e := range entries {
		child, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		f, _, ok := statFields(child)
		if !ok || len(f) < 2 {
			continue
		}
		if ppid, err := strconv.Atoi(f[1]); err == nil {
			children[ppid] = append(children[ppid], child)
		}
	}
	page := int64(os.Getpagesize())
	var total int64
	seen := map[int]bool{}
	stack := []int{pid}
	found := false
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(p), "statm")); err == nil {
			if f := strings.Fields(string(b)); len(f) > 1 {
				if pages, err := strconv.ParseInt(f[1], 10, 64); err == nil {
					total += pages * page
					found = found || p == pid
				}
			}
		}
		stack = append(stack, children[p]...)
	}
	if !found {
		return -1, os.ErrNotExist
	}
	return total, nil
}
