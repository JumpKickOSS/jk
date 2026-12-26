package main

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

// refusedAsOpen says whether remove's rename was refused, nothing deleted, since a program has p open.
func refusedAsOpen(err error) bool {
	var link *os.LinkError
	return errors.As(err, &link) && errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// ours: a user's temporary directory is the user's own.
func ours(fs.FileInfo) bool { return true }

// lastUse is the newest of a file's times: written, made (a copy that kept the old times), and, with
// read, read.
func lastUse(fi fs.FileInfo, read bool) time.Time {
	t := fi.ModTime()
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		if c := time.Unix(0, d.CreationTime.Nanoseconds()); c.After(t) {
			t = c
		}
		if a := time.Unix(0, d.LastAccessTime.Nanoseconds()); read && a.After(t) {
			t = a
		}
	}
	return t
}

// mountIn: a mounted volume is a reparse point here, which no walk or deletion goes through.
func mountIn(string) (string, error) { return "", nil }

// openPaths asks the Restart Manager; what it misses, the rename before a deletion is refused for.
func openPaths(root string) ([]string, error) {
	var out []string
	for _, h := range osfile.Holders(root) {
		out = append(out, h.String())
	}
	return out, nil
}
