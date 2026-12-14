package javapack_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// A second test class: tagged slow, which the fixture's [test.suites.slow] claims, so the default
// suite leaves it out and `-s slow` runs it alone.
const fixtureSlowTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

@Tag("slow")
class SlowTest {
    @Test
    void slowly() {
        assertEquals(2, 1 + 1);
    }
}
`

// A test that passes only under the ci profile, whose jvm-args set the property.
const fixtureProfileTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

@Tag("profiled")
class ProfileTest {
    @Test
    void underCi() {
        assertEquals("ci", System.getProperty("greeting.mode"));
    }
}
`

const selectionToml = fixtureToml + `
[test.suites.slow]
tags = ["slow"]

[test.suites.profiled]
tags = ["profiled"]
explicit = true

[profiles.ci.java]
jvm-args = ["-Dgreeting.mode=ci"]
`

func selectionFixture(t *testing.T) string {
	t.Helper()
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), selectionToml)
	write(t, filepath.Join(dir, "src/test/java/com/example/SlowTest.java"), fixtureSlowTest)
	write(t, filepath.Join(dir, "src/test/java/com/example/ProfileTest.java"), fixtureProfileTest)
	return dir
}

// ran is the cases a build reported, as Class#case (the outermost container's simple name).
func ran(b *builder) []string {
	var out []string
	for _, c := range b.cases() {
		cls := c.Test.Container[0]
		cls = cls[strings.LastIndex(cls, ".")+1:]
		out = append(out, cls+"#"+c.Test.Case+"="+string(c.Outcome))
	}
	slices.Sort(out)
	return out
}

