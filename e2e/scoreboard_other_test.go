//go:build !linux

package e2e

// markedPIDs finds no process outside Linux: the scoreboard's peaks are Linux's.
func markedPIDs(markers []string) []int { return nil }

// procName is unknown outside Linux.
func procName(pid int) string { return "?" }

func procCmdline(pid int) string { return "" }

func procPPID(pid int) int { return 0 }
