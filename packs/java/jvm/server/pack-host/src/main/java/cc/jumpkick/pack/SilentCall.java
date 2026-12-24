// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.run.JkThreads;
import com.sun.management.HotSpotDiagnosticMXBean;
import java.io.IOException;
import java.io.PrintStream;
import java.lang.management.ManagementFactory;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Set;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Watches one planning request of jkd's while it runs. When it has sent jkd nothing and heard
 * nothing from it for {@link #AFTER}, the log (jkd's) says so once: with this process's threads,
 * since jkd can say only that the host is busy or stuck and nothing but its stacks tells which; or,
 * while requests of its own to jkd are unanswered, with their number.
 */
final class SilentCall implements AutoCloseable {

    /** Longer than any one step of a resolve or a plan works alone, and than jkd's own minute. */
    static final Duration AFTER = Duration.ofSeconds(75);

    /** The requests jkd says the silence of. */
    private static final Set<String> WATCHED = Set.of("deps/resolve", "plan/actions");

    private final String method;
    private final Duration after;
    private final PrintStream log;
    private final CountDownLatch ended = new CountDownLatch(1);
    private final AtomicInteger unanswered = new AtomicInteger();
    private volatile long heard = Clock.SYSTEM.nanos();

    private SilentCall(String method, Duration after, PrintStream log) {
        this.method = method;
        this.after = after;
        this.log = log;
        // A platform thread: a host whose virtual threads are all stuck still says so.
        Future<?> unused = JkThreads.platform().submit(this::watch);
    }

    static boolean watches(String method) {
        return WATCHED.contains(method);
    }

    /** Watches {@code method}'s request until closed. */
    static SilentCall of(String method, Duration after, PrintStream log) {
        return new SilentCall(method, after, log);
    }

    /** The request sent jkd something. */
    void heard() {
        heard = Clock.SYSTEM.nanos();
    }

    /** The request asks jkd something and waits. */
    void asks() {
        unanswered.incrementAndGet();
        heard();
    }

    /** What it asked was answered, or it waits no longer. */
    void answered() {
        unanswered.decrementAndGet();
        heard();
    }

    private void watch() {
        try {
            while (true) {
                long left = after.toNanos() - (Clock.SYSTEM.nanos() - heard);
                if (left <= 0) break;
                if (ended.await(left, TimeUnit.NANOSECONDS)) return;
            }
            int asked = unanswered.get();
            log.println("pack-host: " + method + " has sent jkd nothing for " + TestWatch.words(after.toMillis())
                    + (asked > 0
                            ? "; its requests to jkd still unanswered: " + asked
                            : "; this host's threads:\n" + threads()));
        } catch (InterruptedException e) {
            // The host is going.
        }
    }

    /** The platform threads with the locks they hold and wait for, then every virtual thread. */
    private static String threads() {
        String platform = TestWatch.threadDump(
                Path.of(System.getProperty("java.home")),
                ProcessHandle.current().pid());
        return platform + "\nwith its virtual threads:\n" + virtual();
    }

    private static String virtual() {
        try {
            Path dir = Files.createTempDirectory(Files.createDirectories(JkDirs.tmp()), "threads-");
            Path file = dir.resolve("threads.txt");
            try {
                ManagementFactory.getPlatformMXBean(HotSpotDiagnosticMXBean.class)
                        .dumpThreads(file.toString(), HotSpotDiagnosticMXBean.ThreadDumpFormat.TEXT_PLAIN);
                return Files.readString(file);
            } finally {
                Files.deleteIfExists(file);
                Files.deleteIfExists(dir);
            }
        } catch (IOException | RuntimeException e) {
            return "(no dump: " + e + ")";
        }
    }

    @Override
    public void close() {
        ended.countDown();
    }
}
