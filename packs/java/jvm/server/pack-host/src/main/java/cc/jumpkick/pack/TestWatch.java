// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.HostLoad;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.plugin.protocol.JUnitUniqueIds;
import cc.jumpkick.run.JkThreads;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.BiFunction;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * One test JVM's hang watch, as jk's launcher watches its forks ({@code PluginProcess}'s watchdog
 * over {@code TestWorkerEnv}'s windows): the runner prints a line when each test starts and
 * finishes, so a JVM that prints nothing for the window is taken for hung. HotSpot's own logging is
 * not counted ({@link JvmLogLine}): a JVM out of Metaspace whose tests stopped has JFR print a
 * warning every second, and was never taken for hung. What it was running is
 * known here (the tests started and not finished), and the JVM's threads are dumped before it is
 * killed, so the report names the test and where it stood.
 */
final class TestWatch {

    /** A JVM that pulls classes may print nothing this long on a quiet host ({@code TestWorkerEnv.DEFAULT_IDLE_MS}). */
    static final long DEFAULT_PULL_MS = 10 * 60_000L;

    /** A suite run whole in one JVM, this long ({@code TestWorkerEnv.DEFAULT_SUITE_IDLE_MS}). */
    static final long DEFAULT_SUITE_MS = 30 * 60_000L;

    /** How long a thread dump may take before the JVM is killed without one. */
    static final long DUMP_MS = 30_000;

    /** The most lines of a thread dump a report carries. */
    static final int DUMP_LINES = 4_000;

    /**
     * Until its runner starts a test or container, a JVM is booting (loading the runner, the
     * engines, a launcher listener of the suite's): it is taken for hung only after this long or
     * the window, whichever is longer. A short window as written counted from the JVM's start cut
     * one still loading JUnit's launcher on a loaded CI runner (0.7 s of CPU in 3.8 s), before any
     * test had started: a JVM slow to boot is not a hung test.
     */
    static final long BOOT_MS = 60_000;

    /** A test started and not finished: what the report names. */
    record Running(String uniqueId, @Nullable String display, long startNanos) {}

    final long budgetMs;
    private final long bootMs;
    private volatile long lastLine = Clock.SYSTEM.nanos();
    /** Set once the runner started its first test or container: the window counts from then on. */
    private volatile boolean begun;

    private final Map<String, Running> running = new ConcurrentHashMap<>();
    /** Set once the JVM was taken for hung and its tests reported. */
    volatile boolean hung;

    TestWatch(long budgetMs) {
        this(budgetMs, BOOT_MS);
    }

    TestWatch(long budgetMs, long bootMs) {
        this.budgetMs = budgetMs;
        this.bootMs = bootMs;
    }

    /**
     * The window: {@code [test] idle-timeout} as written when set; else a variable's ({@code
     * JK_TEST_WORKER_IDLE_MS}, as jk's launcher reads it; 0 turns the watch off); else jk's
     * default, a pull JVM's stretched by the host's load per processor ({@link HostLoad}).
     */
    static long budgetMs(long setting, boolean pulled) {
        if (setting > 0) return setting;
        String env = ProcessEnv.get("JK_TEST_WORKER_IDLE_MS");
        if (env != null && !env.isBlank()) {
            try {
                return Math.max(0, Long.parseLong(env.trim()));
            } catch (NumberFormatException ignored) {
                // an unreadable setting is no setting
            }
        }
        if (!pulled) return DEFAULT_SUITE_MS;
        return DEFAULT_PULL_MS
                * HostLoad.factor(HostLoad.loadAverage(), Runtime.getRuntime().availableProcessors());
    }

    /** The JVM printed a line. */
    void line() {
        lastLine = Clock.SYSTEM.nanos();
    }

    /** A container started: the runner is up, and the window counts from now. */
    void begun() {
        lastLine = Clock.SYSTEM.nanos();
        begun = true;
    }

    /** A test (not a container) started. */
    void started(String uniqueId, @Nullable String display) {
        begun();
        running.put(uniqueId, new Running(uniqueId, display, Clock.SYSTEM.nanos()));
    }

    /** A test or container finished or was skipped. */
    void ended(String uniqueId) {
        running.remove(uniqueId);
    }

    /**
     * Whether the JVM has printed nothing for the window (never, with no window); before its runner
     * started anything, for the window or {@link #BOOT_MS}, whichever is longer.
     */
    boolean overdue() {
        if (budgetMs <= 0 || hung) return false;
        long window = begun ? budgetMs : Math.max(budgetMs, bootMs);
        return (Clock.SYSTEM.nanos() - lastLine) / 1_000_000 >= window;
    }

    /** The tests running now, the longest-running first. */
    List<Running> running() {
        List<Running> out = new ArrayList<>(running.values());
        out.sort(Comparator.comparingLong(Running::startNanos));
        return out;
    }

    /** The window in words: "10 minutes", "3 s". */
    static String words(long ms) {
        if (ms < 60_000) return Math.max(1, ms / 1000) + " s";
        long min = ms / 60_000;
        return min + (min == 1 ? " minute" : " minutes");
    }

    /**
     * The threads of JVM {@code pid} (of the JDK at {@code javaHome}) as {@code jcmd Thread.print}
     * prints them; a line saying why when there is none (no jcmd in a runtime image, an attach
     * refused, a dump that took longer than {@link #DUMP_MS}).
     */
    static String threadDump(Path javaHome, long pid) {
        Path jcmd = javaHome.resolve("bin").resolve(Os.isWindows() ? "jcmd.exe" : "jcmd");
        if (!Files.isRegularFile(jcmd)) return "(no thread dump: " + jcmd + " does not exist)";
        try {
            Process p = ChildEnv.start(
                    new ProcessBuilder(jcmd.toString(), Long.toString(pid), "Thread.print").redirectErrorStream(true));
            p.getOutputStream().close();
            Future<byte[]> out = JkThreads.platform().submit(() -> readAll(p.getInputStream()));
            if (!p.waitFor(DUMP_MS, TimeUnit.MILLISECONDS)) {
                p.destroyForcibly();
                return "(no thread dump: jcmd took longer than " + words(DUMP_MS) + ")";
            }
            String text = new String(out.get(5, TimeUnit.SECONDS), StandardCharsets.UTF_8);
            if (p.exitValue() != 0) return "(no thread dump: jcmd exited " + p.exitValue() + ": " + text.strip() + ")";
            return text;
        } catch (IOException | ExecutionException | TimeoutException e) {
            return "(no thread dump: " + e + ")";
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return "(no thread dump: interrupted)";
        }
    }

    private static byte[] readAll(InputStream in) throws IOException {
        try (in) {
            ByteArrayOutputStream buf = new ByteArrayOutputStream();
            in.transferTo(buf);
            return buf.toByteArray();
        }
    }

    private static final Pattern THREAD_HEADER = Pattern.compile("^\"[^\"]*\"");

    /**
     * The threads of {@code dump} whose frames name one of {@code classes} (the hung tests'
     * classes, by binary name or as their outer class), else the {@code main} thread's, else the
     * whole dump: the stack a report shows.
     */
    static String relevant(String dump, List<String> classes) {
        List<String> threads = new ArrayList<>();
        StringBuilder cur = null;
        for (String line : dump.split("\\R")) {
            if (THREAD_HEADER.matcher(line).find()) {
                if (cur != null) threads.add(cur.toString());
                cur = new StringBuilder();
            }
            if (cur != null) cur.append(line).append('\n');
        }
        if (cur != null) threads.add(cur.toString());
        List<String> hit = new ArrayList<>();
        for (String t : threads) {
            for (String c : classes) {
                if (!c.isBlank() && (t.contains("at " + c + ".") || t.contains("at " + c + "$"))) {
                    hit.add(t.strip());
                    break;
                }
            }
        }
        if (hit.isEmpty()) {
            for (String t : threads) if (t.startsWith("\"main\"")) hit.add(t.strip());
        }
        return hit.isEmpty() ? dump.strip() : String.join("\n\n", hit);
    }

    private static final Pattern CLASS_SEGMENT = Pattern.compile("\\[class:([^\\]]+)\\]");

    /** The classes a JUnit unique id names ({@code [class:a.B]/[nested-class:C]} gives a.B and a.B$C). */
    static List<String> classesOf(String uniqueId) {
        List<String> out = new ArrayList<>();
        Matcher m = CLASS_SEGMENT.matcher(uniqueId);
        while (m.find()) out.add(m.group(1));
        Matcher nested = Pattern.compile("\\[nested-class:([^\\]]+)\\]").matcher(uniqueId);
        String outer = out.isEmpty() ? null : out.getFirst();
        while (outer != null && nested.find()) {
            outer = outer + "$" + nested.group(1);
            out.add(outer);
        }
        return out;
    }

    /**
     * The display name a running test's case is named by, as the runner names a finished one
     * ({@code LauncherPath.putIdentity}): only where its unique id names no class and no method (a
     * Spock feature, a Cucumber scenario) or the method is one invocation of several ({@code m()[1]});
     * null otherwise, so a hung test's case is the case its finish would have been. A start carries
     * the display name whatever the id, unparsed: the runner no longer parses every start's id.
     */
    static @Nullable String caseDisplay(String uniqueId, @Nullable String display) {
        if (display == null || display.isBlank()) return null;
        String method = JUnitUniqueIds.methodOf(uniqueId);
        boolean unnamed = method.isEmpty() && JUnitUniqueIds.classOf(uniqueId).isEmpty();
        return unnamed || method.endsWith("]") ? display : null;
    }

    /** What a hung JVM's report says: a failed case per running test (else for {@code held}, else the suite), and their names. */
    record Report(List<Map<String, Object>> cases, List<String> named, String why) {}

    /** The report of this JVM, hung, with {@code dump} its threads; {@code testId} reads a unique id. */
    Report report(
            String dump, @Nullable String held, BiFunction<String, String, @Nullable Map<String, Object>> testId) {
        String why = "printed nothing for " + words(budgetMs)
                + ": taken for hung and killed (raise [java.test] idle-timeout if it is only slow)";
        List<Map<String, Object>> cases = new ArrayList<>();
        List<String> named = new ArrayList<>();
        for (Running t : running()) {
            String display = caseDisplay(t.uniqueId(), t.display());
            Map<String, Object> id = testId.apply(t.uniqueId(), display);
            named.add(display == null ? t.uniqueId() : display);
            cases.add(failed(
                    id == null ? J.obj("container", new ArrayList<Object>(List.of(t.uniqueId()))) : id,
                    "the test " + why,
                    relevant(dump, classesOf(t.uniqueId()))));
        }
        if (cases.isEmpty()) {
            String what = held != null && !held.isEmpty() ? held : "the suite";
            named.add(what);
            cases.add(failed(
                    J.obj("container", new ArrayList<Object>(List.of(what))),
                    "the test JVM running " + what + " " + why,
                    relevant(dump, held == null ? List.of() : List.of(held))));
        }
        return new Report(cases, named, why);
    }

    private static Map<String, Object> failed(Map<String, Object> test, String message, String stack) {
        return J.obj(
                "test",
                test,
                "outcome",
                "failed",
                "message",
                message,
                "exception",
                "java.util.concurrent.TimeoutException",
                "stack",
                stack);
    }
}