// TestJavaSelection proves the Java pack runs what a request selects, as `jk test` did: a method,
// a package, a suite, an explicit suite under a profile; that each selection is keyed apart from
// the default suite; and that a class, package, suite or profile nothing declares is an error, not
// a green run. The flags a person writes (-S Class#method, -I and -E tags, -g, -p) are e2e's
// TestJavaTestSelection and the guard tests'. (The plan's appliedTests answer is checked by jkd
// itself, on branch plan-cache.)
func TestJavaSelection(t *testing.T) {
	f := setup(t)
	dir := selectionFixture(t)
	b := newBuilder(t, f, dir)
	b.verb = "test"

	steps := []struct {
		name string
		sel  *protocol.TestSelection
		prof string
		want []string
		did  map[string]string
	}{
		{"default suite", nil, "", []string{"GreeterTest#greets()=passed", "GreeterTest#greetsNobody()=passed"},
			map[string]string{"test": "ran"}},
		{"a method of a class", &protocol.TestSelection{Containers: []string{"GreeterTest"}, Cases: []string{"greets"}}, "",
			[]string{"GreeterTest#greets()=passed"}, map[string]string{"test": "ran"}},
		// A package alone is its own top-level classes (JK-H2GB6: guava's com.google.common.base matched
		// none), in the selected suite: SlowTest stays the slow suite's.
		{"a package", &protocol.TestSelection{Containers: []string{"com.example"}}, "",
			[]string{"GreeterTest#greets()=passed", "GreeterTest#greetsNobody()=passed"}, map[string]string{"test": "ran"}},
		{"a suite by name", &protocol.TestSelection{Suites: []string{"slow"}}, "",
			[]string{"SlowTest#slowly()=passed"}, map[string]string{"test": "ran"}},
		{"the default suite again is a hit", nil, "",
			[]string{"GreeterTest#greets()=passed", "GreeterTest#greetsNobody()=passed"}, map[string]string{"test": "cached"}},
		{"the method again is a hit", &protocol.TestSelection{Containers: []string{"GreeterTest"}, Cases: []string{"greets"}}, "",
			[]string{"GreeterTest#greets()=passed"}, map[string]string{"test": "cached"}},
		{"an explicit suite under a profile", &protocol.TestSelection{Suites: []string{"profiled"}}, "ci",
			[]string{"ProfileTest#underCi()=passed"}, map[string]string{"test": "ran"}},
		{"the explicit suite without the profile fails", &protocol.TestSelection{Suites: []string{"profiled"}}, "",
			[]string{"ProfileTest#underCi()=failed"}, map[string]string{"test": "failed"}},
	}
	for _, s := range steps {
		b.request = &protocol.BuildRequest{Tests: s.sel, Profile: s.prof}
		did, _ := b.build()
		if got := ran(b); !slices.Equal(got, s.want) {
			t.Errorf("%s: ran %v, want %v", s.name, got, s.want)
		}
		expect(t, s.name, did, s.did)
	}

	for _, bad := range []struct {
		name string
		req  *protocol.BuildRequest
		code string
	}{
		{"a class nothing declares", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"NoSuchTest"}}}, "no-tests-matched"},
		{"a package no test class is in", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"com.example.nosuch"}}}, "no-tests-matched"},
		{"a profile nothing declares", &protocol.BuildRequest{Profile: "nosuch"}, "java:profile"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		_, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "test", Request: bad.req, Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock})
		cancel()
		var pe *pack.PlanError
		if !errors.As(err, &pe) {
			t.Errorf("%s: plan error %v, want a plan error with %s", bad.name, err, bad.code)
			continue
		}
		found := false
		for _, dg := range pe.Diagnostics {
			if dg.Code == bad.code {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: diagnostics %+v, want code %s", bad.name, pe.Diagnostics, bad.code)
		}
	}

	// A suite no member has is the answer's unknownSuites, with the suites the member has: jkd
	// refuses the job in every pack's words (pipeline.unknownSuites).
	for _, c := range []struct {
		name   string
		suites []string
		want   []string
	}{
		{"a suite nothing has", []string{"nosuch"}, []string{"nosuch"}},
		{"a test class asked as a suite, beside a suite it has", []string{"slow", "GreeterTest"}, []string{"GreeterTest"}},
		{"a suite it has", []string{"slow"}, nil},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		plan, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "test", Request: &protocol.BuildRequest{Tests: &protocol.TestSelection{Suites: c.suites}},
			Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock})
		cancel()
		if err != nil {
			t.Errorf("%s: plan: %v", c.name, err)
			continue
		}
		if !slices.Equal(plan.UnknownSuites, c.want) {
			t.Errorf("%s: unknown suites %v, want %v", c.name, plan.UnknownSuites, c.want)
		}
		if len(c.want) > 0 && (!slices.Contains(plan.Suites, "slow") || !slices.Contains(plan.Suites, "test")) {
			t.Errorf("%s: suites %v, want the member's (slow, test, …)", c.name, plan.Suites)
		}
	}
}

// TestJavaDefaultSuiteLeavesClaimedClasses proves a plain test run leaves out the classes a
// declared suite claims by name, as Surefire leaves Failsafe's *IT to the integration phase (JK-Z12DX:
// gson's ShrinkingIT and OSGiManifestIT ran in the default suite though the import declared them
// an integration suite), and that the suite asked by name runs them.
func TestJavaDefaultSuiteLeavesClaimedClasses(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+`
[java.test.suites.integration]
classes = ["IT*", "*IT", "*ITCase"]
`)
	write(t, filepath.Join(dir, "src/test/java/com/example/GreeterIT.java"), strings.ReplaceAll(fixtureSlowTest, "class SlowTest", "class GreeterIT"))
	b := newBuilder(t, f, dir)
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	b.build()
	if got, want := ran(b), []string{"GreeterTest#greets()=passed", "GreeterTest#greetsNobody()=passed"}; !slices.Equal(got, want) {
		t.Errorf("default suite: ran %v, want %v", got, want)
	}
	b.request = &protocol.BuildRequest{Tests: &protocol.TestSelection{Suites: []string{"integration"}}}
	b.build()
	if got, want := ran(b), []string{"GreeterIT#slowly()=passed"}; !slices.Equal(got, want) {
		t.Errorf("-s integration: ran %v, want %v", got, want)
	}
}
