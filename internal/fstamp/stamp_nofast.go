//go:build !windows

package fstamp

import "io/fs"

// statFast is the platform's one-call stat and stamp; none here (os.Stat carries everything).
func statFast(string) (Stamp, fs.FileInfo, bool) { return Stamp{}, nil, false }
