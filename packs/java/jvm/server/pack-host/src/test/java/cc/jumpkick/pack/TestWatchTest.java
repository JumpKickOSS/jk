// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.List;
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
        w.ended("[class:a.B]/[method:m()]");
        assertThat(w.running()).isEmpty();
        assertThat(new TestWatch(0).overdue()).isFalse();
    }

    /** A JVM slow to boot is not hung: the window counts from its runner's first start. */
    @Test
    void aBootingJvmHasTheLongerOfItsWindowAndTheBootAllowance() throws Exception {
        TestWatch w = new TestWatch(50, 400);
        Thread.sleep(80);
        assertThat(w.overdue()).isFalse();
        w.begun();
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
