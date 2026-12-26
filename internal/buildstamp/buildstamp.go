// Package buildstamp names the build this executable is: a client and a daemon compare their stamps
// to tell whether they are the same build.
package buildstamp

import "runtime/debug"

// revisionDigits is how much of the revision a stamp carries.
const revisionDigits = 12

// Commit is the revision the executable was built from: twelve hex digits, "+dirty" when the tree
// had changes; "" when the build recorded none.
func Commit() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return commit(bi.Settings)
}

func commit(settings []debug.BuildSetting) string {
	rev, dirty := "", false
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if len(rev) > revisionDigits {
		rev = rev[:revisionDigits]
	}
	if rev != "" && dirty {
		rev += "+dirty"
	}
	return rev
}
