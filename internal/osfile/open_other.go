//go:build !windows

package osfile

import (
	"io/fs"
	"os"
)

func openFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}

func rename(src, dst string) error { return os.Rename(src, dst) }
