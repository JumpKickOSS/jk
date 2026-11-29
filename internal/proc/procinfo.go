package proc

import "time"

// startSlack is how far apart two readings of one process's start instant may be and still name
// the same process: both sides read the same clock, rounded differently (Linux reports whole
// clock ticks since a boot time given in whole seconds).
const startSlack = 5 * time.Second

// pidMax bounds the process ids this package will signal. OS process ids are 32-bit.
const pidMax = 1<<32 - 1

// Owner names one process: its pid and the instant it started (Unix milliseconds), so a pid the OS
// has handed to a later process is not mistaken for the one recorded. StartMillis is 0 when the OS
// did not say.
type Owner struct {
	PID         int
	StartMillis int64
}

// CurrentOwner is this process.
func CurrentOwner() Owner { return OwnerOf(selfPID()) }

// OwnerOf reads pid's start instant now.
func OwnerOf(pid int) Owner {
	o := Owner{PID: pid}
	if t, ok := ProcessStart(pid); ok {
		o.StartMillis = t.UnixMilli()
	}
	return o
}

// Alive reports whether a process with o's pid runs and, when o records a start instant and the OS
// reports one, started then.
func (o Owner) Alive() bool {
	if o.PID <= 0 || o.PID > pidMax || !ProcessAlive(o.PID) {
		return false
	}
	if o.StartMillis <= 0 {
		return true
	}
	t, ok := ProcessStart(o.PID)
	if !ok {
		return true
	}
	return absDur(time.Duration(t.UnixMilli()-o.StartMillis)*time.Millisecond) <= startSlack
}

// running reports whether o still names the process it recorded; unlike Alive, an unknown start
// instant is not enough to act on.
func (o Owner) running() bool {
	if o.StartMillis <= 0 || o.PID <= 0 || o.PID > pidMax || !ProcessAlive(o.PID) {
		return false
	}
	t, ok := ProcessStart(o.PID)
	return ok && absDur(time.Duration(t.UnixMilli()-o.StartMillis)*time.Millisecond) <= startSlack
}

// StopOwner kills o and, where the OS allows, what it started, when o still names the process it
// recorded. It never signals this process. True when a kill was sent.
func StopOwner(o Owner) bool {
	if o.PID == selfPID() || !o.running() {
		return false
	}
	return killTree(o.PID) == nil
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
