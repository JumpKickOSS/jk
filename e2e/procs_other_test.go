//go:build !linux

package e2e

// markedPIDs finds no process outside Linux (it reads /proc).
func markedPIDs(markers []string) []int { return nil }

func procCmdline(pid int) string { return "" }

func isDaemon(pid int) bool { return false }
