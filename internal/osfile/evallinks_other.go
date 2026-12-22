//go:build !windows

package osfile

import "path/filepath"

// EvalLinks is p with every link resolved; it fails when p does not exist.
func EvalLinks(p string) (string, error) { return filepath.EvalSymlinks(p) }
