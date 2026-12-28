package transport

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// environment is where a process runs, as far as a daemon can serve another process: the same
// programs, the same files under the same names, the same limits. The zero one uses the daemon
// directory itself; every other has a directory of its own in it. The package doc's "Containers"
// says how one is told from another.
type environment struct {
	// id is the container's, "" outside one; name is what people call it.
	id, name string
	// mark identifies the root file system for as long as the machine runs; "" where the OS has
	// no containers of its own.
	mark string
}

// containerDirs is the prefix of the containers' directories under <home>/daemon.
const containerDirs = "container-"

// goneAfter is how long the files of a container whose daemon does not run stay.
const goneAfter = 7 * 24 * time.Hour

// environmentRecord is a daemon's own account of itself in its directory (DaemonPaths.Record):
// how a process of another environment finds out that it runs, which its pid cannot tell it. Its
// time is when the daemon last won or gave up the election.
type environmentRecord struct {
	Owner     string `json:"owner"`
	Mark      string `json:"mark"`
	Container string `json:"container,omitempty"`
}

func readRecord(path string) (r environmentRecord, ok bool) {
	b, err := readOwned(path, nil)
	return r, err == nil && json.Unmarshal(b, &r) == nil
}

// record writes this daemon's record. Only an OS with containers has one.
func (l *listener) record() error {
	p := l.paths
	if p.mark == "" {
		return nil
	}
	b, err := json.Marshal(environmentRecord{Owner: proc.CurrentOwner().String(), Mark: p.mark, Container: p.Container})
	if err != nil {
		return err
	}
	return writeFileAtomic(p.Record, append(b, '\n'))
}

// Other is a live daemon of the home that serves others than this process: on Windows the other
// elevation's (OtherPaths), on Linux those of other containers and the host's.
type Other struct {
	// PID is its process as its own side numbers it.
	PID      int  `json:"pid"`
	Elevated bool `json:"elevated"`
	// Host is the daemon of the machine itself, seen from a container; Container the name of the
	// container it serves.
	Host      bool   `json:"host,omitempty"`
	Container string `json:"container,omitempty"`
	// HTTPPort is the port it last served HTTP on, 0 when it never did.
	HTTPPort int `json:"httpPort,omitempty"`
}

// maxContainerName is how much of a container's name String gives, for a line of a terminal.
const maxContainerName = 24

// String says whom o serves, as status, doctor and the notes of start and stop do.
func (o Other) String() string {
	switch {
	case o.Container != "":
		name := []rune(o.Container)
		if len(name) > maxContainerName {
			name = append(name[:maxContainerName-1], '…')
		}
		return "container " + string(name) + " has a jkd of its own on this home"
	case o.Host:
		return "the host's jkd (pid " + strconv.Itoa(o.PID) + ") serves this home for jk on the host"
	case o.Elevated:
		return "an elevated jkd (pid " + strconv.Itoa(o.PID) + ") serves this home for elevated jk"
	}
	return "an unelevated jkd (pid " + strconv.Itoa(o.PID) + ") serves this home for unelevated jk"
}

// OtherDaemons are the daemons of home that run and serve others than this process.
func OtherDaemons(home string) []Other {
	mine := Paths(home)
	if mine.Home == "" {
		return nil
	}
	if p, ok := OtherPaths(home); ok {
		if !answers(p) {
			return nil
		}
		return []Other{otherAt(p, "")}
	}
	dirs, _ := filepath.Glob(filepath.Join(mine.root(), containerDirs+"*"))
	var out []Other
	for _, dir := range append([]string{mine.root()}, dirs...) {
		if dir == mine.Dir {
			continue
		}
		p := filesIn(mine.Home, dir, false)
		r, ok := readRecord(p.Record)
		o, known := proc.ParseOwner(r.Owner)
		// A daemon that has given up the election has no pid file, and serves nobody new.
		if ok && known && ReadPID(p) == o.PID && o.AliveIn(p.Alive) {
			x := otherAt(p, r.Container)
			x.Host = dir == mine.root()
			out = append(out, x)
		}
	}
	return out
}

