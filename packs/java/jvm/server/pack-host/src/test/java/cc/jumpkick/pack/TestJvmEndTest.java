// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.pack.TestJvmEnd.Kind;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;

/** How a test JVM's end reads, from the lines JDK 25's HotSpot and the runner print as it dies. */
class TestJvmEndTest {

    private static TestJvmEnd ended(String... lines) {
        TestJvmEnd end = new TestJvmEnd();
        for (String l : lines) end.line(l);
        return end;
    }

    private static final String[] BANNER = {
        "#", "# java.lang.OutOfMemoryError: Java heap space", "# -XX:OnOutOfMemoryError=\"touch '/s/oom/0/oom-%p'\"",
    };

    /**
     * CI run 47423121881: a test that keeps the heap it filled, on a learned 256 MiB; the
     * JVM left no heap mark and printed no report, only HotSpot's line for an error its handler
     * could not print and the agent's failed class-load hook. Read from its words, the heap.
     */
    @Test
    void aStarvedJvmWithNoHeapMarkRanOutOfHeap() {
        TestJvmEnd end = ended(
                "",
                "Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler in thread"
                        + " \"jk-test-runner\"",
                "*** java.lang.instrument ASSERTION FAILED ***: \"!errorOutstanding\" with message can't create name"
                        + " string at src/java.instrument/share/native/libinstrument/JPLISAgent.c line: 838");
        assertThat(end.kind(false)).isEqualTo(Kind.HEAP);
        assertThat(end.unmarked(false)).isTrue();
        assertThat(end.kind(true)).isEqualTo(Kind.HEAP);
        assertThat(end.unmarked(true)).isFalse();
    }

    /** The same death where HotSpot reported it: the mark and its report, the heap. */
    @Test
    void aMarkedStarvedJvmRanOutOfHeap() {
        TestJvmEnd end = ended(BANNER);
        end.line("Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler in thread \"main\"");
        assertThat(end.kind(true)).isEqualTo(Kind.HEAP);
        assertThat(end.unmarked(true)).isFalse();
    }

    /** The ladder's question: the heap climbs, unmarked said; anything else is named to the error. */
    @Test
    void theHeapClimbsAndTheRestIsNamed() {
        AtomicBoolean unmarked = new AtomicBoolean();
        List<String> said = new ArrayList<>();
        TestJvmEnd starved = ended("Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler in"
                + " thread \"jk-test-runner\"");
        assertThat(starved.heap("the test JVM", false, unmarked, said::add)).isTrue();
        assertThat(unmarked).isTrue();
        assertThat(said).isEmpty();
        unmarked.set(false);
        TestJvmEnd meta = ended("# java.lang.OutOfMemoryError: Metaspace");
        assertThat(meta.heap("the test JVM running a.FooTest", true, unmarked, said::add))
                .isFalse();
        assertThat(unmarked).isFalse();
        assertThat(said)
                .containsExactly("the test JVM running a.FooTest ran out of Metaspace (more heap does not cure it:"
                        + " raise -XX:MaxMetaspaceSize in [java.test] jvm-args)");
        said.clear();
        TestJvmEnd other = ended("jk-test-runner: java.lang.OutOfMemoryError: Out of space in CodeCache for adapters");
        assertThat(other.heap("the test JVM", false, unmarked, said::add)).isFalse();
        assertThat(said).containsExactly("the test JVM ran out of memory: Out of space in CodeCache for adapters");
        assertThat(ended("all fine").heap("the test JVM", false, unmarked, said::add))
                .isFalse();
        assertThat(said).hasSize(1);
    }

    /** A mark alone (its report's lines lost) is the heap, as before. */
    @Test
    void aMarkAloneIsTheHeap() {
        assertThat(ended().kind(true)).isEqualTo(Kind.HEAP);
    }

    /** A JVM that said nothing of memory and left no mark did not run out of it. */
    @Test
    void noMarkAndNoWordsIsNoMemoryDeath() {
        TestJvmEnd end = ended("some output", "java.lang.AssertionError: expected 1");
        assertThat(end.kind(false)).isEqualTo(Kind.NONE);
        assertThat(end.unmarked(false)).isFalse();
    }

