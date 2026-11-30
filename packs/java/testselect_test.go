package javapack_test

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestJavaNestedClassesLeftOut proves jk runs the classes Surefire's default **/*$* exclude and
// Gradle's test detection run: a static nested Jupiter class is a fixture its outer test launches
// (mockito-junit-jupiter's StrictnessTest$StrictStubs fails by design), never a test class of its
// own, while a @Nested inner class runs under its outer class.
func TestJavaNestedClassesLeftOut(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/OuterTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;

class OuterTest {
    @Test
    void outer() {}

    static class Example {
        @Test
        void failsByDesign() {
            fail("a fixture the outer test would launch itself");
        }
    }

    @Nested
    class Inner {
        @Test
        void inner() {}
    }
}
`)
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	var ran []string
	for _, c := range b.cases() {
		name := strings.Join(c.Test.Container, "/") + "#" + c.Test.Case
		ran = append(ran, string(c.Outcome)+" "+name)
		if strings.Contains(name, "Example") {
			t.Errorf("the static nested class ran as a class of its own: %s %s", c.Outcome, name)
		}
	}
	sort.Strings(ran)
	joined := strings.Join(ran, "\n")
	for _, want := range []string{"outer", "inner"} {
		if !strings.Contains(joined, want+"()") {
			t.Errorf("%s() did not run; cases:\n%s", want, joined)
		}
	}
}

// TestJavaDeclaredEngineIsTheTests proves an engine the module declares stays on the tests'
// class path though jk adds it too: mockito-junit-jupiter's StrictnessTest starts a launcher of
// its own (LauncherFactory.create()), which found no engine when jk moved the declared
// junit-jupiter-engine below the tests with its runner.
func TestJavaDeclaredEngineIsTheTests(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), `name = "app"
version = "0.1.0"

[java]
version = 25
group = "com.example"

[java.dependencies]
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit-jupiter-api = "org.junit.jupiter:junit-jupiter-api:6.1.3"
junit-jupiter-engine = "org.junit.jupiter:junit-jupiter-engine:6.1.3"
junit-platform-launcher = "org.junit.platform:junit-platform-launcher:6.1.3"
`)
	write(t, filepath.Join(dir, "src/test/java/com/example/OwnLauncherTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.platform.engine.discovery.DiscoverySelectors.selectClass;

import org.junit.jupiter.api.Test;
import org.junit.platform.launcher.Launcher;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;
import org.junit.platform.launcher.core.LauncherFactory;
import org.junit.platform.launcher.listeners.SummaryGeneratingListener;

class OwnLauncherTest {
    @Test
    void runsAClassOnALauncherOfItsOwn() {
        Launcher launcher = LauncherFactory.create();
        SummaryGeneratingListener summary = new SummaryGeneratingListener();
        launcher.execute(
                LauncherDiscoveryRequestBuilder.request().selectors(selectClass(GreeterTest.class)).build(), summary);
        assertEquals(0, summary.getSummary().getTotalFailureCount());
        assertEquals(2, summary.getSummary().getTestsSucceededCount());
    }
}
`)
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	found := false
	for _, c := range b.cases() {
		if strings.Contains(c.Test.Case, "runsAClassOnALauncherOfItsOwn") {
			found = true
			if c.Outcome != "passed" {
				t.Errorf("the test's own launcher: %s %s\n%s", c.Outcome, c.Message, c.Stack)
			}
		}
	}
	if !found {
		t.Errorf("OwnLauncherTest did not run: %v", b.cases())
	}
}
