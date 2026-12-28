// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.TimeZone;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.FutureTask;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.platform.engine.discovery.DiscoverySelectors;
import org.junit.platform.launcher.TestPlan;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;
import org.junit.platform.launcher.core.LauncherFactory;

/**
 * The tests run on a thread of their own whose stack below the JUnit Platform holds the JDK's
 * frames alone ({@link TestThread}): AssertJ's soft assertions took {@code LauncherPath.runOneShot}
 * for the failing line of 49 assertj-core cases.
 */
class TestThreadTest {

    @Test
    void noFrameOfTheRunnerSitsBelowATest() {
        boolean failed = LauncherPath.runClass(
                LauncherFactory.create(),
                Path.of(""),
                StackFrameFixture.class.getName(),
                List.of(),
                new TagFilters(List.of(), List.of(), List.of()),
                0,
                new Discard());
        assertThat(failed).isFalse();
        assertThat(StackFrameFixture.FRAMES).isNotEmpty().first().isEqualTo(StackFrameFixture.class.getName());
        assertThat(StackFrameFixture.FRAMES.subList(1, StackFrameFixture.FRAMES.size()))
                .as("below the test: the JDK's, the Platform's and Jupiter's frames, none of jk's")
                .allSatisfy(c -> assertThat(c).doesNotStartWith("cc.jumpkick"));
        assertThat(StackFrameFixture.FRAMES).last().isEqualTo(Thread.class.getName());
        assertThat(StackFrameFixture.FRAMES.subList(
                        StackFrameFixture.FRAMES.size() - 2, StackFrameFixture.FRAMES.size()))
                .as("the outermost two are of top-level classes, as Surefire's are")
                .noneMatch(c -> c.contains("$"));
        assertThat(StackFrameFixture.thread).isEqualTo(TestThread.NAME);
    }

    @Test
    void thePlanRunsWithTheApplicationLoaderOnlyInPlaceOfTheRunners() throws Exception {
        TestPlan plan = LauncherFactory.create()
                .discover(LauncherDiscoveryRequestBuilder.request()
                        .selectors(DiscoverySelectors.selectClass(StackFrameFixture.class))
                        .build());
        Thread t = Thread.currentThread();
        ClassLoader before = t.getContextClassLoader();
        try (URLClassLoader runner =
                new URLClassLoader(TestThread.RUNNER_LOADER, new URL[0], ClassLoader.getSystemClassLoader())) {
            t.setContextClassLoader(runner);
            TestThread.AppLoader app = new TestThread.AppLoader();
            app.testPlanExecutionStarted(plan);
            assertThat(t.getContextClassLoader()).isSameAs(ClassLoader.getSystemClassLoader());
            app.testPlanExecutionFinished(plan);
            assertThat(t.getContextClassLoader()).isSameAs(runner);
            try (URLClassLoader framework =
                    new URLClassLoader("a framework's", new URL[0], ClassLoader.getSystemClassLoader())) {
                t.setContextClassLoader(framework);
                app.testPlanExecutionStarted(plan);
                assertThat(t.getContextClassLoader())
                        .as("a loader a framework installed is left alone")
                        .isSameAs(framework);
                app.testPlanExecutionFinished(plan);
                assertThat(t.getContextClassLoader()).isSameAs(framework);
            }
        } finally {
            t.setContextClassLoader(before);
        }
    }

    /**
     * A tests' thread that ended without completing its task (an {@code OutOfMemoryError} the
     * future's own bookkeeping met with the heap a test kept full) ends the wait with an error, as
     * the runner's thread ended when the tests ran on it: the JVM exits and the heap ladder climbs.
     */
    @Test
    void aTestsThreadThatDiedEndsTheWait() throws Exception {
        FutureTask<Void> never = new FutureTask<>(() -> {}, null);
        Thread worker = new Thread(() -> {}, "died");
        worker.start();
        worker.join();
        assertThatThrownBy(() -> TestThread.await(never, worker))
                .isInstanceOf(OutOfMemoryError.class)
                .hasMessageContaining("ended before its tests did");
    }

