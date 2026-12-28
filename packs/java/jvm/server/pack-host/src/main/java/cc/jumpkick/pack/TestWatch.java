// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.HostLoad;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.plugin.protocol.JUnitUniqueIds;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;
import java.util.function.BiFunction;
import java.util.function.BooleanSupplier;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * One test JVM's hang watch: the runner writes an event when each test starts and
 * finishes, so a JVM that writes none and prints nothing for the window is taken for hung. HotSpot's own logging is
 * not counted ({@link JvmLogLine}): a JVM out of Metaspace whose tests stopped has JFR print a
 * warning every second, and was never taken for hung. What it was running is
 * known here (the tests started and not finished), and the JVM's threads are dumped before it is
 * killed, so the report names the test and where it stood.
 *
 * <p>The window ends with the runner's last event ({@link #returned}): its result is whole, and a
 * JVM silent in its shutdown after it (a suite's shutdown hook) is not hung. It has {@link
 * #EXIT_MS} to exit, and past that is ended ({@link Due#LINGERED}) with its results as they stand.
 * Whether the JVM was cut is decided under the watch's lock against that event: a cut decided
 * while the event was on its way (written and not read yet, or written while the threads were dumped) is void.
 */
final class TestWatch {

    /** A JVM that pulls classes may print nothing this long on a quiet host. */
    static final long DEFAULT_PULL_MS = 10 * 60_000L;

    /** A suite run whole in one JVM, this long. */
    static final long DEFAULT_SUITE_MS = 30 * 60_000L;

    /**
     * The JVM that lists a suite's test classes, this long: a listing takes well under a second, and
     * what holds one up (a static initialiser, an engine's own discovery) is the suite's code.
     */
    static final long DEFAULT_LISTING_MS = 2 * 60_000L;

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

    /** How long a JVM whose runner returned has to exit before it is ended. */
    static final long EXIT_MS = 60_000;

    /** What the watch says of a JVM still running at a look ({@link #due}). */
    enum Due {
        /** Nothing to do. */
        NONE,
        /** Silent for its window before its runner returned: taken for hung. */
        HUNG,
        /** Its runner returned and it has not exited within {@link #EXIT_MS}: ended, its results stand. */
        LINGERED
    }

    /** What the watch did to the JVM ({@link #act}). */
    enum Acted {
        NONE,
        /** Killed as hung, its runner not returned. */
        CUT,
        /** Killed after its runner returned: it did not exit. */
        ENDED
    }

    /** A test started and not finished: what the report names. */
    record Running(String uniqueId, @Nullable String display, long startNanos, int times) {}

    final long budgetMs;
    private final long bootMs;
    final long exitMs;
    private volatile long lastLine = Clock.SYSTEM.nanos();
    /** Set once the runner started its first test or container: the window counts from then on. */
    private volatile boolean begun;

    private final Map<String, Running> running = new ConcurrentHashMap<>();
    /** The containers and engines started and not ended. */
    private final Map<String, Running> open = new ConcurrentHashMap<>();
    /** Set once the JVM was taken for hung and its tests reported. */
    volatile boolean hung;

    /** When the runner said it returns ({@link #returned}); 0 until then. Guarded by this. */
    private long returnedAt;
    /** The status the runner returns. Guarded by this. */
    private int returnedExit;
    /** How many events the runner said came before its return. Guarded by this. */
    private long returnedEvents;
    /** What the watch did. Guarded by this. */
    private Acted acted = Acted.NONE;
    /** The JVM's threads as the watch took them before it killed it; null when it did not. */
    volatile @Nullable String dump;
    /** Whether a test or container the JVM ran failed. */
    private volatile boolean failed;

    TestWatch(long budgetMs) {
        this(budgetMs, BOOT_MS, EXIT_MS);
    }

    TestWatch(long budgetMs, long bootMs) {
        this(budgetMs, bootMs, EXIT_MS);
    }

    TestWatch(long budgetMs, long bootMs, long exitMs) {
        this.budgetMs = budgetMs;
        this.bootMs = bootMs;
        this.exitMs = exitMs;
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

    /** The window of the JVM that lists the classes: {@code [test] idle-timeout}, else a short one. */
    static long listingMs(long setting) {
        long ms = budgetMs(setting, true);
        if (setting > 0) return ms;
        return Math.min(
                ms,
                DEFAULT_LISTING_MS
                        * HostLoad.factor(
                                HostLoad.loadAverage(), Runtime.getRuntime().availableProcessors()));
    }

    /**
     * Wait for test JVM {@code proc}, killing it and its children when the execution is cancelled
     * or this watch says so ({@link #due}): taken for hung, or its runner returned and it did not
     * exit. Its threads are dumped before the kill, which the watch decides again under its lock
     * ({@link #act}). The JVM's exit status.
     */
    int await(Process proc, Path javaHome, BooleanSupplier cancelled) throws InterruptedException {
        try {
            while (!proc.waitFor(200, TimeUnit.MILLISECONDS)) {
                if (cancelled.getAsBoolean()) Processes.killTree(proc);
                else if (due() != Due.NONE)
                    act(threadDump(javaHome, proc.pid()), proc.toHandle(), () -> Processes.killTree(proc));
            }
            return proc.exitValue();
        } catch (InterruptedException e) {
            Processes.killTree(proc);
            throw e;
        }
    }

    /** Why a JVM that printed nothing for its window was killed. */
    String silence() {
        return "printed nothing for " + words(budgetMs)
                + ": taken for hung and killed (raise [test] idle-timeout if it is only slow)";
    }

    /** The JVM printed a line, or its runner wrote an event. */
    void line() {
        lastLine = Clock.SYSTEM.nanos();
    }

    /** The runner is up, and the window counts from now. */
    private void begun() {
        lastLine = Clock.SYSTEM.nanos();
        begun = true;
    }

    /** A container or an engine started. */
    void opened(String uniqueId, @Nullable String display) {
        begun();
        start(open, uniqueId, display);
    }

    /** A test (not a container) started. */
    void started(String uniqueId, @Nullable String display) {
        begun();
        start(running, uniqueId, display);
    }

    private static void start(Map<String, Running> in, String uniqueId, @Nullable String display) {
        in.merge(
                uniqueId,
                new Running(uniqueId, display, Clock.SYSTEM.nanos(), 1),
                (r, again) -> new Running(uniqueId, r.display(), r.startNanos(), r.times() + 1));
    }

    /**
     * A test or container finished or was skipped: one start of it is answered. One that did not
     * {@code pass} answers for the containers under it, which its engine need not end.
     */
    void ended(String uniqueId, boolean pass) {
        end(running, uniqueId);
        end(open, uniqueId);
        if (!pass) open.keySet().removeIf(id -> id.startsWith(uniqueId + "/"));
    }

    private static void end(Map<String, Running> in, String uniqueId) {
        in.computeIfPresent(
                uniqueId,
                (id, r) -> r.times() == 1 ? null : new Running(id, r.display(), r.startNanos(), r.times() - 1));
    }

    /** A test or container the JVM ran failed. */
    void failed() {
        failed = true;
    }

    /** Whether a test or container the JVM ran failed. */
    boolean anyFailed() {
        return failed;
    }

    /**
     * The runner returns {@code exit}, {@code events} events before this one: its result is whole,
     * and the window of silence is over.
     */
    synchronized void returned(int exit, long events) {
        if (returnedAt != 0) return;
        returnedEvents = events;
        returnedAt = Math.max(1, Clock.SYSTEM.nanos());
        returnedExit = exit;
    }

    /** Whether the runner said it returns. */
    synchronized boolean hasReturned() {
        return returnedAt != 0;
    }

    /** The status the runner said it returns; meaningful once {@link #hasReturned}. */
    synchronized int returnedExit() {
        return returnedExit;
    }

    /** How many events the runner said it wrote before its return; meaningful once {@link #hasReturned}. */
    synchronized long returnedEvents() {
        return returnedEvents;
    }

    /** What the watch did to the JVM. */
    synchronized Acted acted() {
        return acted;
    }

    /**
     * Whether the JVM has printed nothing for the window (never, with no window, or once its runner
     * returned); before its runner started anything, for the window or {@link #BOOT_MS}, whichever
     * is longer.
     */
    synchronized boolean overdue() {
        if (budgetMs <= 0 || hung || returnedAt != 0) return false;
        long window = begun ? budgetMs : Math.max(budgetMs, bootMs);
        return (Clock.SYSTEM.nanos() - lastLine) / 1_000_000 >= window;
    }

    /** What to do with the JVM, still running, at this look: nothing once the watch acted. */
    synchronized Due due() {
        if (acted != Acted.NONE) return Due.NONE;
        if (returnedAt != 0) {
            return exitMs >= 0 && (Clock.SYSTEM.nanos() - returnedAt) / 1_000_000 >= exitMs ? Due.LINGERED : Due.NONE;
        }
        return overdue() ? Due.HUNG : Due.NONE;
    }

    /**
     * Act on what {@link #due} said, the JVM's threads taken since as {@code dump}: under the
     * watch's lock, the look taken again, so the runner's return and the JVM's exit are weighed
     * against the kill at once. A cut whose runner returned while its threads were dumped is no cut
     * (the JVM has its {@link #EXIT_MS} from then); a JVM already gone is left to its exit. Returns
     * what was done; {@code kill} runs only when something was.
     */
    synchronized Acted act(String dump, ProcessHandle proc, Runnable kill) {
        if (acted != Acted.NONE || !proc.isAlive()) return Acted.NONE;
        Due now = due();
        if (now == Due.NONE) return Acted.NONE;
        acted = now == Due.HUNG ? Acted.CUT : Acted.ENDED;
        this.dump = dump;
        kill.run();
        return acted;
    }

    /** The tests running now, the longest-running first. */
    List<Running> running() {
        return longest(running);
    }

    private static List<Running> longest(Map<String, Running> of) {
        List<Running> out = new ArrayList<>(of.values());
        out.sort(Comparator.comparingLong(Running::startNanos));
        return out;
    }

    /** The tests running now as part of a sentence, ", in a(), b()"; "" for none. */
    String within() {
        List<String> names = new ArrayList<>();
        for (Running t : running()) names.add(t.display() == null ? t.uniqueId() : t.display());
        return names.isEmpty() ? "" : ", in " + String.join(", ", names);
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
     *
     * <p>jcmd writes to a file, never to a pipe this process reads: {@code pid} may be this process
     * ({@link SilentCall}), whose Java threads all stand still while its dump is written. A pipe's
     * reader is one of them, so a dump the pipe does not hold would never end, nor this JVM go on.
     */
    static String threadDump(Path javaHome, long pid) {
        Path jcmd = javaHome.resolve("bin").resolve(Os.isWindows() ? "jcmd.exe" : "jcmd");
        if (!Files.isRegularFile(jcmd)) return "(no thread dump: " + jcmd + " does not exist)";
        Path file = null;
        try {
            file = Files.createTempFile(Files.createDirectories(JkDirs.tmp()), "threads-", ".txt");
            Process p = ChildEnv.start(new ProcessBuilder(jcmd.toString(), Long.toString(pid), "Thread.print")
                    .redirectErrorStream(true)
                    .redirectOutput(file.toFile()));
            p.getOutputStream().close();
            if (!p.waitFor(DUMP_MS, TimeUnit.MILLISECONDS)) {
                p.destroyForcibly().waitFor(5, TimeUnit.SECONDS);
                return "(no thread dump: jcmd took longer than " + words(DUMP_MS) + ")";
            }
            String text = new String(Files.readAllBytes(file), StandardCharsets.UTF_8);
            if (p.exitValue() != 0) return "(no thread dump: jcmd exited " + p.exitValue() + ": " + text.strip() + ")";
            return text;
        } catch (IOException e) {
            return "(no thread dump: " + e + ")";
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return "(no thread dump: interrupted)";
        } finally {
            try {
                if (file != null) Files.deleteIfExists(file);
            } catch (IOException e) {
                // Windows, a killed jcmd not gone yet: one small file stays in jk's own tmp.
            }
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

    /**
     * The report of this JVM, hung, with {@code dump} its threads and {@code before} what it had run
     * out of by then ({@link TestJvmEnd#before}); {@code testId} reads a unique id.
     */
    Report report(
            String dump,
            @Nullable String held,
            String before,
            BiFunction<String, String, @Nullable Map<String, Object>> testId) {
        String why = silence() + before;
        return report(running(), dump, held, testId, "java.util.concurrent.TimeoutException", why);
    }

    /**
     * The report of this JVM, exited {@code exit} by itself before its runner returned: the tests it
     * was running did not finish, and no later one ran. {@code death} is what it said it died of, the
     * end of a sentence ("" when it said nothing: something ended it).
     */
    Report exitedEarly(int exit, String death, BiFunction<String, String, @Nullable Map<String, Object>> testId) {
        return report(
                running(),
                "",
                null,
                testId,
                null,
                "exited " + exit + " before the suite finished"
                        + (death.isEmpty()
                                ? ": a test, or code it calls, ended the JVM (System.exit or Runtime.halt), and the"
                                        + " tests after it never ran; run what exits in a process of its own"
                                : death));
    }

    /**
     * The report of this JVM, its runner returned and its results read to the end, when they do not
     * add up: each test that started as often as it did not end, else each innermost container, and what {@code missing} says was
     * not read ({@link ResultsTail#missing}). Null when they do. The cases are {@code aborted}: what
     * they did is not known, so none of them passed, and none failed.
     */
    @Nullable
    Report lost(@Nullable String missing, BiFunction<String, String, @Nullable Map<String, Object>> testId) {
        List<Running> left = running();
        String what = left.isEmpty() ? "container" : "test";
        if (left.isEmpty()) {
            left = longest(open);
            left.removeIf(c -> open.keySet().stream().anyMatch(id -> id.startsWith(c.uniqueId() + "/")));
        }
        if (left.isEmpty() && missing == null) return null;
        String why = "lost results: a " + what + " that started never reported its end"
                + ", so whether it passed is not known and the run fails";
        if (missing != null) why = "lost results: " + missing + ", so the run fails";
        Report r = report(left, "", null, testId, null, why);
        for (Map<String, Object> c : r.cases()) c.put("outcome", "aborted");
        return r;
    }

    private static Report report(
            List<Running> left,
            String dump,
            @Nullable String held,
            BiFunction<String, String, @Nullable Map<String, Object>> testId,
            @Nullable String exception,
            String why) {
        List<Map<String, Object>> cases = new ArrayList<>();
        List<String> named = new ArrayList<>();
        for (Running t : left) {
            String display = caseDisplay(t.uniqueId(), t.display());
            Map<String, Object> id = testId.apply(t.uniqueId(), display);
            named.add(display == null ? t.uniqueId() : display);
            cases.add(failed(
                    id == null ? J.obj("container", new ArrayList<Object>(List.of(t.uniqueId()))) : id,
                    exception,
                    (exception == null ? "the test JVM running it " : "the test ") + why,
                    relevant(dump, classesOf(t.uniqueId()))));
        }
        if (cases.isEmpty()) {
            String what = held != null && !held.isEmpty() ? held : "the suite";
            named.add(what);
            cases.add(failed(
                    J.obj("container", new ArrayList<Object>(List.of(what))),
                    exception,
                    "the test JVM running " + what + " " + why,
                    relevant(dump, held == null ? List.of() : List.of(held))));
        }
        return new Report(cases, named, why);
    }

    private static Map<String, Object> failed(
            Map<String, Object> test, @Nullable String exception, String message, String stack) {
        return J.obj(
                "test",
                test,
                "outcome",
                "failed",
                "message",
                message,
                "exception",
                exception,
                "stack",
                stack.isEmpty() ? null : stack);
    }
}
