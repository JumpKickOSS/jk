package javapack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestJavaHungTestIsNamed proves a test JVM that prints nothing for [test] idle-timeout is taken
// for hung, as jk's launcher takes one: the test it was running fails by name with the stack it
// stood at, the JVM is killed and the run fails, well before any outer limit. commons-io's
// TailerTest.testLongFile spun 18 minutes in a JVM whose heap was spent and printed nothing.
// The window is 20 s, not less: a window as written is not stretched by the load, and on CI's
// loaded 4-vCPU runner a 3 s one cut the test JVM while it was still loading JUnit's launcher
// (0.7 s of CPU in 3.8 s), before the test had started.
func TestJavaHungTestIsNamed(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[test]\nidle-timeout = \"20s\"\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/SpinTest.java"), `package com.example;

import org.junit.jupiter.api.Test;

class SpinTest {
    static volatile boolean stop;

    @Test
    void spinsForever() {
        while (!stop) {
            Thread.onSpinWait();
        }
    }
}
`)
	b := newBuilder(t, d, home, dir)
	start := time.Now()
	did, _ := b.build()
	if took := time.Since(start); took > 2*time.Minute {
		t.Errorf("the build took %s: the hang was not cut at 20 s", took)
	}
	expect(t, "build", did, map[string]string{"test": "failed"})
	var hung bool
	for _, c := range b.cases() {
		if c.Outcome != "failed" {
			continue
		}
		path := strings.Join(c.Test.Container, "/") + "/" + c.Test.Case
		if !strings.Contains(path, "spinsForever") {
			t.Errorf("failed case %s: %s, want only SpinTest.spinsForever", path, c.Message)
			continue
		}
		hung = true
		if !strings.Contains(c.Message, "printed nothing for 20 s") {
			t.Errorf("message %q does not give the window", c.Message)
		}
		if !strings.Contains(c.Stack, "com.example.SpinTest.spinsForever") {
			t.Errorf("stack does not show where the test stood:\n%s", c.Stack)
		}
	}
	if !hung {
		t.Fatalf("no failed case for SpinTest.spinsForever; cases %v, diagnostics %v", b.cases(), b.diagnostics())
	}
	var said bool
	for _, dg := range b.diagnostics() {
		said = said || (dg.Code == "java:test-hung" && strings.Contains(dg.Message, "spinsForever"))
	}
	if !said {
		t.Errorf("no java:test-hung diagnostic naming the test: %v", b.diagnostics())
	}
}

// TestJavaTestsRunOnANonDaemonThread proves a test runs on a thread like Surefire's main: not a
// daemon, so a new Thread() it makes is not one either (commons-lang's BasicThreadFactoryTest
// asserts it), named main, normal priority. A test that leaves a non-daemon thread running and one
// that sleeps past its @Timeout do not keep the test JVM up: the run ends and reports each case.
func TestJavaTestsRunOnANonDaemonThread(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/ThreadTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;

import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

class ThreadTest {
    @Test
    void mainThreadSemantics() {
        Thread self = Thread.currentThread();
        assertFalse(self.isDaemon(), "the test's thread is a daemon");
        assertFalse(new Thread(() -> {}).isDaemon(), "a new Thread() is a daemon");
        assertEquals("main", self.getName());
        assertEquals(Thread.NORM_PRIORITY, self.getPriority());
    }

    @Test
    void leavesANonDaemonThreadRunning() {
        Thread left = new Thread(() -> {
            try {
                Thread.sleep(TimeUnit.HOURS.toMillis(1));
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }, "left-behind");
        left.start();
    }

    @Test
    @Timeout(1)
    void sleepsPastItsTimeout() throws InterruptedException {
        Thread.sleep(TimeUnit.HOURS.toMillis(1));
    }
}
`)
	b := newBuilder(t, d, home, dir)
	start := time.Now()
	did, _ := b.build()
	if took := time.Since(start); took > 2*time.Minute {
		t.Errorf("the build took %s: a thread a test left, or its timeout, held the test JVM", took)
	}
	expect(t, "build", did, map[string]string{"test": "failed"})
	outcomes := map[string]string{}
	for _, c := range b.cases() {
		outcomes[c.Test.Case] = string(c.Outcome)
		if c.Outcome == "failed" && c.Test.Case == "mainThreadSemantics()" {
			t.Errorf("mainThreadSemantics: %s", c.Message)
		}
	}
	want := map[string]string{
		"mainThreadSemantics()":           "passed",
		"leavesANonDaemonThreadRunning()": "passed",
		"sleepsPastItsTimeout()":          "failed",
		"greets()":                        "passed",
		"greetsNobody()":                  "passed",
	}
	for c, o := range want {
		if outcomes[c] != o {
			t.Errorf("case %s: %q, want %q (all: %v, diagnostics %v)", c, outcomes[c], o, outcomes, b.diagnostics())
		}
	}
}

// TestJavaClassesPerJvm proves [java.test] classes-per-jvm = 1 runs each test class in a JVM of
// its own (Surefire's reuseForks = false, which jk import maps to it): two classes that each
// count on fresh static state both pass, and each ran in another process.
func TestJavaClassesPerJvm(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.test]\nclasses-per-jvm = 1\njvm-args = [\"-Xmx64m\"]\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/Counter.java"), `package com.example;

final class Counter {
    static int n;
    static final long PID = ProcessHandle.current().pid();
}
`)
	for _, name := range []string{"FirstTest", "SecondTest", "ThirdTest"} {
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class `+name+` {
    @Test
    void ownJvm() {
        Counter.n++;
        assertEquals(1, Counter.n, "a class before this one ran in this JVM (pid " + Counter.PID + ")");
    }
}
`)
	}
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome == "passed" {
			passed++
		} else {
			t.Errorf("case %v: %s %s", c.Test, c.Outcome, c.Message)
		}
	}
	if passed != 5 {
		t.Errorf("%d cases passed, want 5 (GreeterTest's two, three ownJvm)", passed)
	}
}

// TestJavaTestsOnlyInExtraSrc proves a member whose tests are all in [test] extra-src (guava-tests'
// test/, its <testSourceDirectory>) compiles and runs them: the plan once took a member without
// files in its layout's test root for one without tests, and jk test exited 0 having run none.
func TestJavaTestsOnlyInExtraSrc(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.test]\nextra-src = [\"qa\"]\n")
	write(t, filepath.Join(dir, "qa/com/example/GreeterTest.java"), fixtureTest)
	if err := os.RemoveAll(filepath.Join(dir, "src/test")); err != nil {
		t.Fatal(err)
	}
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"compile-test": "ran", "test": "ran"})
	if n := len(b.cases()); n != 2 {
		t.Errorf("%d cases, want GreeterTest's two: %v", n, b.cases())
	}
}
