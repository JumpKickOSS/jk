//go:build !windows

package osfiletest

import "testing"

// Share lets everyone who logs in to the machine change what is made in dir, as a folder outside a
// user's profile does on Windows; elsewhere a file's own mode says who may.
func Share(testing.TB, string) {}
