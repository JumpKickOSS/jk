//go:build !linux && !windows

package e2e

// processTable is nil where the test does not read the process table.
func processTable() []procEntry { return nil }
