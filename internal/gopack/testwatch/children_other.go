//go:build !linux && !darwin && !windows

package testwatch

import "errors"

// children: this platform's process table is not read, so a hung package ends the whole run.
func children(int) ([]child, error) {
	return nil, errors.New("process table not read on this platform")
}