    /**
     * The tests' thread is what Surefire's {@code main} is: not a daemon, so a thread a test
     * creates is not one either (commons-lang's {@code BasicThreadFactoryTest}), normal priority,
     * the creator's group and context loader, no handler of its own.
     */
    @Test
    void theTestsThreadIsNoDaemonAndNeitherAreTheThreadsATestCreates() throws Exception {
        Thread creator = new Thread(
                () -> {
                    Thread t = TestThread.newThread(() -> {});
                    assertThat(t.isDaemon()).isFalse();
                    assertThat(t.getName()).isEqualTo(TestThread.NAME);
                    assertThat(t.getPriority()).isEqualTo(Thread.NORM_PRIORITY);
                    assertThat(t.getThreadGroup())
                            .isSameAs(Thread.currentThread().getThreadGroup());
                    assertThat(t.getContextClassLoader())
                            .isSameAs(Thread.currentThread().getContextClassLoader());
                    assertThat(t.getUncaughtExceptionHandler()).isSameAs(t.getThreadGroup());
                },
                "a daemon creator");
        creator.setDaemon(true);
        creator.setPriority(Thread.MIN_PRIORITY);
        AtomicReference<Throwable> failed = new AtomicReference<>();
        creator.setUncaughtExceptionHandler((th, e) -> failed.set(e));
        creator.start();
        creator.join();
        assertThat(failed.get()).isNull();

        boolean ran = LauncherPath.runClass(
                LauncherFactory.create(),
                Path.of(""),
                StackFrameFixture.class.getName(),
                List.of(),
                new TagFilters(List.of(), List.of(), List.of()),
                0,
                new Discard());
        assertThat(ran).isFalse();
        assertThat(StackFrameFixture.daemon).as("the test's thread").isFalse();
        assertThat(StackFrameFixture.childDaemon)
                .as("a new Thread() in the test")
                .isFalse();
    }

    @Test
    void aZoneTheJvmWorkedOutIsAskedForAgainAndOneTheProjectSetStays() {
        String property = System.getProperty("user.timezone");
        TimeZone before = TimeZone.getDefault();
        try {
            System.setProperty("user.timezone", "Asia/Tokyo");
            TimeZone.setDefault(null);
            assertThat(TimeZone.getDefault().getID()).isEqualTo("Asia/Tokyo");
            TestThread.reopenZone();
            System.setProperty("user.timezone", "Europe/Paris");
            assertThat(TimeZone.getDefault().getID()).as("worked out").isEqualTo("Europe/Paris");

            TimeZone.setDefault(TimeZone.getTimeZone("America/Lima"));
            TestThread.reopenZone();
            assertThat(TimeZone.getDefault().getID()).as("set").isEqualTo("America/Lima");
        } finally {
            if (property == null) System.clearProperty("user.timezone");
            else System.setProperty("user.timezone", property);
            TimeZone.setDefault(before);
        }
    }

    /** A {@code Condition}'s wait would start the common pool before a test class sets its width. */
    @Test
    void theIdleTestsThreadWaitsOnAMonitor() throws Exception {
        TestThread.Tasks tasks = new TestThread.Tasks();
        Thread idle = new Thread(TestThread.looping(tasks), "idle tests' thread");
        idle.start();
        for (int i = 0; i < 1_000 && idle.getState() != Thread.State.WAITING; i++) Thread.sleep(10);

        assertThat(idle.getStackTrace())
                .isNotEmpty()
                .noneMatch(frame -> frame.getClassName().startsWith("java.util.concurrent."));

        tasks.end();
        idle.join();
    }

    /** Once the runner's thread ends, the tests' queue ends: its idle thread holds no JVM. */
    @Test
    void theRunnersEndReleasesTheTestsThread() throws Exception {
        TestThread.Tasks tasks = new TestThread.Tasks();
        Thread idle = new Thread(TestThread.looping(tasks), "idle tests' thread");
        idle.start();
        tasks.submit(Thread.currentThread()::getName).get();
        CountDownLatch end = new CountDownLatch(1);
        Thread runner = new Thread(
                () -> {
                    try {
                        end.await();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                },
                "runner");
        runner.start();
        TestThread.release(tasks, runner);
        Thread.sleep(200);
        assertThat(idle.isAlive()).as("held while the runner lives").isTrue();
        end.countDown();
        idle.join(10_000);
        assertThat(idle.isAlive())
                .as("the idle thread ended once the runner did")
                .isFalse();
    }

    private static final class Discard implements EventWriter {
        @Override
        public void write(EventType type, Map<String, Object> payload) {}

        @Override
        public void close() {}
    }
}
