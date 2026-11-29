package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// The quality verbs' flags reach the request as their neutral parts.
func TestQualityRequests(t *testing.T) {
	for _, c := range []struct {
		args  []string
		check func(b *protocol.BuildRequest) string
	}{
		{[]string{"audit", "--severity", "HIGH", "--vex", "out/vex.json", "--advisories", "http://127.0.0.1:9", "--as-of", "2027-01-02"}, func(b *protocol.BuildRequest) string {
			if b.Audit == nil || b.Audit.Severity != "high" || !filepath.IsAbs(b.Audit.Vex) || !strings.HasSuffix(b.Audit.Vex, filepath.Join("out", "vex.json")) ||
				b.Audit.Source != "http://127.0.0.1:9" || b.Audit.Today != "2027-01-02" {
				return "audit request"
			}
			return ""
		}},
		{[]string{"deny"}, func(b *protocol.BuildRequest) string {
			if b.Audit != nil || b.Guard != nil {
				return "deny carries no audit or guard part"
			}
			return ""
		}},
		{[]string{"guard"}, func(b *protocol.BuildRequest) string {
			if b.Guard != nil {
				return "a plain guard run has no guard part"
			}
			return ""
		}},
		{[]string{"guard", "freeze", "no-soft-reference", "-W", "legacy", "--accept-scope"}, func(b *protocol.BuildRequest) string {
			want := protocol.GuardRequest{Freeze: true, Rule: "no-soft-reference", Reason: "legacy", AcceptScope: true}
			if b.Guard == nil || !reflect.DeepEqual(*b.Guard, want) {
				return "freeze request"
			}
			return ""
		}},
		{[]string{"guard", "--schema", "forbid"}, func(b *protocol.BuildRequest) string {
			if b.Guard == nil || !b.Guard.Explain || b.Guard.Schema != "forbid" {
				return "schema request"
			}
			return ""
		}},
		{[]string{"format", "--style", "google"}, func(b *protocol.BuildRequest) string {
			if b.Format == nil || b.Format.Style != "google" {
				return "format style"
			}
			return ""
		}},
		{[]string{"test", "-T"}, func(b *protocol.BuildRequest) string {
			if b.Tests == nil || !b.Tests.Coverage || b.Tests.Debug != "" {
				return "coverage alone is a selection part"
			}
			return ""
		}},
		{[]string{"test", "-U"}, func(b *protocol.BuildRequest) string {
			if b.Tests == nil || b.Tests.Debug != "localhost:5005" {
				return "-U alone is localhost:5005"
			}
			return ""
		}},
		{[]string{"test", "--debug-jvm", "*:7000,suspend=n"}, func(b *protocol.BuildRequest) string {
			if b.Tests == nil || b.Tests.Debug != "*:7000,suspend=n" {
				return "an explicit debug address"
			}
			return ""
		}},
	} {
		h := newHarness(t, nil)
		ws := t.TempDir()
		h.c.getwd = func() (string, error) { return ws, nil }
		writeFile(t, filepath.Join(ws, "jk.toml"), "name = \"x\"\n")
		h.run(c.args...)
		if len(h.d.submits) != 1 {
			t.Errorf("%v: %d submits; stderr %s", c.args, len(h.d.submits), h.err.String())
			continue
		}
		if msg := c.check(h.d.submits[0].Build); msg != "" {
			t.Errorf("%v: %s: %+v", c.args, msg, h.d.submits[0].Build)
		}
	}
}

func TestDebugAddress(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", "localhost:5005"}, {"7000", "localhost:7000"}, {"0.0.0.0:7000", "0.0.0.0:7000"}, {",suspend=n", "localhost:5005,suspend=n"},
	} {
		if got := debugAddress(c.in); got != c.want {
			t.Errorf("debugAddress(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := debugAddress("0"); got == "localhost:0" || !strings.HasPrefix(got, "localhost:") {
		t.Errorf("port 0 is replaced by a free one: %q", got)
	}
}
