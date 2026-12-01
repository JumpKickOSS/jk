//go:build windows

package trust

import "os"

// private is not checked on Windows: the home's ACLs are the profile's (untested).
func private(os.FileInfo, string) error { return nil }
