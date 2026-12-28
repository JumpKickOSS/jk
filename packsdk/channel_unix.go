//go:build !windows

package packsdk

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// openChannelFile opens the channel's file name. A descriptor jkd left open is taken as it is, and
// closed in the processes this one starts.
func openChannelFile(name string, flag int) (*os.File, error) {
	if n, err := strconv.Atoi(strings.TrimPrefix(name, "/dev/fd/")); err == nil {
		syscall.CloseOnExec(n)
		return os.NewFile(uintptr(n), name), nil
	}
	return os.OpenFile(name, flag, 0)
}
