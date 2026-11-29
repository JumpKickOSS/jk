//go:build !linux && !darwin && !windows

package proc

import "errors"

// ReadHostMemory is unknown on this OS.
func ReadHostMemory() HostMemory { return HostMemory{Total: -1, Available: -1} }

// LiveRSS is unsupported on this OS.
type LiveRSS struct{}

// TreeRSS is unsupported on this OS.
func (LiveRSS) TreeRSS(int) (int64, error) { return -1, errors.ErrUnsupported }
