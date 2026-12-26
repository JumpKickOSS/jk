package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func statTimes(st *syscall.Stat_t) (read, changed time.Time) {
	return time.Unix(st.Atim.Unix()), time.Unix(st.Ctim.Unix())
}

// mountIn is a mount point at or under p ("" for none): a bind mount has its folder's own device, so
// only the mount table tells.
func mountIn(p string) (string, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 4 && holds(p, unescape.Replace(f[4])) {
			return f[4], nil
		}
	}
	return "", nil
}

// openPaths are the processes with a file, a working directory, a program or a mapping under root,
// each "name (pid n)", but this one. Another user's cannot be read and are passed over: a folder
// looked at is this user's own.
func openPaths(root string) ([]string, error) {
	dirs, err := filepath.Glob("/proc/[0-9]*")
	if err != nil || len(dirs) == 0 {
		return nil, errors.New("/proc names no process")
	}
	var out []string
	for _, d := range dirs {
		if d == fmt.Sprintf("/proc/%d", os.Getpid()) {
			continue
		}
		fi, err := os.Stat(d)
		if err != nil || !ours(fi) {
			continue
		}
		links := []string{"cwd", "exe", "root"}
		fds, err := os.ReadDir(filepath.Join(d, "fd"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.ESRCH) {
			return nil, err
		}
		for _, fd := range fds {
			links = append(links, "fd/"+fd.Name())
		}
		held := false
		for _, l := range links {
			to, err := os.Readlink(filepath.Join(d, l))
			held = held || err == nil && filepath.IsAbs(to) && holds(root, strings.TrimSuffix(to, " (deleted)"))
		}
		for _, table := range []string{"maps", "cmdline", "environ"} {
			// A daemon between two requests may hold nothing open of the home it was started with, and
			// still be using it: its arguments and environment name it.
			b, _ := os.ReadFile(filepath.Join(d, table))
			held = held || names(string(b), root)
		}
		if held {
			name, _ := os.ReadFile(filepath.Join(d, "comm"))
			out = append(out, fmt.Sprintf("%s (pid %s)", strings.TrimSpace(string(name)), filepath.Base(d)))
		}
	}
	return out, nil
}

// names reports whether text has path p, whole or as the start of a longer one.
func names(text, p string) bool {
	for {
		i := strings.Index(text, p)
		if i < 0 {
			return false
		}
		text = text[i+len(p):]
		if text == "" || strings.ContainsAny(text[:1], "/\x00\n:;, \"'") {
			return true
		}
	}
}
