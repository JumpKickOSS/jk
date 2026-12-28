package gopack

import (
	"encoding/json"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestCoverage(t *testing.T) {
	for _, c := range []struct {
		name, profile   string
		covered, missed int64
		says            string // in the message, or in the error
		bad             bool
	}{
		{name: "statements run and not", profile: "mode: set\nm/a.go:3.20,5.2 3 1\nm/a.go:7.20,9.2 1 0\n", covered: 3, missed: 1, says: "statements 75.0%"},
		{name: "a block two test binaries report counts once", profile: "mode: count\nm/a.go:3.20,5.2 2 0\nm/a.go:3.20,5.2 2 7\nm/a.go:3.20,5.2 2 0\n", covered: 2, says: "statements 100.0%"},
		{name: "a file name with a space", profile: "mode: atomic\r\nm/a b.go:3.20,5.2 2 0\r\n", missed: 2, says: "statements 0.0%"},
		{name: "no statement", profile: "mode: set\n", says: "statements 100.0%"},
		{name: "cut short", profile: "mode: set\nm/a.go:3.20\n", says: "line 2", bad: true},
		{name: "no count", profile: "m/a.go:3.20,5.2 x 1\n", says: "line 1", bad: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, err := coverage([]byte(c.profile), "out/coverage.out")
			if c.bad {
				if err == nil || !strings.Contains(err.Error(), c.says) {
					t.Fatalf("%v, want %q", err, c.says)
				}
				return
			}
			var f protocol.Finding
			if err != nil || json.Unmarshal(d.Data, &f) != nil {
				t.Fatal(err, string(d.Data))
			}
			if f.Kind != "coverage" || f.Covered != c.covered || f.Missed != c.missed || f.Report != "out/coverage.out" {
				t.Errorf("%+v", f)
			}
			if d.Code != "coverage" || d.Severity != protocol.SeverityNotice || !strings.Contains(d.Message, c.says) || !strings.HasSuffix(d.Message, "out/coverage.out") {
				t.Errorf("%+v", d)
			}
		})
	}
}
