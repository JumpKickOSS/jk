//go:build !windows

package osfile

import "path/filepath"

// evalLinks is p with every link resolved; it fails when p does not exist.
func evalLinks(p string) (string, error) { return filepath.EvalSymlinks(p) }

// foreignVolume is false: one tree, no volumes.
func foreignVolume(root, p string) bool { return false }
