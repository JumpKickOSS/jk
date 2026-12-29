package testjson

import (
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Subtests whose names a mask made one stay apart: each has its outcome, and the one that failed its reason.
func TestMaskedNamesStayApart(t *testing.T) {
	const m = "T/***"
	run := func(name string) string { return fmt.Sprintf(`{"Action":"run","Package":"p","Test":%q}`, name) }
	is := func(action, name string) string {
		return fmt.Sprintf(`{"Action":%q,"Package":"p","Test":%q,"Elapsed":0}`, action, name)
	}
	says := func(name, line, kind string) string {
		return fmt.Sprintf(`{"Action":"output","Package":"p","Test":%q,"Output":%q,"OutputType":%q}`, name, line+"\n", kind)
	}
	failed := says(m, "    a_test.go:4: got 1, want 2", "error")
	for _, tc := range []struct {
		name   string
		stream []string
		want   string // each case, its outcome and message
	}{
		{"the first fails", []string{run("T"), run(m), failed, is("fail", m), run(m), is("pass", m), is("fail", "T")},
			"T/*** failed got 1, want 2; T/*** (2) passed"},
		{"the second fails", []string{run("T"), run(m), is("pass", m), run(m), failed, is("fail", m), run(m), is("skip", m), is("fail", "T")},
			"T/*** passed; T/*** (2) failed got 1, want 2; T/*** (3) skipped"},
		{"with subtests", []string{run("T"), run(m), run(m + "/in"), is("pass", m+"/in"), is("pass", m), run(m), run(m + "/in"),
			strings.ReplaceAll(failed, m, m+"/in"), is("fail", m+"/in"), is("fail", m), is("fail", "T")},
			"T/***/in passed; T/*** (2)/in failed got 1, want 2"},
		{"in parallel, one after the other", []string{run("T"), run(m), is("pause", m), run(m), is("pause", m),
			is("cont", m), says(m, "    a_test.go:4: log", ""), is("pass", m), is("cont", m), failed, is("fail", m), is("fail", "T")},
			"T/*** failed got 1, want 2; T/*** (2) passed"},
		{"in parallel, at once", []string{run("T"), run(m), is("pause", m), run(m), is("pause", m),
			is("cont", m), failed, is("cont", m), is("pass", m), is("fail", m), is("fail", "T")},
			"T/*** passed; T/*** (2) failed got 1, want 2"},
		{"no mask: -count=2 runs one test twice", []string{run("T"), is("pass", "T"), run("T"), is("pass", "T")}, "T passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Parse(strings.NewReader(strings.Join(append(tc.stream, `{"Action":"fail","Package":"p","Elapsed":0}`), "\n")), "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range res.Cases {
				s := strings.Join(append(c.Test.Container[1:], c.Test.Case), "/") + " " + string(c.Outcome)
				if c.Outcome == protocol.TestFailed {
					s += " " + c.Message
				}
				got = append(got, s)
			}
			if s := strings.Join(got, "; "); s != tc.want {
				t.Errorf("got  %s\nwant %s", s, tc.want)
			}
		})
	}
}
