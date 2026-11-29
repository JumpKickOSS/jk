package cas

import (
	"os"

	"golang.org/x/sys/unix"
)

// syncFS flushes the filesystem holding path in one call.
func syncFS(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return true, err
	}
	defer f.Close()
	return true, unix.Syncfs(int(f.Fd()))
}
