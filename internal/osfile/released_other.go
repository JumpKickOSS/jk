//go:build !linux

package osfile

import "os"

// Released does nothing: macOS starts a program that is open to write, and on Windows a child holds
// no file it was not given.
func Released(path string) {}

// ReleasedIn is Released of name under root.
func ReleasedIn(root *os.Root, name string) {}
