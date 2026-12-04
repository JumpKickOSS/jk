//go:build !windows

package e2e

// shortPath is p: only Windows has 8.3 short names.
func shortPath(p string) string { return p }
