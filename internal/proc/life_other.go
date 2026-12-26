//go:build !linux

package proc

// HoldLife is nothing here: every process of a home sees the others (Owner.Here).
func HoldLife(string) (end func(), err error) { return func() {}, nil }

// AliveIn is Alive: no owner is from elsewhere.
func (o Owner) AliveIn(string) bool { return o.Alive() }
