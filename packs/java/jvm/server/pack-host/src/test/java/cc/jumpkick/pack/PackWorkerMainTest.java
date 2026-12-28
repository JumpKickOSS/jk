// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.JavaArgs;
import java.lang.reflect.Field;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class PackWorkerMainTest {

    @ParameterizedTest
    @CsvSource({
        "javac, 24, 24, 24",
        "javac, 24, 8, 8",
        "javac, 4, 24, 4",
        "javac, 0, 24, 1",
        "javac, 4, 0, 1",
        "junit, 24, 24, 24",
        "junit, 24, 8, 8",
        "langs, 24, 8, 8",
        "langs, 1, 8, 1",
    })
    void acceptsWhatItIsOfferedUpToACompilePerCore(String pool, int offered, int cores, int want) {
        assertThat(PackWorkerMain.accepted(pool, offered, cores)).isEqualTo(want);
    }

    /**
     * A test run and a plugin step only wait on the processes they start: neither holds the JVM
     * back from settling its heap before their JVMs start; a compile or a jar does.
     */
    @Test
    void testRunsAndPluginStepsOnlyWaitOnTheirProcesses() {
        assertThat(HostSettle.forks("test")).isTrue();
        assertThat(HostSettle.forks(PluginFork.OP)).isTrue();
        assertThat(HostSettle.forks(PluginFork.OP_PACKAGE)).isTrue();
        assertThat(HostSettle.forks("compile")).isFalse();
        assertThat(HostSettle.forks("jar")).isFalse();
    }

    /**
     * The settle before plugin tools and test JVMs: never with a compile in flight, never one that
     * a compile can start inside (between its check and its collection), and a plugin step's never
     * during a test run; the test run's own, at its start, still settles.
     */
    @Test
    void aSettleIsAtomicWithACompileStartAndKeepsOutOfTestRuns() throws Exception {
        Field compiles = HostSettle.class.getDeclaredField("compilesHere");
        compiles.setAccessible(true);
        Field settled = HostSettle.class.getDeclaredField("SETTLED");
        settled.setAccessible(true);
        Field lock = HostSettle.class.getDeclaredField("SETTLE");
        lock.setAccessible(true);
        boolean was = compiles.getBoolean(null);
        compiles.setBoolean(null, true);
        AtomicLong last = (AtomicLong) settled.get(null);
        try {
            HostSettle.begin("compile");
            last.set(0);
            assertThat(HostSettle.settle(false)).as("a compile in flight").isFalse();
            assertThat(HostSettle.settle(true)).as("a compile in flight").isFalse();
            HostSettle.end("compile");

            HostSettle.begin("test");
            last.set(0);
            assertThat(HostSettle.settle(false))
                    .as("a plugin step's settle in a test run")
                    .isFalse();
            assertThat(HostSettle.settle(true)).as("the test run's own settle").isTrue();
            HostSettle.end("test");
            last.set(0);
            assertThat(HostSettle.settle(false)).as("nothing in flight").isTrue();

            // A compile that arrives while a settle holds the lock waits for it to end.
            Thread compile;
            synchronized (lock.get(null)) {
                compile = Thread.ofPlatform().start(() -> HostSettle.begin("compile"));
                long deadline = System.nanoTime() + 5_000_000_000L;
                while (compile.getState() != Thread.State.BLOCKED && System.nanoTime() < deadline) Thread.sleep(5);
                assertThat(compile.getState()).isEqualTo(Thread.State.BLOCKED);
            }
            compile.join(5_000);
            last.set(0);
            assertThat(HostSettle.settle(false))
                    .as("the compile counted in after the settle")
                    .isFalse();
            HostSettle.end("compile");
        } finally {
            compiles.setBoolean(null, was);
            last.set(0);
        }
    }

    /**
     * A trim that says memory is wanted gives back with a compile in flight (it closes only idle
     * loaders, which no compile holds), and it counts as the settle: a test run that starts its
     * JVMs right after does not collect again.
     */
    @Test
    void memoryWantedGivesBackBesideACompileAndStandsForTheTestRunsSettle() throws Exception {
        Field compiles = HostSettle.class.getDeclaredField("compilesHere");
        compiles.setAccessible(true);
        Field settled = HostSettle.class.getDeclaredField("SETTLED");
        settled.setAccessible(true);
        boolean was = compiles.getBoolean(null);
        compiles.setBoolean(null, true);
        AtomicLong last = (AtomicLong) settled.get(null);
        try {
            last.set(0);
            HostSettle.begin("compile");
            try {
                assertThat(HostSettle.giveBack(() -> false))
                        .as("no idle loader here")
                        .isZero();
            } finally {
                HostSettle.end("compile");
            }
            assertThat(last.get()).as("counted as the settle").isNotZero();
            HostSettle.begin("test");
            try {
                assertThat(HostSettle.settle(true))
                        .as("the test run's settle right after")
                        .isFalse();
            } finally {
                HostSettle.end("test");
            }
        } finally {
            compiles.setBoolean(null, was);
            last.set(0);
        }
    }

    /**
     * What the idle compiler closes 25 s after its trim, and the trim that ends a run: never with a
     * compile, a test run or a plugin step in flight in this JVM, and none starts while it runs.
     */
    @Test
    void theIdleSettleRunsOnlyWhenNothingRuns() throws Exception {
        AtomicInteger ran = new AtomicInteger();
        for (String op : List.of("compile", "test", PluginFork.OP)) {
            HostSettle.begin(op);
            try {
                assertThat(HostSettle.ifNothingRuns(() -> true, ran::incrementAndGet))
                        .as("%s in flight", op)
                        .isFalse();
            } finally {
                HostSettle.end(op);
            }
        }
        assertThat(HostSettle.ifNothingRuns(() -> false, ran::incrementAndGet))
                .as("the compiler ran since")
                .isFalse();
        assertThat(ran).hasValue(0);
        // A test run that starts while it runs waits for it to end.
        Thread test = Thread.ofPlatform().unstarted(() -> HostSettle.begin("test"));
        assertThat(HostSettle.ifNothingRuns(() -> true, () -> {
                    test.start();
                    long deadline = System.nanoTime() + 5_000_000_000L;
                    while (test.getState() != Thread.State.BLOCKED && System.nanoTime() < deadline) Thread.onSpinWait();
                    assertThat(test.getState()).isEqualTo(Thread.State.BLOCKED);
                    ran.incrementAndGet();
                }))
                .isTrue();
        test.join(5_000);
        try {
            assertThat(HostSettle.ifNothingRuns(() -> true, ran::incrementAndGet))
                    .as("the test run counted in after it")
                    .isFalse();
        } finally {
            HostSettle.end("test");
        }
        assertThat(ran).hasValue(1);
    }

    @Test
    void procNoneLoadsNoProcessorAndTheLastProcFlagWins() {
        assertThat(PackWorkerMain.processingOff(List.of("-Xlint:all", "-proc:none")))
                .isTrue();
        assertThat(PackWorkerMain.processingOff(List.of("-proc:none", "-proc:full")))
                .isFalse();
        assertThat(PackWorkerMain.processingOff(List.of("-proc:full", "-proc:none")))
                .isTrue();
        assertThat(PackWorkerMain.processingOff(List.of("-proc:only"))).isFalse();
        assertThat(PackWorkerMain.processingOff(List.of())).isFalse();
    }

    @Test
    @SuppressWarnings("unchecked")
    void theCompilerPoolRunsManyCompilesInOneJvmWithItsWarningsOffStdout() {
        Map<String, Object> javac = ((List<Map<String, Object>>)
                        PackHostMain.PackHost.descriptor().get("workers"))
                .stream()
                        .filter(w -> PackWorkerMain.POOL_JAVAC.equals(w.get("pool")))
                        .findFirst()
                        .orElseThrow();
        assertThat((int) javac.get("concurrency")).isGreaterThan(64);
        assertThat((Map<String, Object>) javac.get("memory")).containsKeys("defaultBytes", "perSlotBytes");
        List<Object> argv = (List<Object>) javac.get("argv");
        assertThat(argv).contains("-XX:MaxRAM=${memoryBytes}", "-XX:+UseG1GC", "-XX:+ExitOnOutOfMemoryError");
        assertThat(argv).as("an annotation processor's output").containsAll(JavaArgs.UTF8_OUTPUT);
        // stdout carries the protocol: the JVM's own log output is moved to stderr before anything.
        assertThat(argv.indexOf("-Xlog:disable")).isLessThan(argv.indexOf("-Xlog:all=warning:stderr"));
        // Its footprint: a heap floor under the first heap, a small first concurrent mark stack,
        // and soft references that do not outlive a build by an hour; G1's own GCTimeRatio (4 made
        // the cold build slower).
        assertThat(argv)
                .contains(
                        "-XX:InitialHeapSize=64m",
                        "-XX:MinHeapSize=16m",
                        "-XX:MarkStackSize=512K",
                        "-XX:SoftRefLRUPolicyMSPerMB=1",
                        // Four JIT compiler threads: HotSpot's own count on 24 cores, 12, spent more
                        // CPU compiling than the compiles it served.
                        "-XX:CICompilerCount=4")
                .doesNotContain("-Xms64m");
        assertThat(argv).noneMatch(a -> a.toString().startsWith("-XX:GCTimeRatio"));
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> pool(List<Object> pools, String name) {
        return ((List<Map<String, Object>>) (List<?>) pools)
                .stream().filter(w -> name.equals(w.get("pool"))).findFirst().orElseThrow();
    }

    @Test
    void jkJavaServesTheCompilerAndTestPoolsInItsOwnJvm() {
        // The default: the host plans, compiles and drives tests in one JVM, as jk's engine did.
        List<Object> pools = PackHostMain.PackHost.workerPools(true, true);
        Map<String, Object> javac = pool(pools, PackWorkerMain.POOL_JAVAC);
        Map<String, Object> junit = pool(pools, PackWorkerMain.POOL_JUNIT);
        assertThat(javac).containsEntry("servedBy", "host");
        assertThat(junit).containsEntry("servedBy", "host").containsEntry("process", javac.get("process"));
        assertThat(junit.get("argv")).isEqualTo(javac.get("argv"));
        assertThat(pool(pools, Langs.POOL)).doesNotContainKey("servedBy"); // other compilers: a JVM of their own
        assertThat(PackHostMain.PackHost.descriptor().get("workers")).isEqualTo(pools);
    }

    @Test
    @SuppressWarnings("unchecked")
    void theSplitTestPoolDrivesManySuitesInOneSmallJvmWhoseSuitesLeaseTheirJvmsApart() {
        Map<String, Object> junit = pool(PackHostMain.PackHost.workerPools(false, false), PackWorkerMain.POOL_JUNIT);
        assertThat(junit).doesNotContainKey("servedBy");
        assertThat((int) junit.get("concurrency")).isGreaterThan(64);
        Map<String, Object> memory = (Map<String, Object>) junit.get("memory");
        assertThat(memory)
                .containsEntry("defaultBytes", TestJvms.WORKER_BYTES)
                .containsEntry("perSlotBytes", TestJvms.WORKER_SLOT_BYTES);
        assertThat((List<Object>) junit.get("argv"))
                .contains("-XX:MaxRAM=${memoryBytes}", "-XX:+UseSerialGC")
                .containsAll(JavaArgs.UTF8_OUTPUT);
    }
}
