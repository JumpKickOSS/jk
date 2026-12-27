//go:build !windows

package proc

// UnreadableArg is the first of argv that a program reading its command line in the system's
// encoding cannot read; always "" here, where a program is handed the bytes.
func UnreadableArg([]string) string { return "" }
