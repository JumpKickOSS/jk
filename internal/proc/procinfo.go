package proc

import (
	"path/filepath"
	"strconv"
	"strings"
)

// pidMax bounds the process ids this package will signal. OS process ids are 32-bit.
const pidMax = 1<<32 - 1

// Owner names one process: its pid and when it started, so a pid the OS has handed to a later
// process is not mistaken for the one recorded. Start is the start instant as the OS itself keeps
// it, an opaque word two readings of one process always agree on, compared for equality only: it
// does not move when the system clock is stepped (startWord). Empty when the OS did not say.
//
// A pid means one process only among the processes that see each other: another boot's, or those
// of another PID namespace (a container that shares the jk home), use the same numbers for others.
// On Linux Start names that space too, and only an owner of this process's own (Here) is ever
// judged by its pid or signalled; one from elsewhere is judged by the lock it holds (AliveIn).
type Owner struct {
	PID   int
	Start string
}

// CurrentOwner is this process.
func CurrentOwner() Owner { return OwnerOf(selfPID()) }

// OwnerOf reads pid's start now.
func OwnerOf(pid int) Owner { return Owner{PID: pid, Start: startWord(pid)} }

// String is o in a record: "<pid>:<start>", a word without spaces that ParseOwner reads.
func (o Owner) String() string { return strconv.Itoa(o.PID) + ":" + o.Start }

// ParseOwner reads what String wrote.
func ParseOwner(s string) (Owner, bool) {
	pid, start, ok := strings.Cut(s, ":")
	n, err := strconv.Atoi(pid)
	if !ok || err != nil || n <= 0 || n > pidMax {
		return Owner{}, false
	}
	return Owner{PID: n, Start: start}, true
}

// spaceOf is the space start words name: what precedes a word's last dot, "" where the OS has one.
func spaceOf(start string) string {
	i := strings.LastIndexByte(start, '.')
	return start[:max(i, 0)]
}

// Here reports whether o's pid is one of the processes this process sees: the same boot and the
// same PID namespace. An owner whose start is unknown is taken for one.
func (o Owner) Here() bool { return o.Start == "" || spaceOf(o.Start) == ownSpace() }

// FileName is o as the name of a file: "<pid>-<start>".
func (o Owner) FileName() string { return strings.Replace(o.String(), ":", "-", 1) }

// ParseOwnerName reads what FileName wrote.
func ParseOwnerName(name string) (Owner, bool) {
	return ParseOwner(strings.Replace(name, "-", ":", 1))
}

// LivesDir is the directory of the jk home where its daemons hold their locks (HoldLife).
func LivesDir(home string) string { return filepath.Join(home, "daemon", "alive") }

// Alive reports, of an owner from here, whether a process with o's pid runs and, when o records a start and the OS reports
// one, is the one that started then. An owner from elsewhere is not alive here (see AliveIn).
func (o Owner) Alive() bool {
	if o.PID <= 0 || o.PID > pidMax || !o.Here() || !ProcessAlive(o.PID) {
		return false
	}
	if o.Start == "" {
		return true
	}
	now := startWord(o.PID)
	return now == "" || now == o.Start
}

// running reports whether o still names the process it recorded; unlike Alive, an unknown start is
// not enough to act on.
func (o Owner) running() bool {
	return o.Start != "" && o.PID > 0 && o.PID <= pidMax && ProcessAlive(o.PID) && startWord(o.PID) == o.Start
}

// StopOwner kills o and, where the OS allows, what it started, when o still names the process it
// recorded. It never signals this process. True when a kill was sent.
func StopOwner(o Owner) bool {
	if o.PID == selfPID() || !o.running() {
		return false
	}
	return killTree(o.PID) == nil
}
