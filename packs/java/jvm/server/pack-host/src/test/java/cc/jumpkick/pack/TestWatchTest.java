// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.OutputStream;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/** What a hung test JVM's report shows: the window, the tests that ran, their threads. */
class TestWatchTest {

    private static final String DUMP = """
            2026-11-30 08:00:00
            Full thread dump OpenJDK 64-Bit Server VM (25.0.5+8-LTS mixed mode):

            "main" #3 [100] prio=5 os_prio=0 cpu=7454.26ms elapsed=503.30s tid=0x1 nid=100 runnable
               java.lang.Thread.State: RUNNABLE
            	at java.util.Collections$SynchronizedCollection.size(java.base@25.0.5/Collections.java:2309)
            	at org.apache.commons.io.input.TailerTest.testLongFile(TailerTest.java:406)
            	at java.lang.reflect.Method.invoke(java.base@25.0.5/Method.java:565)

            "Reference Handler" #9 [101] daemon prio=10 os_prio=0 cpu=0.1ms elapsed=503.29s tid=0x2 nid=101 waiting
               java.lang.Thread.State: RUNNABLE
            	at java.lang.ref.Reference.waitForReferencePendingList(java.base@25.0.5/Native Method)

            "worker" #30 [130] prio=5 os_prio=0 cpu=1ms elapsed=3s tid=0x3 nid=130 waiting
               java.lang.Thread.State: WAITING
            	at a.b.OtherTest$Inner.run(OtherTest.java:7)
            """;

    @Test
    void theThreadsThatRunTheTestsClassAreItsStack() {
        String stack = TestWatch.relevant(DUMP, List.of("org.apache.commons.io.input.TailerTest"));
        assertThat(stack).startsWith("\"main\"").contains("TailerTest.testLongFile(TailerTest.java:406)");
        assertThat(stack).doesNotContain("Reference Handler").doesNotContain("worker");
        assertThat(TestWatch.relevant(DUMP, List.of("a.b.OtherTest"))).startsWith("\"worker\"");
    }

    @Test
    void noThreadOfTheClassGivesMainElseTheWholeDump() {
        assertThat(TestWatch.relevant(DUMP, List.of("x.Y")))
                .startsWith("\"main\"")
                .doesNotContain("worker");
        assertThat(TestWatch.relevant("(no thread dump: jcmd exited 1)", List.of("x.Y")))
                .isEqualTo("(no thread dump: jcmd exited 1)");
    }

    @Test
    void aUniqueIdNamesItsClassAndNestedClasses() {
        assertThat(TestWatch.classesOf("[engine:junit-jupiter]/[class:a.B]/[nested-class:C]/[method:m()]"))
                .containsExactly("a.B", "a.B$C");
        assertThat(TestWatch.classesOf("[engine:junit-vintage]/[runner:x]")).isEmpty();
    }

    @Test
    void theWindowIsTheSettingWhenSetElseJksDefault() {
        assertThat(TestWatch.budgetMs(3_000, true)).isEqualTo(3_000);
        assertThat(TestWatch.budgetMs(0, false)).isEqualTo(TestWatch.DEFAULT_SUITE_MS);
        assertThat(TestWatch.budgetMs(0, true)).isGreaterThanOrEqualTo(TestWatch.DEFAULT_PULL_MS);
        assertThat(TestWatch.words(3_000)).isEqualTo("3 s");
        assertThat(TestWatch.words(10 * 60_000)).isEqualTo("10 minutes");
        assertThat(new TestWatch(3_000).silence())
                .as("the setting is a key of [test], where every pack's tests have it")
                .contains("raise [test] idle-timeout");
    }

    @Test
    void aWatchIsOverdueOnlyAfterItsWindowOfSilence() throws Exception {
        TestWatch w = new TestWatch(50);
        assertThat(w.overdue()).isFalse();
        w.started("[class:a.B]/[method:m()]", "m()");
        Thread.sleep(80);
        assertThat(w.overdue()).isTrue();
        assertThat(w.running()).extracting(TestWatch.Running::display).containsExactly("m()");
        w.line();
        assertThat(w.overdue()).isFalse();
        w.ended("[class:a.B]/[method:m()]", true);
        assertThat(w.running()).isEmpty();
        assertThat(new TestWatch(0).overdue()).isFalse();
    }

