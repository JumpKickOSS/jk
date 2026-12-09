package tui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/protocol"
)

// What each of a console's audiences gets of a verb's lines, hints, warnings, failures and
// diagnostics: a person sees each in its form (an info diagnostic only under verbose), -q drops
// the hints and nothing else, and -O jsonl gets every one as a record on stdout, the info
// diagnostic and the hints included, with nothing on stderr.
func TestConsoleAudiences(t *testing.T) {
	info := protocol.Diagnostic{Severity: protocol.SeverityInfo, Message: "a lock was written"}
	warn := protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "a key is ignored"}
	say := func(c *Console, verbose bool) {
		c.Out("the answer")
		c.Hint("a hint")
		c.ErrHint("a hint on stderr")
		c.Warn("Verb", "act on this")
		c.Diagnostic(info, verbose)
		c.Diagnostic(warn, verbose)
		c.Fail("Verb", "it failed")
		c.Close()
	}
	for _, tc := range []struct {
		name           string
		quiet, verbose bool
		want, absent   []string
	}{
		{name: "plain", want: []string{"the answer\n", "  note: a hint\n", "  note: a hint on stderr\n", "jk: ! Verb > act on this\n",
			"warning: ", "a key is ignored", "jk: ! Verb > it failed\n"}, absent: []string{"a lock was written"}},
		{name: "verbose", verbose: true, want: []string{"a lock was written", "  note: a hint\n"}},
		{name: "quiet", quiet: true, want: []string{"the answer\n", "act on this", "a key is ignored", "it failed"},
			absent: []string{"note:", "a lock was written"}},
	} {
		var out, errb bytes.Buffer
		c := NewConsole(&out, &errb, Plain, Plain)
		if tc.quiet {
			c.Quiet()
		}
		say(c, tc.verbose)
		got := out.String() + errb.String()
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: lacks %q:\n%s", tc.name, w, got)
			}
		}
		for _, w := range tc.absent {
			if strings.Contains(got, w) {
				t.Errorf("%s: holds %q:\n%s", tc.name, w, got)
			}
		}
	}

	var out, errb bytes.Buffer
	c := NewConsole(&out, &errb, Plain, Plain)
	c.Quiet() // -q changes nothing for an agent
	c.Machine(output.NewPrinter(&out))
	say(c, false)
	if errb.Len() > 0 {
		t.Errorf("stderr under Machine: %q", errb.String())
	}
	var types []string
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(l), &rec); err != nil {
			t.Fatalf("not a record: %q", l)
		}
		types = append(types, rec["type"].(string))
	}
	if strings.Join(types, " ") != "message hint hint warning diagnostic diagnostic error" {
		t.Errorf("records %v:\n%s", types, out.String())
	}
	for _, w := range []string{`"text":"the answer"`, `"stream":"out"`, `"message":"a lock was written"`, `"title":"Verb","message":"it failed"`} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("records lack %s:\n%s", w, out.String())
		}
	}
}