    /**
     * Metaspace and an over-long array are marked as the heap is; HotSpot's report names them, and
     * a larger heap cures neither.
     */
    @Test
    void markedExhaustionsALargerHeapDoesNotCureAreNamed() {
        TestJvmEnd meta = ended(
                "#",
                "# java.lang.OutOfMemoryError: Metaspace",
                "Exception in thread \"main\" java.lang.OutOfMemoryError: Metaspace");
        assertThat(meta.kind(true)).isEqualTo(Kind.METASPACE);
        assertThat(meta.kind(true).what).contains("MaxMetaspaceSize");
        assertThat(ended("# java.lang.OutOfMemoryError: Compressed class space").kind(true))
                .isEqualTo(Kind.METASPACE);
        assertThat(ended("# java.lang.OutOfMemoryError: Requested array size exceeds VM limit")
                        .kind(true))
                .isEqualTo(Kind.ARRAY);
    }

    /** Direct buffers and native threads are thrown by Java code, unmarked: their words name them. */
    @Test
    void unmarkedExhaustionsAreNamedFromTheirWords() {
        assertThat(ended("Exception in thread \"main\" java.lang.OutOfMemoryError: Cannot reserve 8388608 bytes of"
                                + " direct buffer memory (allocated: 0, limit: 1048576)")
                        .kind(false))
                .isEqualTo(Kind.DIRECT);
        assertThat(ended("jk-test-runner: java.lang.OutOfMemoryError: unable to create native thread: possibly out"
                                + " of memory or process/resource limits reached")
                        .kind(false))
                .isEqualTo(Kind.THREADS);
        TestJvmEnd other = ended("jk-test-runner: java.lang.OutOfMemoryError: Out of space in CodeCache for adapters");
        assertThat(other.kind(false)).isEqualTo(Kind.OTHER);
        assertThat(other.named()).isEqualTo("Out of space in CodeCache for adapters");
    }

    /**
     * The error a JVM died of wins over HotSpot's report, which names only the first the VM threw: a
     * test that provoked and caught a heap exhaustion leaves the heap's report and mark behind.
     */
    @Test
    void theDeathsOwnMessageWinsOverAnEarlierReport() {
        TestJvmEnd end = ended(BANNER);
        end.line("jk-test-runner: java.lang.OutOfMemoryError: Cannot reserve 10 bytes of direct buffer memory");
        assertThat(end.kind(true)).isEqualTo(Kind.DIRECT);
    }

    /** A starved line after a named one keeps the name; a named one after a starved one gives it. */
    @Test
    void theFirstNamedDeathCounts() {
        TestJvmEnd end = ended(
                "Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler in thread \"Thread-0\"",
                "Exception in thread \"main\" java.lang.OutOfMemoryError: Metaspace",
                "Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler in thread \"x\"");
        assertThat(end.kind(false)).isEqualTo(Kind.METASPACE);
    }

    /** ExitOnOutOfMemoryError's and CrashOnOutOfMemoryError's lines, and the runner's own error. */
    @Test
    void theJvmsOtherDeathLinesAreRead() {
        assertThat(ended("Terminating due to java.lang.OutOfMemoryError: Java heap space")
                        .kind(false))
                .isEqualTo(Kind.HEAP);
        assertThat(ended("Aborting due to java.lang.OutOfMemoryError: Metaspace")
                        .kind(false))
                .isEqualTo(Kind.METASPACE);
        assertThat(ended("jk-test-runner: java.lang.OutOfMemoryError: the tests' thread ended before its tests did,"
                                + " of an error it could not record (the heap was full)")
                        .kind(false))
                .isEqualTo(Kind.HEAP);
        assertThat(ended("Exception in thread \"main\" java.lang.OutOfMemoryError")
                        .kind(false))
                .isEqualTo(Kind.HEAP);
        assertThat(ended("Exception in thread \"main\" java.lang.OutOfMemoryError: Java heap space: failed"
                                + " reallocation of scalar replaced objects")
                        .kind(false))
                .isEqualTo(Kind.HEAP);
    }

