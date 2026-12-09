package proc

import (
	"bytes"
	"os"
	"strconv"
	"sync"
	"syscall"
	"unsafe"
)

// ReadHostMemory reads /proc/meminfo's MemTotal and MemAvailable (free plus reclaimable cache, as
// "free" shows it), lowered to the tightest cgroup memory.max on this process's group or any group
// above it.
func ReadHostMemory() HostMemory { return linuxHostMemory("/") }

// LiveRSS reads process trees from /proc.
type LiveRSS struct{}

// TreeRSS is the resident set of pid and every descendant, from /proc/<pid>/statm.
//
// The lease sampler calls it for every held lease every two seconds, and it reads every
// process's stat on the host (thousands) to find the descendants: done with fresh strings per
// process it made 1-2 MB of garbage a second in an idle daemon, which faulted back the heap the
// idle pass had returned (jkd idle with a graph 129 → 176-218 MiB in a minute). It reads into
// reused scratch instead, under a lock (callers do not overlap in practice).
func (LiveRSS) TreeRSS(pid int) (int64, error) {
	treeScratch.Lock()
	defer treeScratch.Unlock()
	return treeScratch.treeRSS(pid)
}

var treeScratch treeRSSScratch

// treeRSSScratch is TreeRSS's reused memory: the directory buffer, a file buffer, the path being
// built, and the process links.
type treeRSSScratch struct {
	sync.Mutex
	dir                 int // /proc, open for the call
	dirents, file, path []byte
	links               [][2]int // (parent, child)
	stack               []int
}

func (s *treeRSSScratch) treeRSS(pid int) (int64, error) {
	dir, err := syscall.Open("/proc", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer syscall.Close(dir)
	s.dir = dir
	if s.dirents == nil {
		s.dirents = make([]byte, 32<<10)
		s.file = make([]byte, 1<<10)
	}
	s.links = s.links[:0]
	for {
		n, err := syscall.ReadDirent(dir, s.dirents)
		if err != nil {
			return -1, err
		}
		if n <= 0 {
			break
		}
		for buf := s.dirents[:n]; len(buf) >= 19; {
			// linux_dirent64: d_ino 8, d_off 8, d_reclen 2, d_type 1, d_name NUL-terminated.
			reclen := int(buf[16]) | int(buf[17])<<8
			if reclen < 19 || reclen > len(buf) {
				break
			}
			child, ok := atoiBytes(cstring(buf[19:reclen]))
			buf = buf[reclen:]
			if !ok {
				continue
			}
			if ppid, ok := s.parent(child); ok {
				s.links = append(s.links, [2]int{ppid, child})
			}
		}
	}
	page := int64(os.Getpagesize())
	var total int64
	found := false
	// A process tree is shallow and the links few thousand: walking the list per level costs
	// less than building a map of children every two seconds.
	s.stack = append(s.stack[:0], pid)
	for len(s.stack) > 0 {
		p := s.stack[len(s.stack)-1]
		s.stack = s.stack[:len(s.stack)-1]
		if pages, ok := s.residentPages(p); ok {
			total += pages * page
			found = found || p == pid
		}
		for _, l := range s.links {
			if l[0] == p && l[1] != p {
				s.stack = append(s.stack, l[1])
			}
		}
		if len(s.stack) > len(s.links)+1 {
			break // a cycle in a racing read: stop rather than loop
		}
	}
	if !found {
		return -1, os.ErrNotExist
	}
	return total, nil
}

// parent is pid's parent from /proc/<pid>/stat (the field after the command's closing ')').
func (s *treeRSSScratch) parent(pid int) (int, bool) {
	b, ok := s.read(pid, "/stat")
	if !ok {
		return 0, false
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, false
	}
	// " S 1234 ...": the state, then the parent.
	rest := bytes.TrimLeft(b[i+1:], " ")
	if j := bytes.IndexByte(rest, ' '); j >= 0 {
		rest = bytes.TrimLeft(rest[j:], " ")
	} else {
		return 0, false
	}
	if j := bytes.IndexByte(rest, ' '); j >= 0 {
		rest = rest[:j]
	}
	return atoiBytes(rest)
}

// residentPages is pid's resident pages from /proc/<pid>/statm (its second field).
func (s *treeRSSScratch) residentPages(pid int) (int64, bool) {
	b, ok := s.read(pid, "/statm")
	if !ok {
		return 0, false
	}
	i := bytes.IndexByte(b, ' ')
	if i < 0 {
		return 0, false
	}
	b = b[i+1:]
	if j := bytes.IndexAny(b, " \n"); j >= 0 {
		b = b[:j]
	}
	n, ok := atoiBytes(b)
	return int64(n), ok
}

// read reads the start of /proc/<pid><name> into the file buffer (a stat line fits in 1 KiB but
// for a command name of parentheses, which only moves the fields read past the end). The path is
// built NUL-terminated in reused memory and opened relative to /proc (openat), so a read
// allocates nothing.
func (s *treeRSSScratch) read(pid int, name string) ([]byte, bool) {
	s.path = strconv.AppendInt(s.path[:0], int64(pid), 10)
	s.path = append(append(s.path, name...), 0)
	r, _, errno := syscall.Syscall6(syscall.SYS_OPENAT, uintptr(s.dir), uintptr(unsafe.Pointer(&s.path[0])),
		uintptr(syscall.O_RDONLY|syscall.O_CLOEXEC), 0, 0, 0)
	if errno != 0 {
		return nil, false
	}
	fd := int(r)
	n, err := syscall.Read(fd, s.file)
	syscall.Close(fd)
	if err != nil || n <= 0 {
		return nil, false
	}
	return s.file[:n], true
}

// cstring is b up to its first NUL.
func cstring(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

// atoiBytes reads a non-negative decimal number; false for anything else (".", "self").
func atoiBytes(b []byte) (int, bool) {
	if len(b) == 0 || len(b) > 18 {
		return 0, false
	}
	n := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}
