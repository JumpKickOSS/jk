package main

import "os"

// exitStatus is a finished program's exit code.
func exitStatus(st *os.ProcessState) int { return st.ExitCode() }

// isInterrupt: a console's Ctrl-C reaches every process attached to it.
func isInterrupt(s os.Signal) bool { return s == os.Interrupt }

// catchBrokenPipe does nothing: a write to a closed pipe fails with an error on Windows.
func catchBrokenPipe() (stop func()) { return func() {} }
