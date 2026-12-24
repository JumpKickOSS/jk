package junit

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name   string
		doc    string
		suites []string // names, nested ones as parent/child
		err    string
	}{
		{"a lone testsuite (Surefire, Gradle)", `<?xml version="1.0"?><testsuite name="a.BTest"><testcase name="x"/></testsuite>`, []string{"a.BTest"}, ""},
		{"testsuites (Vitest)", `<testsuites><testsuite name="one"/><testsuite name="two"/></testsuites>`, []string{"one", "two"}, ""},
		{"nested (node --test)", `<testsuites><testsuite name="file"><testsuite name="describe"/></testsuite></testsuites>`, []string{"file", "file/describe"}, ""},
		{"cases outside any suite, grouped by file (node --test)", `<testsuites><testcase name="a" file="/p/x.test.mjs"/><testsuite name="describe"><testcase name="c"/></testsuite><testcase name="b" file="/p/y.test.mjs"/><testcase name="d" file="/p/x.test.mjs"/></testsuites>`,
			[]string{"/p/x.test.mjs", "/p/y.test.mjs", "describe"}, ""},
		{"another root", `<report/>`, nil, "root element <report>"},
		{"empty", ``, nil, "no <testsuite>"},
		{"malformed", `<testsuite name="x"><testcase>`, nil, "XML syntax error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Parse([]byte(c.doc))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("error %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			var walk func(prefix string, ss []Suite)
			walk = func(prefix string, ss []Suite) {
				for _, s := range ss {
					names = append(names, prefix+s.Name)
					walk(prefix+s.Name+"/", s.Suites)
				}
			}
			walk("", got)
			if !slices.Equal(names, c.suites) {
				t.Errorf("suites %v, want %v", names, c.suites)
			}
		})
	}
}

func TestMillis(t *testing.T) {
	for in, want := range map[string]int64{"0.031": 31, "1,005": 1005, "1,234.5": 1234500, " 2 ": 2000, "": 0, "x": 0, "-1": 0, "0.0005": 1} {
		if got := Millis(in); got != want {
			t.Errorf("Millis(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestAdd(t *testing.T) {
	suites, err := Parse([]byte(`<testsuite name="com.acme.GreeterTest" time="0.031">
  <testcase name="greets()" classname="com.acme.GreeterTest" time="0.012"/>
  <testcase name="fails()" classname="com.acme.GreeterTest" time="1,005">
    <failure message="" type="java.lang.AssertionError">java.lang.AssertionError: boom
	at com.acme.GreeterTest.fails(GreeterTest.java:17)</failure>
  </testcase>
  <testcase name="broken()" classname="com.acme.GreeterTest"><error message="npe" type="java.lang.NullPointerException"/></testcase>
  <testcase name="later()" classname="com.acme.GreeterTest"><skipped/></testcase>
  <testcase name="flaky()" classname="com.acme.GreeterTest"><flakyFailure message="once"/><flakyFailure message="twice"/></testcase>
</testsuite>`))
	if err != nil {
		t.Fatal(err)
	}
	var out protocol.CollectResult
	located := 0
	Add(&out, []string{"core"}, suites[0], Options{
		CaseName: func(n string) string { return strings.TrimSuffix(n, "()") },
		Locate: func(c Case, _ []string, stack string) *protocol.Location {
			located++
			if c.Classname != "com.acme.GreeterTest" {
				t.Errorf("located case %+v", c)
			}
			return &protocol.Location{File: "GreeterTest.java", Line: 17}
		},
	})
	if len(out.Containers) != 1 {
		t.Fatalf("containers %+v", out.Containers)
	}
	c := out.Containers[0]
	if !slices.Equal(c.Container, []string{"core", "com.acme.GreeterTest"}) || c.Tests != 5 || c.Failed != 2 || c.Skipped != 1 || c.DurationMs != 31 {
		t.Errorf("container %+v", c)
	}
	var got []string
	for _, r := range out.Cases {
		got = append(got, r.Test.Case+"="+string(r.Outcome))
	}
	if want := []string{"greets=passed", "fails=failed", "broken=failed", "later=skipped", "flaky=passed"}; !slices.Equal(got, want) {
		t.Errorf("cases %v, want %v", got, want)
	}
	if f := out.Cases[1]; f.Message != "java.lang.AssertionError: boom" || f.Exception != "java.lang.AssertionError" || f.Location == nil || f.DurationMs != 1005 {
		t.Errorf("a failure with no message takes the stack's first line: %+v", f)
	}
	if e := out.Cases[2]; e.Message != "npe" || e.Exception != "java.lang.NullPointerException" {
		t.Errorf("an error: %+v", e)
	}
	if out.Cases[4].Attempt != 3 {
		t.Errorf("a test passing on its third attempt: attempt %d", out.Cases[4].Attempt)
	}
	if located != 2 {
		t.Errorf("Locate ran %d times, want once per failed case (2)", located)
	}
}
