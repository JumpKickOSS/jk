//go:build !windows

package osfile

func longPath(p string) string { return p }

func shortPath(p string) string { return p }
