package proc

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestUnreadableArg(t *testing.T) {
	if acp := windows.GetACP(); acp != 1252 {
		t.Skipf("the cases are code page 1252's; this Windows has %d", acp)
	}
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{`C:\jdk\bin\x.exe`, "-v"}, ""},
		{[]string{`C:\Jörg\x.exe`, "€"}, ""},
		{[]string{"x.exe", `C:\日本\a`, `C:\語`}, `C:\日本\a`},
		{[]string{"x.exe", "Ā"}, "Ā"}, // which best fit would read as A
	} {
		if got := UnreadableArg(c.argv); got != c.want {
			t.Errorf("UnreadableArg(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
}
