package release

import (
	"errors"

	"golang.org/x/sys/windows"
)

// heldOpen reports whether err is Windows refusing a rename because another process holds the
// file open without sharing delete: a scanner reading an executable just written does, briefly.
func heldOpen(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