    /** A JVM that exited 0 before its runner returned fails what it was running, else the suite. */
    @Test
    void anEarlyExitFailsTheTestsItWasRunning() {
        TestWatch w = new TestWatch(50);
        w.started("[class:a.B]/[method:m()]", "m()");
        TestWatch.Report r = w.exitedEarly(0, "", CaseRun::testId);
        assertThat(r.why()).startsWith("exited 0 before the suite finished").contains("System.exit");
        assertThat(r.cases()).singleElement().satisfies(c -> {
            assertThat(c.get("test")).isEqualTo(J.obj("container", List.of("a.B"), "case", "m()"));
            assertThat(c.get("outcome")).isEqualTo("failed");
            assertThat(String.valueOf(c.get("message"))).startsWith("the test JVM running it exited 0");
            assertThat(c).doesNotContainKeys("exception", "stack");
        });
        assertThat(new TestWatch(50).exitedEarly(0, "", CaseRun::testId).named())
                .containsExactly("the suite");
    }

    /** A test that started twice and ended once is one that never reported its end. */
    @Test
    void aStartWithNoEndIsALostResult() {
        TestWatch w = new TestWatch(50);
        w.started("[class:a.B]/[method:m()]", "m()");
        w.started("[class:a.B]/[method:m()]", "m()");
        w.ended("[class:a.B]/[method:m()]", true);
        TestWatch.Report r = w.lost(null, CaseRun::testId);
        assertThat(r).isNotNull();
        assertThat(r.why()).startsWith("lost results: a test that started never reported its end");
        assertThat(r.cases()).singleElement().satisfies(c -> {
            assertThat(c.get("test")).isEqualTo(J.obj("container", List.of("a.B"), "case", "m()"));
            assertThat(c.get("outcome")).isEqualTo("aborted");
        });
        w.ended("[class:a.B]/[method:m()]", true);
        assertThat(w.lost(null, CaseRun::testId)).isNull();
        TestWatch.Report unread = w.lost("2 of the 9 events were not read", CaseRun::testId);
        assertThat(unread).isNotNull();
        assertThat(unread.named()).containsExactly("the suite");
        assertThat(unread.why()).contains("2 of the 9 events were not read");
    }

    /** The innermost container that never ended is the one named, unless one above it ended red. */
    @Test
    void aContainerWithNoEndIsALostResult() {
        TestWatch w = new TestWatch(50);
        w.opened("[engine:e]", "E");
        w.opened("[engine:e]/[class:a.B]", "B");
        w.opened("[engine:e]/[class:a.B]/[nested-class:In]", "In");
        TestWatch.Report r = w.lost(null, CaseRun::testId);
        assertThat(r).isNotNull();
        assertThat(r.why()).startsWith("lost results: a container that started never reported its end");
        assertThat(r.cases())
                .singleElement()
                .satisfies(c -> assertThat(c.get("test")).isEqualTo(J.obj("container", List.of("a.B"), "case", "In")));
        w.ended("[engine:e]/[class:a.B]", false);
        w.ended("[engine:e]", true);
        assertThat(w.lost(null, CaseRun::testId)).isNull();
    }

    /** A JVM slow to boot is not hung: the window counts from its runner's first start. */
    @Test
    void aBootingJvmHasTheLongerOfItsWindowAndTheBootAllowance() throws Exception {
        TestWatch w = new TestWatch(50, 400);
        Thread.sleep(80);
        assertThat(w.overdue()).isFalse();
        w.opened("[engine:x]", "X");
        assertThat(w.overdue()).isFalse();
        Thread.sleep(80);
        assertThat(w.overdue()).isTrue();

        TestWatch stuck = new TestWatch(50, 100);
        Thread.sleep(130);
        assertThat(stuck.overdue()).isTrue();

        TestWatch first = new TestWatch(50, 400);
        Thread.sleep(80);
        first.started("[class:a.B]/[method:m()]", "m()");
        assertThat(first.overdue()).isFalse();
    }

