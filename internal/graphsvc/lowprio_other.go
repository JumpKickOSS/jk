//go:build !linux

package graphsvc

// lowPriority runs f. Only Linux sets a priority per thread; elsewhere a merge runs at the
// process's priority.
func lowPriority(f func()) { f() }
