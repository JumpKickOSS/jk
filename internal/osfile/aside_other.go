//go:build !windows

package osfile

// refusedAsHeld: an open file never blocks a rename here.
func refusedAsHeld(error) bool { return false }

func holders(string) []Holder { return nil }
