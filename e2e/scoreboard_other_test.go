//go:build !linux

package e2e

// markedPIDs finds no process outside Linux: the scoreboard's peaks are Linux's.
func markedPIDs(markers []string) []int { return nil }
