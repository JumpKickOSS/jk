//go:build !darwin

package proc

func darwinPressure() (uint32, bool) { return 0, false }
