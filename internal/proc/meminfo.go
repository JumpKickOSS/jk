package proc

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// HostMemory is what the host has: its total and what it can still hand out without swapping.
// -1 in either field means the OS did not say.
type HostMemory struct {
	Total     int64
	Available int64
}

// MemoryReader reads host memory; ReadHostMemory is the live one.
type MemoryReader interface {
	Read() HostMemory
}

// LiveMemory reads this host.
type LiveMemory struct{}

// Read implements MemoryReader.
func (LiveMemory) Read() HostMemory { return ReadHostMemory() }

// cgroupUnlimited is the kernel's "no limit" value in cgroup files at or above which a number
// means unlimited.
const cgroupUnlimited = int64(1) << 62

// meminfoBytes returns key's value from a /proc/meminfo body in bytes; -1 when absent.
func meminfoBytes(text, key string) int64 {
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, key+":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			return -1
		}
		v, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || v < 0 {
			return -1
		}
		if len(f) > 1 && strings.EqualFold(f[1], "kB") {
			v *= 1024
		}
		return v
	}
	return -1
}

// cgroupLimit reads a single-number cgroup limit file: -1 for absent, blank, "max" or unlimited.
func cgroupLimit(text string, ok bool) int64 {
	if !ok {
		return -1
	}
	s := strings.TrimSpace(text)
	if s == "" || s == "max" {
		return -1
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 || v >= cgroupUnlimited {
		return -1
	}
	return v
}

// cgroupCounter reads key from a flat-keyed cgroup file such as memory.stat or memory.events; -1
// when absent.
func cgroupCounter(text string, ok bool, key string) int64 {
	if !ok {
		return -1
	}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == key {
			v, err := strconv.ParseInt(f[1], 10, 64)
			if err == nil {
				return v
			}
		}
	}
	return -1
}

func readText(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// unifiedCgroupPath is the path of the "0::" line of a /proc/<pid>/cgroup body; "" when none.
func unifiedCgroupPath(text string) string {
	for _, line := range strings.Split(text, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) == 3 && parts[0] == "0" {
			p := strings.TrimSpace(parts[2])
			if p == "" {
				return "/"
			}
			return p
		}
	}
	return ""
}

// ownCgroup is the directory of this process's unified cgroup under root's sys/fs/cgroup; "" when
// there is none, its path leaves the mount, or no directory is there.
func ownCgroup(root string) string {
	mount := filepath.Join(root, "sys", "fs", "cgroup")
	text, ok := readText(filepath.Join(root, "proc", "self", "cgroup"))
	if !ok {
		return ""
	}
	p := unifiedCgroupPath(text)
	if p == "" || strings.Contains(p, "..") || strings.ContainsRune(p, 0) {
		return ""
	}
	own := filepath.Join(mount, strings.TrimPrefix(p, "/"))
	if rel, err := filepath.Rel(mount, own); err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	if fi, err := os.Stat(own); err != nil || !fi.IsDir() {
		return ""
	}
	return own
}

// groupsUp is group and every group above it up to mount, group first.
func groupsUp(group, mount string) []string {
	mount = filepath.Clean(mount)
	var out []string
	for p := filepath.Clean(group); ; p = filepath.Dir(p) {
		rel, err := filepath.Rel(mount, p)
		if err != nil || strings.HasPrefix(rel, "..") {
			break
		}
		out = append(out, p)
		if p == mount {
			break
		}
	}
	return out
}

// tightestLimit is the group along chain with the smallest finite memory.max, and that limit;
// "", -1 when none is finite.
func tightestLimit(chain []string) (string, int64) {
	group, tightest := "", int64(-1)
	for _, g := range chain {
		text, ok := readText(filepath.Join(g, "memory.max"))
		if v := cgroupLimit(text, ok); v > 0 && (tightest < 0 || v < tightest) {
			group, tightest = g, v
		}
	}
	return group, tightest
}

// linuxHostMemory reads root's /proc/meminfo and lowers it to the tightest cgroup limit above this
// process, less what that group holds beyond its inactive file cache.
func linuxHostMemory(root string) HostMemory {
	m := HostMemory{Total: -1, Available: -1}
	if text, ok := readText(filepath.Join(root, "proc", "meminfo")); ok {
		m.Total = meminfoBytes(text, "MemTotal")
		m.Available = meminfoBytes(text, "MemAvailable")
	}
	own := ownCgroup(root)
	if own == "" {
		return m
	}
	group, limit := tightestLimit(groupsUp(own, filepath.Join(root, "sys", "fs", "cgroup")))
	if limit <= 0 {
		return m
	}
	if m.Total < 0 || limit < m.Total {
		m.Total = limit
	}
	curText, ok := readText(filepath.Join(group, "memory.current"))
	used := cgroupCounter("x "+strings.TrimSpace(curText), ok, "x")
	if used >= 0 {
		statText, ok := readText(filepath.Join(group, "memory.stat"))
		if inactive := cgroupCounter(statText, ok, "inactive_file"); inactive > 0 {
			used = max(0, used-inactive)
		}
		left := max(0, limit-used)
		if m.Available < 0 || left < m.Available {
			m.Available = left
		}
	}
	return m
}