func otherAt(p DaemonPaths, container string) Other {
	b, _ := os.ReadFile(p.HTTPPort)
	port, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return Other{PID: ReadPID(p), Elevated: p.Elevated, Container: container, HTTPPort: port}
}

// SweepGone removes the files of containers that are gone: a directory no daemon has won or left
// for goneAfter and whose election nobody holds now. It returns what it removed.
func SweepGone(home string, now time.Time) []string {
	mine := Paths(home)
	dirs, _ := filepath.Glob(filepath.Join(mine.root(), containerDirs+"*"))
	var gone []string
	for _, dir := range dirs {
		p := filesIn(mine.Home, dir, false)
		fi, err := os.Lstat(p.Record)
		if errors.Is(err, os.ErrNotExist) {
			fi, err = os.Lstat(dir)
		}
		if dir == mine.Dir || err != nil || now.Sub(fi.ModTime()) < goneAfter {
			continue
		}
		// Whoever wins the election meanwhile finds its lock file is no longer the directory's,
		// and starts over (elect).
		if f, ok, err := tryLock(p.Lock); err == nil && ok {
			if os.RemoveAll(dir) == nil {
				gone = append(gone, dir)
			}
			unlock(f)
		}
	}
	return gone
}

// lockTaken, when set, is called with the lock just taken, before it is found to be the
// directory's: where a sweep may come between (tests).
var lockTaken func(path string)

// elect takes the election lock of p, making its directory. ok is false when another daemon holds
// it.
func elect(p DaemonPaths) (f *os.File, ok bool, err error) {
	if err := ensureHome(p.Home); err != nil {
		return nil, false, err
	}
	for range 10 {
		if err := ensurePrivateDir(p.root()); err != nil {
			return nil, false, err
		}
		if err := ensurePrivateDir(p.Dir); err != nil {
			return nil, false, err
		}
		if f, ok, err = tryLock(p.Lock); err != nil || !ok {
			if errors.Is(err, os.ErrNotExist) {
				continue // swept between the two
			}
			return nil, false, err
		}
		if lockTaken != nil {
			lockTaken(p.Lock)
		}
		mine, err := f.Stat()
		if err != nil {
			unlock(f)
			return nil, false, err
		}
		if there, err := os.Stat(p.Lock); err == nil && os.SameFile(mine, there) {
			return f, true, nil
		}
		unlock(f) // a lock on a file SweepGone removed holds nobody off
	}
	return nil, false, errors.New("the lock file keeps being replaced")
}

// root is <home>/daemon, which the home's daemons share.
func (p DaemonPaths) root() string { return filepath.Join(p.Home, "daemon") }

// filesIn names the files a daemon of home keeps in dir.
func filesIn(home, dir string, elevated bool) DaemonPaths {
	base, children := "jkd", "children"
	if elevated {
		base, children = "jkd-elevated", "children-elevated"
	}
	return DaemonPaths{
		Home:     home,
		Dir:      dir,
		Elevated: elevated,
		Socket:   filepath.Join(dir, base+".sock"),
		Endpoint: filepath.Join(dir, base+".endpoint"),
		Token:    filepath.Join(dir, base+".token"),
		Lock:     filepath.Join(dir, base+".lock"),
		PID:      filepath.Join(dir, base+".pid"),
		Record:   filepath.Join(dir, base+".environment"),
		Log:      filepath.Join(dir, base+".log"),
		Children: filepath.Join(dir, children),
		Alive:    proc.LivesDir(home),

		SuperviseLog: filepath.Join(dir, base+"-supervise.log"),
		HTTPToken:    filepath.Join(dir, base+".http-token"),
		HTTPPort:     filepath.Join(dir, base+".http-port"),
	}
}

// realHome is home as every process names it (DaemonPaths.Home).
func realHome(home string) string {
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	return osfile.RealPath(home)
}
