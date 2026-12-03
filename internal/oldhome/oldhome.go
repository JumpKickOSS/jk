// Package oldhome knows what the jk releases up to 0.60 (the Java-only jk, whose binary this jk's
// installers replace in place) left in a jk home that this jk never reads: that jk's engine, its
// content store of the old layout and its action records. `jk storage` reports them with their
// sizes and removes them on request (`--remove-old`), stopping that jk's engine first when it still
// runs from the home. Everything else of the old home is read by this jk or left alone (the store,
// config.toml, the trust lists and logins are read in place; docs/user/java/migrating.md).
package oldhome

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ActionsDir is where this jk's first start moves the old jk's action records (cache/actions,
// in a layout of that jk's own), out of the way of this jk's action cache.
const ActionsDir = "actions.jk-0.60"

// Leftover is one part of the home the old jk left and nothing reads.
type Leftover struct {
	// Name is the part's path below the home, with "/".
	Name string `json:"name"`
	Path string `json:"path"`
	// What says what it held.
	What  string `json:"what"`
	Bytes int64  `json:"bytes"`
	Files int64  `json:"files"`
}

// parts are the old jk's parts of a home, with what each held.
var parts = []struct{ name, what string }{
	{"lib/jk-engine", "jk 0.60's engine (its jars and JDK runtime)"},
	{"cache/sha256", "jk 0.60's content store (the old layout)"},
	{"cache/" + ActionsDir, "jk 0.60's action records, set aside at this jk's first start"},
}

// Leftovers are the old jk's parts present in home, measured.
func Leftovers(home string) []Leftover {
	var out []Leftover
	for _, p := range parts {
		path := filepath.Join(home, filepath.FromSlash(p.name))
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		b, f := size(path)
		out = append(out, Leftover{Name: p.name, Path: path, What: p.what, Bytes: b, Files: f})
	}
	return out
}

// Engine is a process of the old jk's engine running from the home.
type Engine struct {
	PID     int    `json:"pid"`
	Command string `json:"command"`
}

// Engines are the old jk's engine processes running from home: a process whose command line
// names the home's lib/jk-engine (where that jk launched its engine from). Found through ps, on
// Linux and macOS; none are found on Windows.
func Engines(home string) ([]Engine, error) {
	if runtime.GOOS == "windows" {
		return nil, nil
	}
	out, err := exec.Command("ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("listing processes: %v", err)
	}
	return enginesIn(out, home, os.Getpid()), nil
}

// enginesIn are the engines in ps's "pid command" lines.
func enginesIn(ps []byte, home string, self int) []Engine {
	mark := filepath.Join(home, "lib", "jk-engine") + string(filepath.Separator)
	var out []Engine
	sc := bufio.NewScanner(bytes.NewReader(ps))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		pidText, cmd, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidText)
		if err != nil || pid == self || !strings.Contains(cmd, mark) {
			continue
		}
		out = append(out, Engine{PID: pid, Command: strings.TrimSpace(cmd)})
	}
	return out
}

// Stop asks each engine to end (SIGTERM, as that jk's own stop ends it) and waits up to grace for
// it to be gone, then kills what is left. The engines that did not end are the error.
func Stop(engines []Engine, grace time.Duration) error {
	for _, e := range engines {
		if p, err := os.FindProcess(e.PID); err == nil {
			_ = p.Signal(syscall.SIGTERM)
		}
	}
	deadline := time.Now().Add(grace)
	var left []string
	for _, e := range engines {
		for alive(e.PID) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if alive(e.PID) {
			if p, err := os.FindProcess(e.PID); err == nil {
				_ = p.Kill()
			}
			time.Sleep(200 * time.Millisecond)
			if alive(e.PID) {
				left = append(left, strconv.Itoa(e.PID))
			}
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("the old engine (pid %s) did not stop", strings.Join(left, ", "))
	}
	return nil
}

// alive reports whether pid names a running process (one that is a zombie counts as gone).
func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil || p.Signal(syscall.Signal(0)) != nil {
		return false
	}
	if b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); err == nil {
		// "pid (comm) S ...": a zombie (Z) has ended and waits only for its parent.
		if i := bytes.LastIndexByte(b, ')'); i >= 0 && i+2 < len(b) && b[i+2] == 'Z' {
			return false
		}
	}
	return true
}

// Remove deletes the leftovers. The first failure is returned after every removal was tried.
func Remove(ls []Leftover) error {
	var errs []error
	for _, l := range ls {
		if err := os.RemoveAll(l.Path); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// size is the bytes and regular files under p. Links are not followed.
func size(p string) (b, files int64) {
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				b += fi.Size()
				files++
			}
		}
		return nil
	})
	return b, files
}
