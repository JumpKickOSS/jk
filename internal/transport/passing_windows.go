package transport

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// passing are the reasons an accept fails for that pass (passes): Winsock's own, as syscall's EMFILE
// and the like are numbers of Go's that Windows never answers.
var passing = []syscall.Errno{windows.WSAEMFILE, windows.WSAENOBUFS, windows.WSAECONNABORTED, windows.WSAECONNRESET, windows.ERROR_NOT_ENOUGH_MEMORY}
