package javapack_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
)

// TestJavaHungTestIsNamed proves a test JVM that prints nothing for [test] idle-timeout is taken
// for hung, as jk's launcher takes one: the test it was running fails by name with the stack it
// stood at, the JVM is killed and the run fails, well before any outer limit. commons-io's
// TailerTest.testLongFile spun 18 minutes in a JVM whose heap was spent and printed nothing.
// The window counts from the runner's first start (TestWatch.BOOT_MS before it): on CI's loaded
// 4-vCPU runner a 3 s window counted from the JVM's start cut it while it was still loading
// JUnit's launcher (0.7 s of CPU in 3.8 s), before the test had started; so a 2 s one holds here.
// HotSpot's own logging is not the tests' (the JVM logs row: GC lines every 200 ms while the test
// spins): in CI a JVM out of Metaspace (JK-8BHA7) had JFR print a warning every second and was
// never taken for hung, until the build's limit cancelled the step with nothing said.
func TestJavaHungTestIsNamed(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ name, logs, toml string }{
		{"silent", "", ""},
		{"the JVM logs", "logs", "\n[java.test]\njvm-args = [\"-Xlog:gc\"]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupAlone(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[test]\nidle-timeout = \"2s\"\n"+c.toml)
			write(t, filepath.Join(dir, "src/test/java/com/example/SpinTest.java"), strings.ReplaceAll(spinTest, "LOGS", c.logs))
			b := newBuilder(t, f, dir)
			start := time.Now()
			did, _ := b.build()
			if took := time.Since(start); took > 2*time.Minute {
				t.Errorf("the build took %s: the hang was not cut at 2 s", took)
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
				if !strings.Contains(c.Message, "printed nothing for 2 s") {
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
			if c.logs != "" {
				var logged bool
				for _, o := range b.output() {
					logged = logged || strings.Contains(o.Line, "][info][gc] GC(")
				}
				if !logged {
					t.Errorf("the JVM printed no GC line: the row proves nothing")
				}
			}
		})
	}
}

// spinTest spins until the JVM is killed; with LOGS logs, a thread of its own asks for a GC every
// 200 ms, which -Xlog:gc prints.
const spinTest = `package com.example;

import org.junit.jupiter.api.Test;

class SpinTest {
    static volatile boolean stop;

    @Test
    void spinsForever() {
        if ("LOGS".equals("logs")) {
            Thread gc = new Thread(() -> {
                while (!stop) {
                    System.gc();
                    try {
                        Thread.sleep(200);
                    } catch (InterruptedException e) {
                        return;
                    }
                }
            });
            gc.setDaemon(true);
            gc.start();
        }
        while (!stop) {
            Thread.onSpinWait();
        }
    }
}
`

