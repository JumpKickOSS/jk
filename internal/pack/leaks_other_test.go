//go:build !linux

package pack

// toyProcesses is not looked for outside Linux (leaks_linux_test.go); Windows finds a process
// left running when it cannot remove the test's directory under it.
func toyProcesses(string) []int { return nil }
