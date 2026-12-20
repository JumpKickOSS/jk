//go:build !windows

package main

import (
	"os"
	"syscall"
)

// runHome replaces this process with the home's jk exe, given argv (argv[0] kept) and this
// process's environment: it returns only when that fails.
func runHome(exe string, argv []string) (int, error) {
	return 0, syscall.Exec(exe, argv, os.Environ())
}