// TestJavaTestsRunOnANonDaemonThread proves a test runs on a thread like Surefire's main: not a
// daemon, so a new Thread() it makes is not one either (commons-lang's BasicThreadFactoryTest
// asserts it), named main, normal priority. A test that leaves a non-daemon thread running and one
// that sleeps past its @Timeout do not keep the test JVM up: the run ends and reports each case.
func TestJavaTestsRunOnANonDaemonThread(t *testing.T) {
	f := setup(t)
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
	b := newBuilder(t, f, dir)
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

// TestJavaTestsUserHome: a test JVM's user.home is the home its environment names. A JVM takes the
// property from the account, so a suite under a private HOME read the account's ~/.m2 through it. A
// user.home the module sets itself wins.
func TestJavaTestsUserHome(t *testing.T) {
	f := setup(t)
	for name, own := range map[string]string{"the environment's": "", "the module's own": filepath.Join(t.TempDir(), "own")} {
		t.Run(name, func(t *testing.T) {
			dir := fixture(t)
			home := t.TempDir()
			want := home
			if own != "" {
				want = own
				write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.test]\njvm-args = ["+strconv.Quote("-Duser.home="+own)+"]\n")
			}
			write(t, filepath.Join(dir, "src/test/java/com/example/HomeTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class HomeTest {
    @Test
    void userHome() {
        assertEquals(`+strconv.Quote(want)+`, System.getProperty("user.home"));
    }
}
`)
			b := newBuilder(t, f, dir, func(c *pack.Config) {
				c.Env = func() []string {
					var env []string
					for _, kv := range f.env() {
						if k, _, _ := strings.Cut(kv, "="); k != "HOME" && k != "USERPROFILE" && k != "JAVA_TOOL_OPTIONS" {
							env = append(env, kv)
						}
					}
					return append(env, "HOME="+home, "USERPROFILE="+home)
				}
			})
			did, _ := b.build()
			expect(t, "build", did, map[string]string{"test": "ran"})
			for _, c := range b.cases() {
				if c.Outcome != "passed" {
					t.Errorf("%s: %s", c.Test.Case, c.Message)
				}
			}
		})
	}
}

// TestJavaClassesPerJvm proves [java.test] classes-per-jvm = 1 runs each test class in a JVM of
// its own (Surefire's reuseForks = false, which jk import maps to it): two classes that each
// count on fresh static state both pass, and each ran in another process.
func TestJavaClassesPerJvm(t *testing.T) {
	f := setup(t)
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
	b := newBuilder(t, f, dir)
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
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.test]\nextra-src = [\"qa\"]\n")
	write(t, filepath.Join(dir, "qa/com/example/GreeterTest.java"), fixtureTest)
	if err := os.RemoveAll(filepath.Join(dir, "src/test")); err != nil {
		t.Fatal(err)
	}
	b := newBuilder(t, f, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"compile-test": "ran", "test": "ran"})
	if n := len(b.cases()); n != 2 {
		t.Errorf("%d cases, want GreeterTest's two: %v", n, b.cases())
	}
}

// TestJavaSlowExitAfterPassIsNoHang proves a test JVM that reported every result and then stays
// silent in a shutdown hook past [test] idle-timeout is not taken for hung: the run's last event
// disarms the silence window, so a slow exit is green and says nothing, in one JVM or pulled. A JVM
// that reported and then never exits is still ended, after its own bound, green, with a warning
// (code java:test-exit) that says its tests passed and that jk ended it because it did not exit.
func TestJavaSlowExitAfterPassIsNoHang(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct {
		name, toml string
		sleepMs    int
		ended      bool
	}{
		{"one JVM, a slow exit", "", 6_000, false},
		{"pulled, a slow exit", "\n[java.test]\nclasses-per-jvm = 1\n", 6_000, false},
		{"one JVM, no exit", "", 3_600_000, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupAlone(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[test]\nidle-timeout = \"2s\"\n"+c.toml)
			write(t, filepath.Join(dir, "src/test/java/com/example/HookTest.java"),
				strings.ReplaceAll(hookTest, "SLEEP", strconv.Itoa(c.sleepMs)))
			b := newBuilder(t, f, dir)
			start := time.Now()
			did, _ := b.build()
			took := time.Since(start)
			if took > 4*time.Minute {
				t.Errorf("the build took %s: the JVM that did not exit was never ended", took)
			}
			expect(t, "build", did, map[string]string{"test": "ran"})
			for _, tc := range b.cases() {
				if tc.Outcome != "passed" {
					t.Errorf("case %s/%s %s: %s", strings.Join(tc.Test.Container, "/"), tc.Test.Case, tc.Outcome, tc.Message)
				}
			}
			var warned bool
			for _, dg := range b.diagnostics() {
				if dg.Code == "java:test-hung" || dg.Severity == "error" {
					t.Errorf("diagnostic %s %s: %s", dg.Severity, dg.Code, dg.Message)
				}
				if dg.Code == "java:test-exit" {
					warned = true
					t.Logf("%s %s: %s", dg.Severity, dg.Code, dg.Message)
					if dg.Severity != "warning" || !strings.Contains(dg.Message, "tests passed") ||
						!strings.Contains(dg.Message, "did not exit") {
						t.Errorf("diagnostic %s %s: %s", dg.Severity, dg.Code, dg.Message)
					}
				}
			}
			if warned != c.ended {
				t.Errorf("java:test-exit warning %v, want %v: %v", warned, c.ended, b.diagnostics())
			}
		})
	}
}

// hookTest passes, and leaves a shutdown hook that sleeps SLEEP ms in silence as the JVM exits.
const hookTest = `package com.example;

import org.junit.jupiter.api.Test;

class HookTest {
    @Test
    void leavesASlowShutdownHook() {
        Runtime.getRuntime().addShutdownHook(new Thread(() -> {
            try {
                Thread.sleep(SLEEP);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }));
    }
}
`

// TestJavaFailedCaseNamesItsSource proves a failed case carries the file that declares its class
// and the line its own frame stood at, nested classes included, so a person and an agent are sent
// to the test and not only to a class name.
func TestJavaFailedCaseNamesItsSource(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/RedTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;

class RedTest {
    @Test
    void outer() {
        assertEquals(1, 2);
    }

    @Nested
    class Inner {
        @Test
        void inner() {
            check();
        }

        private void check() {
            assertEquals(1, 2);
        }
    }
}
`)
	b := newBuilder(t, f, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "failed"})
	want := map[string]int{"outer": 11, "inner": 22}
	for _, c := range b.cases() {
		if c.Outcome != "failed" {
			if c.Location != nil {
				t.Errorf("a case that passed names %v", c.Location)
			}
			continue
		}
		name := strings.TrimSuffix(c.Test.Case, "()")
		line, ok := want[name]
		if !ok || c.Location == nil || filepath.Base(c.Location.File) != "RedTest.java" || c.Location.Line != line {
			t.Errorf("failed case %q at %+v, want RedTest.java:%d", c.Test.Case, c.Location, line)
		}
		delete(want, name)
	}
	if len(want) > 0 {
		t.Errorf("no failed case for %v", want)
	}
}
