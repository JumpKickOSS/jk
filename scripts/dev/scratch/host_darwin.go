package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

func statTimes(st *syscall.Stat_t) (read, changed time.Time) {
	return time.Unix(st.Atimespec.Unix()), time.Unix(st.Ctimespec.Unix())
}

// mountIn is a folder under p on another file system than p ("" for none).
func mountIn(p string) (string, error) {
	var at string
	device := func(fi fs.FileInfo) int32 { return fi.Sys().(*syscall.Stat_t).Dev }
	top, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err == nil && device(fi) != device(top) {
			at = path
			return filepath.SkipAll
		}
		return err
	})
	return at, err
}

// openPaths are the processes lsof says have something under root open, each "name (pid n)".
func openPaths(root string) ([]string, error) {
	out, err := exec.Command("/usr/sbin/lsof", "-w", "-n", "-P", "-F", "pcn").Output()
	if len(out) == 0 {
		return nil, errors.Join(errors.New("lsof says nothing"), err)
	}
	root, err = osfile.EvalLinks(root) // /private/var, as lsof names it
	if err != nil {
		return nil, err
	}
	var held []string
	var pid, name string
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "":
		case line[0] == 'p':
			pid = line[1:]
		case line[0] == 'c':
			name = line[1:]
		case line[0] == 'n' && filepath.IsAbs(line[1:]) && holds(root, line[1:]) && pid != fmt.Sprint(os.Getpid()):
			held = append(held, fmt.Sprintf("%s (pid %s)", name, pid))
		}
	}
	return held, nil
}
