//go:build windows

package daemon

import "os"

func hangup() os.Signal { return nil }

// redirectStdio does nothing on Windows: stdout and stderr keep the old log, which the roll
// renamed (a panic's trace lands in <log>.1).
func redirectStdio(*os.File) {}
