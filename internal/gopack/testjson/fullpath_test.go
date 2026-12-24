package testjson

import (
	"strings"
	"testing"
)

// TestFullPaths: go test -fullpath's lines are read whatever their path holds: a drive, a space.
// The case's output has them as go test alone prints them, and what follows a message's first
// line stays as the test wrote it.
func TestFullPaths(t *testing.T) {
	for _, file := range []string{`/w/a/x_test.go`, `/my work/a/x_test.go`, `C:/w/a/x_test.go`, `C:\\my work\\a\\x_test.go`, `/w:1/a/x_test.go`} {
		t.Run(file, func(t *testing.T) {
			stream := `{"Action":"run","Package":"p","Test":"TestR"}
{"Action":"output","Package":"p","Test":"TestR","Output":"    FILE:12: bad thing\n"}
{"Action":"output","Package":"p","Test":"TestR","Output":"        in /w/b.go here\n"}
{"Action":"fail","Package":"p","Test":"TestR"}
{"Action":"fail","Package":"p"}
`
			r, err := Parse(strings.NewReader(strings.ReplaceAll(stream, "FILE", file)), nil)
			if err != nil {
				t.Fatal(err)
			}
			c := r.Cases[0]
			if want := strings.ReplaceAll(file, `\\`, `\`); c.Location == nil || c.Location.File != want || c.Location.Line != 12 {
				t.Errorf("located at %+v, want %s:12", c.Location, want)
			}
			if want := "bad thing\nin /w/b.go here"; c.Message != want {
				t.Errorf("message %q, want %q", c.Message, want)
			}
			if want := "    x_test.go:12: bad thing\n        in /w/b.go here"; c.Output != want {
				t.Errorf("output %q, want %q", c.Output, want)
			}
		})
	}
}
