//go:build !linux

package cas

// syncFS has no single call here; the caller syncs file by file.
func syncFS(string) (bool, error) { return false, nil }
