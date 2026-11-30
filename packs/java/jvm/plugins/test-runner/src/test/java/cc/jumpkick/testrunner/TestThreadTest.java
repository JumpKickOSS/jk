// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URL;
import java.net.URLClassLoader;
import java.util.List;
import java.util.Map;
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

    private static final class Discard implements EventWriter {
        @Override
        public void write(EventType type, Map<String, Object> payload) {}

        @Override
        public void flush() {}

        @Override
        public void close() {}
    }
}
