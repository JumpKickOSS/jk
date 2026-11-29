//go:build !unix && !windows

package term

import "os"

const isWindows = false

func platformBootstrap()              {}
func platformRestoreCodePages()       {}
func probeNativeSize() (Window, bool) { return Window{}, false }
func startResizeWatch(func())         {}
func stopSelf() bool                  { return false }
func cancelSignals() []os.Signal      { return []os.Signal{os.Interrupt} }
func stopSignal() (os.Signal, bool)   { return nil, false }

// WindowsConsoleAttended is always true off Windows.
func WindowsConsoleAttended() bool { return true }