    /** A test's own printing of an error it caught is no death: only the JVM's shapes, at a line's start. */
    @Test
    void aTestsOwnMentionIsNoDeath() {
        assertThat(ended("caught java.lang.OutOfMemoryError: Java heap space").kind(false))
                .isEqualTo(Kind.NONE);
        assertThat(ended("\tat java.lang.OutOfMemoryError.<init>(OutOfMemoryError.java:40)")
                        .kind(false))
                .isEqualTo(Kind.NONE);
        assertThat(ended("Exception in thread \"main\" java.lang.IllegalStateException: OutOfMemoryError")
                        .kind(false))
                .isEqualTo(Kind.NONE);
        assertThat(ended("Exception in thread \"main\" java.lang.OutOfMemoryErrorX")
                        .kind(false))
                .isEqualTo(Kind.NONE);
    }

    /**
     * A service file that names a class not there ends the JVM before its first case: in the runner's
     * lookup of its own plugin uncaught, in the launcher's by the runner's word. Either line names the
     * service and the class, and the trace after it is longer than the lines a run keeps.
     */
    @Test
    void aBrokenServiceFileIsNamed() {
        String gone = "java.util.ServiceConfigurationError: org.junit.platform.launcher.TestExecutionListener:"
                + " Provider gone.Gone not found";
        for (String header : List.of("Exception in thread \"main\" " + gone, "jk-test-runner: " + gone)) {
            TestJvmEnd end = new TestJvmEnd();
            LastLines last = new LastLines();
            for (String line : List.of("a line of the tests", header)) {
                end.line(line);
                last.add(line);
            }
            for (int i = 0; i < 20; i++) {
                end.line("\tat java.base/java.util.ServiceLoader.fail(ServiceLoader.java:" + i + ")");
                last.add("\tat java.base/java.util.ServiceLoader.fail(ServiceLoader.java:" + i + ")");
            }
            assertThat(end.cause()).isEqualTo(": " + gone);
            assertThat(end.kind(false)).isEqualTo(Kind.NONE);
            assertThat(last.said()).isEqualTo(": " + gone);
        }
    }

    /** The classes a runner could not discover are named with their causes, however long the traces are. */
    @Test
    void theClassesNotDiscoveredAreWhyTheRunFailed() {
        LastLines last = new LastLines();
        last.add("a line of the tests");
        last.add("jk-test-runner: test discovery failed: 1 class could not be loaded during discovery: a.B");
        last.add("  under /classes");
        last.add("  class: a.B");
        last.add("  caused by: java.lang.NoClassDefFoundError: x/Gone");
        for (int i = 0; i < 20; i++) last.add("    at a.B.frame(B.java:" + i + ")");
        assertThat(last.why(70))
                .isEqualTo("test discovery failed: 1 class could not be loaded during discovery: a.B"
                        + "\n  class: a.B\n  caused by: java.lang.NoClassDefFoundError: x/Gone");
        assertThat(new LastLines().why(3)).isEqualTo("the test JVM exited 3");
    }

    /** A test's own thread that died, the runner's other lines and a memory death are no such cause. */
    @Test
    void whatEndsNoJvmIsNoCause() {
        assertThat(ended(
                                "Exception in thread \"pool-1-thread-1\" java.lang.IllegalStateException: a test's",
                                "jk-test-runner: ignoring unknown command: PING",
                                "Exception in thread \"main\" java.lang.OutOfMemoryError: Metaspace")
                        .cause())
                .isEmpty();
        LastLines last = new LastLines();
        assertThat(last.said()).isEmpty();
        for (int i = 1; i <= 9; i++) last.add("line " + i);
        assertThat(last.said()).startsWith(": line 2 | line 3").endsWith(" | line 9");
    }
}
