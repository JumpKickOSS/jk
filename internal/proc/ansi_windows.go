package proc

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procWideCharToMultiByte = kernel32.NewProc("WideCharToMultiByte")

// UnreadableArg is the first of argv that a program reading its command line in the system's
// encoding (its ANSI code page, as every program not written for UTF-16 does) cannot read, since
// the encoding lacks one of its letters; "" when it reads them all.
func UnreadableArg(argv []string) string {
	const (
		utf8          = 65001
		noBestFit     = 0x400 // WC_NO_BEST_FIT_CHARS: a look-alike is not the letter
		systemDefault = 0     // CP_ACP
	)
	if windows.GetACP() == utf8 {
		return ""
	}
	for _, a := range argv {
		w, err := windows.UTF16FromString(a)
		if err != nil {
			continue
		}
		var lacks int32
		_, _, _ = procWideCharToMultiByte.Call(systemDefault, noBestFit, uintptr(unsafe.Pointer(&w[0])), uintptr(len(w)),
			0, 0, 0, uintptr(unsafe.Pointer(&lacks)))
		if lacks != 0 {
			return a
		}
	}
	return ""
}
