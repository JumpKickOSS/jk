package daemoncmd

import "time"

// Test releases: the e2e tests build release binaries with build tags that change these (the
// jk*_test hooks files); a release build has no such tag, so nothing here reads the environment.
var (
	// updateEveryFixed, when it returns more than 0, replaces the update's delays and interval
	// and drops the jitter (build tag jke2e).
	updateEveryFixed = func() time.Duration { return 0 }
	// refuseStart makes the daemon refuse to start (build tag jkfailstart): a release whose daemon
	// cannot start, for the trial's end-to-end test.
	refuseStart = false
)
