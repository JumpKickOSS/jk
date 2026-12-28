// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;

import cc.jumpkick.host.Log;
import java.time.ZoneId;
import java.util.TimeZone;
import java.util.concurrent.ForkJoinPool;
import java.util.logging.Handler;
import java.util.logging.LogRecord;
import java.util.logging.Logger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfSystemProperty;

/**
 * A project's test class that settles what a JVM settles once: {@code FirstUseTest} runs it in a
 * JVM of its own, with this {@link Finder} registered and this {@link OwnHandler} configured.
 */
@EnabledIfSystemProperty(named = FirstUseFixture.OWN_JVM, matches = "true")
final class FirstUseFixture {

    /** Set in the JVM {@code FirstUseTest} starts; in this module's own run the class is left out. */
    static final String OWN_JVM = "jk.fixture.first-use";

    static {
        System.setProperty("user.timezone", "Asia/Tokyo");
        System.setProperty("java.util.concurrent.ForkJoinPool.common.parallelism", "3");
    }

    @Test
    void the_logger_finder_is_not_made_before_the_project_asks() {
        Log.info("a line of jk's own");
        assertFalse(Boolean.getBoolean(Finder.MADE), "something asked for a System.Logger before the tests did");
    }

    @Test
    void the_projects_logging_configuration_stands() {
        Handler[] handlers = Logger.getLogger("").getHandlers();
        assertEquals(1, handlers.length);
        assertEquals(OwnHandler.class, handlers[0].getClass());
    }

    @Test
    void the_time_zone_set_as_the_class_loads_is_the_default() {
        assertEquals("Asia/Tokyo", ZoneId.systemDefault().getId());
    }

    @Test
    void the_common_pool_takes_the_width_set_as_the_class_loads() {
        assertEquals(3, ForkJoinPool.getCommonPoolParallelism());
    }

    /** The runner's entry in a JVM whose zone was asked for already, as the flight recorder asks when it starts. */
    public static final class Started {
        public static void main(String[] args) throws Exception {
            TimeZone.getDefault();
            TestRunner.main(args);
        }
    }

    /** A logger finder that says it was made. */
    public static final class Finder extends System.LoggerFinder {
        static final String MADE = "jk.fixture.finder.made";

        public Finder() {
            System.setProperty(MADE, "true");
        }

        @Override
        public System.Logger getLogger(String name, Module module) {
            throw new IllegalStateException("no logger yet");
        }
    }

    /** The handler {@code java.util.logging.config.file} names. */
    public static final class OwnHandler extends Handler {
        @Override
        public void publish(LogRecord record) {}

        @Override
        public void flush() {}

        @Override
        public void close() {}
    }
}
