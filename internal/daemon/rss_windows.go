package daemon

import (
	"os"

	"jumpkick.build/jk/internal/proc"
)

// selfRSS is this process's working set in bytes; -1 when unreadable.
func selfRSS() int64 {
	v, err := proc.LiveRSS{}.TreeRSS(os.Getpid())
	if err != nil {
		return -1
	}
	return v
}
