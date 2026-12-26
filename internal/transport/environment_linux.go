package transport

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// hostPIDs is the PID namespace the kernel starts with (PROC_PID_INIT_INO).
const hostPIDs = "pid:[4026531836]"

// environments holds this process's environment for each home it asked about: it cannot change
// while the process runs, and a client and its console must not see two answers.
var environments sync.Map

// environmentFor is this process's environment as it matters to home.
func environmentFor(home string) environment {
	if e, ok := environments.Load(home); ok {
		return e.(environment)
	}
	e, _ := environments.LoadOrStore(home, environmentAt("/", home))
	return e.(environment)
}

// environmentAt is environmentFor of a process that sees the files under root ("/", or a test's).
func environmentAt(root, home string) environment {
	read := func(p string) string {
		b, _ := os.ReadFile(filepath.Join(root, p))
		return string(b)
	}
	mounts := mountsOf(read("proc/self/mountinfo"))
	own := mounts.at("/")
	if own == "" {
		return environment{} // no /proc: nothing tells one environment from another
	}
	markOf := func(rootMount string) string {
		return shortName(read("proc/sys/kernel/random/boot_id") + "\x00" + rootMount)
	}
	e := environment{mark: markOf(own)}

	// The home lies on this environment's own root file system: it is nobody else's to share
	// (WSL, a virtual machine, a system container, a CI job's container).
	if mounts.holding(home) == "/" {
		return e
	}
	marked := read("run/.containerenv") != "" || exists(filepath.Join(root, ".dockerenv")) || exists(filepath.Join(root, "run/.containerenv"))
	if ns, _ := os.Readlink(filepath.Join(root, "proc/self/ns/pid")); ns == hostPIDs {
		// Among the host's processes. A service or an editor in a mount namespace of its own still
		// has the host's root; Toolbox and Distrobox, which share the host's PIDs, have their own.
		first := mountsOf(read("proc/1/mountinfo")).at("/")
		if first == own || first == "" && !marked {
			return e
		}
	} else if r, ok := readRecord(filesIn(home, filepath.Join(home, "daemon"), false).Record); ok && r.Mark == e.mark {
		// A sandbox that hides the host's processes and keeps its root file system.
		return e
	}
	e.id, e.name = e.mark, containerName(read("run/.containerenv"))
	return e
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// containerName is what the container's runtime says it is called, else its host name.
func containerName(containerenv string) string {
	for line := range strings.Lines(containerenv) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "name="); ok {
			if s, err := strconv.Unquote(v); err == nil {
				v = s
			}
			if v != "" {
				return v
			}
		}
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "unnamed"
}

// mountTable is a process's mounts, mount point to "<device> <path in it>", the top one of each.
type mountTable map[string]string

// mountsOf reads /proc/<pid>/mountinfo (proc_pid_mountinfo(5)): "36 35 98:0 /mnt1 /mnt2 rw …",
// the fields after the ids being the device, the mount's path in it and the mount point.
func mountsOf(mountinfo string) mountTable {
	t := mountTable{}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.Lines(mountinfo) {
		if f := strings.Fields(line); len(f) >= 5 {
			t[unescape.Replace(f[4])] = f[2] + " " + f[3]
		}
	}
	return t
}

func (t mountTable) at(point string) string { return t[point] }

// holding is the mount point path lies under.
func (t mountTable) holding(path string) string {
	for p := path; ; p = filepath.Dir(p) {
		if _, ok := t[p]; ok || p == filepath.Dir(p) {
			return p
		}
	}
}
