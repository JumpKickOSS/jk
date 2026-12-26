package javapack_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	emitted    = regexp.MustCompile(`\bemitWarning\(\s*([^,)]+),`)
	constant   = regexp.MustCompile(`static final String (\w+) = "([^"]*)"`)
	severities = regexp.MustCompile(`(?s)SEVERITIES =\s*Map\.of\((.*?)\);`)
)

// TestEveryWarningCodeHasAConsumer lists the warnings the Java side sends by a code and fails on one
// nobody takes: "no tests discovered" was once such a code, and a suite of none was green. The test
// runner's are taken by RunnerWarnings, which says each at its severity; the run notices' by the
// sink the pack host opens for a request, without which they reach only a log.
func TestEveryWarningCodeHasAConsumer(t *testing.T) {
	const consumer = "jvm/server/pack-host/src/main/java/cc/jumpkick/pack/RunnerWarnings.java"
	b, err := os.ReadFile(filepath.FromSlash(consumer))
	if err != nil {
		t.Fatal(err)
	}
	list := severities.FindStringSubmatch(string(b))
	if list == nil {
		t.Fatalf("%s has no SEVERITIES", consumer)
	}
	consumed := map[string]bool{}
	for name, code := range constants(string(b)) {
		if regexp.MustCompile(`\b` + name + `\b`).MatchString(list[1]) {
			consumed[code] = true
		}
	}

	sent := map[string]bool{}
	notices := 0
	// Where a request's and an action's notices become diagnostics of the run.
	sinks := map[string]bool{"Notices.answering(": false, "Notices.to(": false}
	err = filepath.WalkDir("jvm", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel := filepath.ToSlash(p); strings.HasSuffix(rel, "/src/test") || strings.HasSuffix(rel, "/target") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".java") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		src := string(b)
		notices += strings.Count(src, "RunNotices.warnOnce(")
		for call := range sinks {
			sinks[call] = sinks[call] || regexp.MustCompile(`(^|[^\w])`+regexp.QuoteMeta(call)).MatchString(src)
		}
		for _, m := range emitted.FindAllStringSubmatch(src, -1) {
			arg := strings.TrimSpace(m[1])
			if arg == "String code" { // the method itself
				continue
			}
			code, ok := constants(src)[arg]
			if q := strings.Trim(arg, `"`); len(q) == len(arg)-2 {
				code, ok = q, true
			}
			switch {
			case !ok:
				t.Errorf("%s: emitWarning(%s, ...): the code is no literal and no constant of the file, so nothing can check who takes it", p, arg)
			case !consumed[code]:
				t.Errorf("%s: nobody takes the warning code %q: name it in SEVERITIES of %s and decide there what it does to the run", p, code, consumer)
			}
			sent[code] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) == 0 || notices == 0 {
		t.Fatalf("found %d codes and %d run notices: the test is not looking at the emitters", len(sent), notices)
	}
	for code := range consumed {
		if !sent[code] {
			t.Errorf("%s takes the warning code %q, which nothing sends", consumer, code)
		}
	}
	for call, made := range sinks {
		if !made {
			t.Errorf("%d run notices (RunNotices.warnOnce) and nothing calls %s...): they reach no person and no agent", notices, call)
		}
	}
}

// constants is the string constants of a Java source, by name.
func constants(src string) map[string]string {
	out := map[string]string{}
	for _, m := range constant.FindAllStringSubmatch(src, -1) {
		out[m[1]] = m[2]
	}
	return out
}
