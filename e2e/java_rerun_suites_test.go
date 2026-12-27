package e2e

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The call a red run gives for its failed tests runs exactly them, whatever suites the run chose: a
// selection finds a test only in the suites its run is of. Each command is run as printed; the build
// tool's call names its suites too.
func TestJavaRerunFindsTheRunsSuites(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	class := func(suite, name, red, green string) {
		writeFile(t, filepath.Join(dir, "src", suite, "java/com/example", name+".java"), fmt.Sprintf(`package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class %s {
    @Test
    void %s() {
        assertEquals(1, 2);
    }

    @Test
    void %s() {
        assertEquals(1, 1);
    }
}
`, name, red, green))
	}
	class("test", "UnitTest", "unitRed", "unitGreen")
	class("integration", "WholeTest", "wholeRed", "wholeGreen")
	const (
		unit  = "com.example.UnitTest#unitRed()"
		whole = "com.example.WholeTest#wholeRed()"
	)
	if r := firstJavaBuild(t, e, dir, "test", "-s", "integration"); r.code != 4 {
		t.Fatalf("test -s integration: want exit 4 (tests failed): %s", r)
	}
	for _, tc := range []struct {
		flags string // the run's choice of suites
		tests string // its failed tests
	}{
		{"-s integration", whole},
		{"-s test,integration", unit + "," + whole},
		{"-A", unit + "," + whole},
		{"-g", unit + "," + whole},
	} {
		r := e.jk(dir, append([]string{"-O", "jsonl", "test"}, strings.Fields(tc.flags)...)...)
		rerun := jobj(outcomeOf(t, r.stdout)["rerun"])
		command := fmt.Sprint(rerun["command"])
		words := shellFields(t, command)
		want := strings.Split(tc.tests, ",")
		if r.code != 4 || !strings.HasPrefix(command, "jk test "+tc.flags+" -S ") || !sameWords(strings.Split(words[len(words)-1], ","), want) {
			t.Errorf("jk test %s: want a command of its suites and %v, got %q: %s", tc.flags, want, command, r)
			continue
		}
		r = e.jk(dir, append([]string{"-O", "jsonl"}, words[1:]...)...)
		var ran []string
		for _, id := range want {
			ran = append(ran, strings.Replace(id, "#", " ", 1)+" failed")
		}
		if got := casesIn(t, r.stdout); r.code != 4 || !sameWords(got, ran) {
			t.Errorf("%s ran %v, want %v: %s", command, got, ran, r)
		}
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "test", "suites": []string{"integration"}})
	if want := `build(kind=test, tests=["` + whole + `"], suites=["integration"])`; !strings.Contains(text, want) {
		t.Errorf("MCP verdict lacks %q:\n%s", want, text)
	}
	text, _ = c.tool("build", map[string]any{"kind": "test", "tests": []string{whole}, "suites": []string{"integration"}})
	if !strings.Contains(text, "1 failed") || !strings.Contains(text, "wholeRed") {
		t.Errorf("the build tool's call did not run the failed test:\n%s", text)
	}
}

// sameWords reports whether a and b hold the same strings, in any order.
func sameWords(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
