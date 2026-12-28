package main

import (
	"slices"
	"testing"
)

// A program is given a character set that spells its arguments where the caller's locale has none.
func TestReadableLocale(t *testing.T) {
	accented := []string{"/opt/rt/bin/app", "-x", "/home/Jörg/p/target/p.bin"}
	for _, c := range []struct {
		name string
		argv []string
		env  []string
		want string // the variable added, "" for none
	}{
		{"no locale", accented, []string{"PATH=/bin"}, "LC_CTYPE=C.UTF-8"},
		{"an empty one", accented, []string{"LC_ALL=", "LANG="}, "LC_CTYPE=C.UTF-8"},
		{"C", accented, []string{"LANG=C"}, "LC_CTYPE=C.UTF-8"},
		{"POSIX for all", accented, []string{"LC_ALL=POSIX", "LANG=de_DE.UTF-8"}, "LC_ALL=C.UTF-8"},
		{"a language", accented, []string{"LANG=de_DE.UTF-8"}, ""},
		{"a character set over C", accented, []string{"LANG=C", "LC_CTYPE=en_US.UTF-8"}, ""},
		{"an older character set", accented, []string{"LANG=de_DE.ISO-8859-1"}, ""},
		{"ASCII arguments", []string{"/opt/app"}, []string{"LANG=C"}, ""},
	} {
		want := c.env
		if c.want != "" {
			want = append(slices.Clone(c.env), c.want)
		}
		if got := readableLocale(c.argv, c.env); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", c.name, got, want)
		}
	}
}
