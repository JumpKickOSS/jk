package osfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
)

// HeldWait is how long a caller of MoveAside waits out a holder: a virus scanner or an indexer
// opens a new file for a moment; a process that keeps one open is named instead.
const HeldWait = 5 * time.Second

// heldPoll is how often a move tries again.
const heldPoll = 50 * time.Millisecond

// MoveAside renames dir to aside (beside it, on the same volume), trying again for at most wait
// while the rename is refused because a process holds a file under dir open: Windows refuses to
// rename a directory then. When it is still refused, the error is a *HeldError naming the
// processes the system says hold files under dir. Any other failure returns at once.
func MoveAside(dir, aside string, wait time.Duration) error {
	return move(dir, aside, wait, os.Rename, refusedAsHeld)
}

// MoveNew renames dir, a tree just written, to the name target, which nothing holds yet: MoveAside,
// whose wait also ends when target exists. Windows refuses a rename onto a directory as it refuses
// one of a directory in use, and a scanner opens the files of a new tree: only the target tells
// another process that made it first from a holder that lets go in a moment.
func MoveNew(dir, target string, wait time.Duration) error {
	return moveNew(dir, target, wait, os.Rename, refusedAsHeld)
}

func moveNew(dir, target string, wait time.Duration, rename func(from, to string) error, held func(error) bool) error {
	return move(dir, target, wait, rename, func(err error) bool {
		if !held(err) {
			return false
		}
		_, serr := os.Lstat(target)
		return errors.Is(serr, fs.ErrNotExist)
	})
}

func move(dir, aside string, wait time.Duration, rename func(from, to string) error, held func(error) bool) error {
	deadline := time.Now().Add(wait)
	for {
		err := rename(dir, aside)
		if err == nil || !held(err) {
			return err
		}
		if !time.Now().Before(deadline) {
			return &HeldError{Err: Refused(dir, err), Dir: dir, Wait: wait, Holders: Holders(dir)}
		}
		time.Sleep(heldPoll)
	}
}

// HeldError is a rename of Dir still refused after Wait while processes held files under it.
type HeldError struct {
	Err     error
	Dir     string
	Wait    time.Duration
	Holders []Holder
}

func (e *HeldError) Error() string {
	if len(e.Holders) == 0 {
		return fmt.Sprintf("%v (for %s; no process says it holds a file under %s: a virus scanner does not)", e.Err, e.Wait, e.Dir)
	}
	names := make([]string, len(e.Holders))
	for i, h := range e.Holders {
		names[i] = h.String()
	}
	return fmt.Sprintf("%v (for %s; held by %s)", e.Err, e.Wait, strings.Join(names, ", "))
}

func (e *HeldError) Unwrap() error { return e.Err }

// Holder is a process holding a file open.
type Holder struct {
	PID  int
	Name string // its executable's base name, or what the system calls it
}

func (h Holder) String() string {
	if h.Name == "" {
		return fmt.Sprintf("pid %d", h.PID)
	}
	return fmt.Sprintf("%s (pid %d)", h.Name, h.PID)
}

// Holders are the processes holding files under dir open, where the system says (Windows' Restart
// Manager, over the first maxHolderFiles files); nil elsewhere, where an open file never blocks a
// rename.
func Holders(dir string) []Holder { return holders(dir) }

// maxHolderFiles bounds the files Holders asks about: a cache holds hundreds of thousands, and the
// question is asked once, on a failure.
const maxHolderFiles = 20000