    /**
     * The runner's return ends the window of silence: a JVM silent in its shutdown past the window
     * is not hung, and is ended only past its own bound, its result as the runner returned it.
     */
    @Test
    void aJvmWhoseRunnerReturnedIsNeverHung() throws Exception {
        TestWatch w = new TestWatch(50, 0, 300);
        w.started("[class:a.B]/[method:m()]", "m()");
        w.ended("[class:a.B]/[method:m()]", true);
        w.returned(0, 0);
        Thread.sleep(80);
        assertThat(w.overdue()).isFalse();
        assertThat(w.due()).isEqualTo(TestWatch.Due.NONE);
        Thread.sleep(260);
        assertThat(w.due()).isEqualTo(TestWatch.Due.LINGERED);
        AtomicInteger kills = new AtomicInteger();
        assertThat(w.act("dump", ProcessHandle.current(), kills::incrementAndGet))
                .isEqualTo(TestWatch.Acted.ENDED);
        assertThat(kills).hasValue(1);
        assertThat(w.acted()).isEqualTo(TestWatch.Acted.ENDED);
        assertThat(w.returnedExit()).isZero();
        assertThat(w.anyFailed()).isFalse();
        assertThat(w.due()).isEqualTo(TestWatch.Due.NONE);
        assertThat(w.act("dump", ProcessHandle.current(), kills::incrementAndGet))
                .isEqualTo(TestWatch.Acted.NONE);
        assertThat(kills).hasValue(1);
    }

    /**
     * A cut is decided again under the watch's lock as it kills: a runner that returned while the
     * threads were dumped voids it, and a JVM that exited meanwhile is left to its exit. A JVM
     * still silent and running is cut, once.
     */
    @Test
    void aCutThatLostTheRaceIsNoCut() throws Exception {
        AtomicInteger kills = new AtomicInteger();
        TestWatch returned = new TestWatch(50, 0, 60_000);
        returned.opened("[engine:x]", "X");
        Thread.sleep(80);
        assertThat(returned.due()).isEqualTo(TestWatch.Due.HUNG);
        returned.returned(1, 0);
        assertThat(returned.act("dump", ProcessHandle.current(), kills::incrementAndGet))
                .isEqualTo(TestWatch.Acted.NONE);
        assertThat(returned.due()).isEqualTo(TestWatch.Due.NONE);
        assertThat(returned.returnedExit()).isEqualTo(1);

        Process gone = new ProcessBuilder(
                        Path.of(System.getProperty("java.home"), "bin", "java").toString(), "-version")
                .redirectErrorStream(true)
                .start();
        gone.getInputStream().transferTo(OutputStream.nullOutputStream());
        gone.waitFor();
        TestWatch exited = new TestWatch(50, 0, 60_000);
        exited.opened("[engine:x]", "X");
        Thread.sleep(80);
        assertThat(exited.due()).isEqualTo(TestWatch.Due.HUNG);
        assertThat(exited.act("dump", gone.toHandle(), kills::incrementAndGet)).isEqualTo(TestWatch.Acted.NONE);
        assertThat(kills).hasValue(0);

        TestWatch hung = new TestWatch(50, 0, 60_000);
        hung.opened("[engine:x]", "X");
        Thread.sleep(80);
        assertThat(hung.act("dump", ProcessHandle.current(), kills::incrementAndGet))
                .isEqualTo(TestWatch.Acted.CUT);
        assertThat(hung.dump).isEqualTo("dump");
        assertThat(hung.act("dump", ProcessHandle.current(), kills::incrementAndGet))
                .isEqualTo(TestWatch.Acted.NONE);
        assertThat(kills).hasValue(1);
        // The runner's return read after the cut (it was on its way) is still known: the run's
        // settle reads it, and the cut is no hang.
        hung.returned(0, 0);
        assertThat(hung.hasReturned()).isTrue();
    }

    @Test
    void aMissingJcmdIsSaid() {
        assertThat(TestWatch.threadDump(Path.of("/nonexistent-jdk"), 1)).startsWith("(no thread dump: ");
    }

    /**
     * A start carries its display name unparsed; a hung test's case keeps the name its finish would
     * have had (the runner's rule): the display name only for an invocation or an id with no class
     * and no method.
     */
    @Test
    void aHungTestsCaseIsNamedAsItsFinishWouldBe() {
        assertThat(TestWatch.caseDisplay("[engine:junit-jupiter]/[class:a.B]/[method:m()]", "my nice name"))
                .isNull();
        assertThat(TestWatch.caseDisplay(
                        "[engine:junit-jupiter]/[class:a.B]/[test-template:p(int)]/[test-template-invocation:#2]",
                        "[2] 7"))
                .isEqualTo("[2] 7");
        assertThat(TestWatch.caseDisplay("[engine:spock]/[spec:a.BSpec]/[feature:$spock_feature_0_0]", "adds"))
                .isEqualTo("adds");
        assertThat(TestWatch.caseDisplay("[engine:junit-vintage]/[runner:a.B]/[test:m(a.B)]", "m(a.B)"))
                .isNull();
        assertThat(TestWatch.caseDisplay("[engine:junit-jupiter]/[class:a.B]/[method:m()]", null))
                .isNull();
    }
}
