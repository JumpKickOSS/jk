//go:build !windows

package proc

import "os"

func commandLine() string { return "" }

func systemSplit() []string { return os.Args }
