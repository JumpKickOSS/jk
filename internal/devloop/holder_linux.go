package devloop

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// listeners reads /proc/net/tcp and tcp6 (this network namespace) for sockets listening on port;
// with owners it finds each one's process by its socket inode under /proc/<pid>/fd (only the
// processes this user may read). A port that refuses a connection (the common case) is answered
// without the tables: the kernel walks every socket to write them (2.3 ms on a workstation, where
// the refused connection costs 0.05 ms).
func listeners(port int, owners bool) ([]listener, error) {
	if !PortAnswers(port) {
		return nil, nil
	}
	var out []listener
	read := 0
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue // no IPv6
		}
		if err != nil {
			return nil, err
		}
		read++
		out = append(out, procNetListeners(b, port)...)
	}
	if read == 0 {
		return nil, fs.ErrNotExist
	}
	if owners && len(out) > 0 {
		procOwners(out)
	}
	return out, nil
}

func procOwners(ls []listener) {
	want := map[string]int{}
	for i, l := range ls {
		want["socket:["+l.id+"]"] = i
	}
	procs, _ := os.ReadDir("/proc")
	left := len(ls)
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil || left == 0 {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", p.Name(), "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join("/proc", p.Name(), "fd", fd.Name()))
			if err != nil {
				continue
			}
			if i, ok := want[link]; ok && ls[i].pid == 0 {
				ls[i].pid = pid
				if b, err := os.ReadFile(filepath.Join("/proc", p.Name(), "cmdline")); err == nil {
					ls[i].cmd = shortCmd(strings.ReplaceAll(string(b), "\x00", " "))
				}
				left--
			}
		}
	}
}
