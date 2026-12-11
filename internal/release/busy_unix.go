//go:build !windows

package release

// heldOpen reports whether err is a rename refused because another process holds the file open,
// which only Windows does.
func heldOpen(error) bool { return false }
