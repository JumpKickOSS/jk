//go:build !windows

package agents

import (
	"errors"
	"syscall"
)

// isNotDir reports a path one of whose directories is a file: nothing is there.
func isNotDir(err error) bool { return errors.Is(err, syscall.ENOTDIR) }
