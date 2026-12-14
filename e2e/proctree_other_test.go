//go:build !linux && !windows

package e2e

import "time"

// processTable is nil where the test does not read the process table.
func processTable() ([]procEntry, time.Time) { return nil, time.Time{} }
