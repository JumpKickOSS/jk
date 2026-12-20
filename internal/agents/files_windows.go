package agents

import (
	"errors"
	"syscall"
)

// errorDirectory is Windows' ERROR_DIRECTORY: a path through a file where a directory belongs.
const errorDirectory syscall.Errno = 267

// isNotDir reports a path one of whose directories is a file: nothing is there.
func isNotDir(err error) bool { return errors.Is(err, errorDirectory) }
