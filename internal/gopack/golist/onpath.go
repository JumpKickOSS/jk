package golist

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// path guards this process's PATH: a load that changes it holds it alone, one that takes it as it is
// shares it, so none starts the go of another.
var path sync.RWMutex

// OnPath runs load with go on this process's PATH resolving to goBin, for what starts "go" by name:
// go/packages does, and os/exec looks a bare name up in the process's own PATH, not in the environment
// it is given (CommandEnv). When that finds another go, or none, goBin's directory goes first on PATH
// until load returns. Only prepending: every other name still resolves as before.
func OnPath(goBin string, load func() error) error {
	dir := binDir(goBin)
	if dir == "" {
		return load()
	}
	if done, err := asItIs(goBin, load); done {
		return err
	}
	path.Lock()
	defer path.Unlock()
	old, had := os.LookupEnv("PATH")
	os.Setenv("PATH", dir+string(os.PathListSeparator)+old)
	defer func() {
		if had {
			os.Setenv("PATH", old)
		} else {
			os.Unsetenv("PATH")
		}
	}()
	return load()
}

// asItIs runs load when the go on PATH is goBin already.
func asItIs(goBin string, load func() error) (bool, error) {
	path.RLock()
	defer path.RUnlock()
	if found, err := exec.LookPath("go"); err != nil || !sameFile(found, goBin) {
		return false, nil
	}
	return true, load()
}

// binDir is the directory of an explicit go binary, "" for none or a bare name.
func binDir(goBin string) string {
	if goBin == "" || filepath.Base(goBin) == goBin {
		return ""
	}
	return filepath.Dir(goBin)
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}
