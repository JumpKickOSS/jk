// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.jsonl.MiniJson;
import java.io.BufferedOutputStream;
import java.io.BufferedReader;
import java.io.BufferedWriter;
import java.io.Closeable;
import java.io.IOException;
import java.io.OutputStream;
import java.io.UncheckedIOException;
import java.nio.ByteBuffer;
import java.nio.channels.FileChannel;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * The cases one suite reported, held at a few dozen bytes each: every case's JSON line goes to a
 * spool file beside the results as it arrives, and only what the counts and a heap retry read
 * stays in the driver's heap (its container path, shared by every case of that container, its
 * outcome and duration). A suite of 85,000 cases (commons-lang) held as maps ran the {@code junit}
 * driver out of its heap; the results file is written from the spool, line by line, in the
 * neutral {@code jk:jsonl} form ({@link CaseReport}), which jkd reads itself.
 *
 * <p>A class whose every case passed or was skipped is final once its container ends: nothing
 * later drops or replaces it (only failed classes run again apart, and only what a JVM held when it
 * ran out of heap runs again). Such a class's cases and containers go to the live report ({@link
 * #liveTo}) at once, which jkd reads while the suite runs, and are left out of the results file:
 * guava's 864,000 cases of one JVM were read, journaled and sent after it ended, 45 s of a step
 * that ends with its last JVM.
 *
 * <p>Thread-safe: test JVMs of a split suite report at once.
 */
final class CaseSpool implements Closeable {

    private static final byte PASSED = 0;
    private static final byte FAILED = 1;
    private static final byte SKIPPED = 2;
    /** Its result was lost: it counts as failed does, and nothing it does later is a pass on a rerun. */
    private static final byte ABORTED = 3;

    /** One reported case: its line is the spool's line at the same index. */
    private static final class Row {
        final List<Object> path;
        final byte outcome;
        final long ms;
        /** Where its line starts in the spool file, and its bytes (the newline included). */
        final long at;

        final int len;
        boolean dropped;
        /** Written to the live report with its class: left out of the results file. */
        boolean published;

        Row(List<Object> path, byte outcome, long ms, long at, int len) {
            this.path = path;
            this.outcome = outcome;
            this.ms = ms;
            this.at = at;
            this.len = len;
        }

        /** Whether it keeps its class from passing. */
        boolean red() {
            return outcome == FAILED || outcome == ABORTED;
        }
    }

    private final Path file;
    private final List<Row> rows = new ArrayList<>();
    private final Map<List<Object>, List<Object>> paths = new HashMap<>();
    /** One instance of each container name: a suite's paths share their class and outer suites. */
    private final Map<Object, Object> names = new HashMap<>();

    private final OutputStream out;
    /** The bytes written to the spool file. */
    private long written;
    /** The spool file read back, once a class is published; null until then. */
    private @Nullable FileChannel reread;

    private int live;
    private int failed;

    /** The cases that failed before a rerun began ({@link #key}): a rerun's passing them is attempt 2. */
    private final Set<String> failedKeys = new HashSet<>();
    /** The row a rerun began at ({@link #retryFrom}); -1 while none runs. */
    private int retryMark = -1;
    /** The top-level containers that passed when run again, their container marked so. */
    private final Set<String> passedOnRerun = new HashSet<>();

    /** The live report, once {@link #liveTo} opened it; null while classes are not published. */
    private @Nullable OutputStream liveReport;
    /** Whether a class may be published: no selection of methods, which a heap retry runs whole. */
    private boolean publishing;
    /**
     * The rows of each top-level class still running that may yet be published: their lines are
     * read back from the spool file when it is (held in memory, guava-testlib's classes of a
     * hundred thousand cases ran the host out of heap).
     */
    private final Map<String, List<Row>> pending = new HashMap<>();
    /** The top-level classes that will not be published: one failed, or rows of it were dropped. */
    private final Set<String> held = new HashSet<>();
    /** The top-level classes published. */
    private final Set<String> published = new HashSet<>();

    /** A spool at {@code file}, emptied. */
    CaseSpool(Path file) throws IOException {
        this.file = file;
        Files.createDirectories(file.getParent());
        this.out = new BufferedOutputStream(Files.newOutputStream(file), 64 << 10);
    }

    /** Spool {@code reported} (a neutral case: {@code test}, {@code outcome}, {@code durationMs}, …). */
    synchronized void add(Map<String, Object> reported) {
        Map<String, Object> c = reported;
        @SuppressWarnings("unchecked")
        List<Object> path = (List<Object>) J.map(c, "test").get("container");
        List<Object> canonical = new ArrayList<>(path.size());
        for (Object name : path) canonical.add(names.computeIfAbsent(name, k -> k));
        List<Object> shared = paths.computeIfAbsent(List.copyOf(canonical), k -> k);
        byte outcome = switch (String.valueOf(c.get("outcome"))) {
            case "failed" -> FAILED;
            case "skipped" -> SKIPPED;
            case "aborted" -> ABORTED;
            default -> PASSED;
        };
        if (retryMark < 0 && outcome == FAILED) failedKeys.add(key(path, c));
        if (retryMark >= 0 && outcome == PASSED && failedKeys.contains(key(path, c))) {
            c = new LinkedHashMap<>(c);
            c.put("attempt", 2);
        }
        byte[] line = (MiniJson.write(J.obj("type", "test-case", "result", c)) + "\n").getBytes(StandardCharsets.UTF_8);
        try {
            out.write(line);
        } catch (IOException e) {
            throw new UncheckedIOException("test results spool " + file, e);
        }
        Row row = new Row(shared, outcome, J.num(c, "durationMs", 0), written, line.length);
        written += line.length;
        rows.add(row);
        live++;
        if (row.red()) failed++;
        if (publishable() && !shared.isEmpty()) {
            String top = String.valueOf(shared.getFirst());
            if (row.red() || published.contains(top)) {
                hold(top);
            } else if (!held.contains(top)) {
                pending.computeIfAbsent(top, k -> new ArrayList<>()).add(row);
            }
        }
    }

    /**
     * Publish to {@code file} from now on, created empty: the cases of a class that ends with none
     * failed ({@link #published}), when {@code publishing} (a selection of methods runs a class
     * again whole after a heap retry, so nothing of it is final until the suite ends).
     */
    synchronized void liveTo(Path file, boolean publishing) throws IOException {
        Files.createDirectories(file.getParent());
        this.liveReport = new BufferedOutputStream(Files.newOutputStream(file), 64 << 10);
        this.publishing = publishing;
    }

    /** Whether a class may be published now: a live report open, publishing on, no rerun running. */
    private boolean publishable() {
        return liveReport != null && publishing && retryMark < 0;
    }

    /** {@code top} will not be published: what it reported waits for the results file. */
    private void hold(String top) {
        held.add(top);
        pending.remove(top);
    }

    /**
     * The top-level class {@code top} ended in a test JVM: when none of its cases failed, its cases
     * and a container for every path under it go to the live report, in one write, and are left out
     * of the results file.
     */
    synchronized void published(String top) {
        List<Row> rows = pending.remove(top);
        OutputStream w = liveReport;
        if (rows == null || w == null || !publishable() || held.contains(top) || published.contains(top)) return;
        try {
            out.flush();
            FileChannel in = reread;
            if (in == null) reread = in = FileChannel.open(file, StandardOpenOption.READ);
            // A class's lines lie in runs (one JVM reports a class at a time): one read per run.
            int i = 0;
            while (i < rows.size()) {
                int j = i + 1;
                long end = rows.get(i).at + rows.get(i).len;
                while (j < rows.size() && rows.get(j).at == end && end - rows.get(i).at < (1 << 20)) {
                    end += rows.get(j).len;
                    j++;
                }
                ByteBuffer run = ByteBuffer.allocate((int) (end - rows.get(i).at));
                while (run.hasRemaining()) {
                    if (in.read(run, rows.get(i).at + run.position()) < 0)
                        throw new IOException("test results spool " + file + " ends early");
                }
                w.write(run.array(), 0, run.position());
                i = j;
            }
            for (String c : containerLines(rows, false)) w.write((c + "\n").getBytes(StandardCharsets.UTF_8));
            w.flush();
        } catch (IOException e) {
            hold(top);
            return; // the results file has it
        }
        for (Row r : rows) r.published = true;
        published.add(top);
    }

    /** The cases still counted that failed or whose result was lost. */
    synchronized long failed() {
        return failed;
    }

    /** Whether no case is counted. */
    synchronized boolean isEmpty() {
        return live == 0;
    }

    /** Drop every case so far: a suite running again replaces them. */
    synchronized void clear() {
        drop(r -> true);
    }

    /** Drop the cases under the top-level containers {@code classes}: those classes run again. */
    synchronized void dropClasses(Set<String> classes) {
        drop(r -> !r.path.isEmpty() && classes.contains(String.valueOf(r.path.getFirst())));
    }

    /** The top-level containers with a failed case among those kept. */
    synchronized Set<String> failedClasses() {
        Set<String> out = new HashSet<>();
        for (Row r : rows) {
            if (!r.dropped && r.red() && !r.path.isEmpty()) out.add(String.valueOf(r.path.getFirst()));
        }
        return out;
    }

    /**
     * Begin a rerun of failed classes: the row it starts at, which {@link #classesFrom}, {@link
     * #failedClassesFrom} and {@link #settleRetry} take. A case that failed before and passes from
     * here on is reported at attempt 2.
     */
    synchronized int retryFrom() {
        retryMark = rows.size();
        return retryMark;
    }

    /** The top-level containers reported from row {@code mark} on. */
    synchronized Set<String> classesFrom(int mark) {
        return classesFrom(mark, false);
    }

    /** The top-level containers with a failed case from row {@code mark} on. */
    synchronized Set<String> failedClassesFrom(int mark) {
        return classesFrom(mark, true);
    }

    private Set<String> classesFrom(int mark, boolean failedOnly) {
        Set<String> out = new HashSet<>();
        for (int i = mark; i < rows.size(); i++) {
            Row r = rows.get(i);
            if (!r.dropped && !r.path.isEmpty() && (!failedOnly || r.red())) out.add(String.valueOf(r.path.getFirst()));
        }
        return out;
    }

    /**
     * End the rerun begun at row {@code mark}: the classes that {@code passed} keep the rerun's
     * cases (their container marked {@code passedOnRerun}), those {@code still} failing their
     * first cases, so each is reported once.
     */
    synchronized void settleRetry(int mark, Set<String> passed, Set<String> still) {
        for (int i = 0; i < rows.size(); i++) {
            Row r = rows.get(i);
            if (r.dropped || r.path.isEmpty()) continue;
            String top = String.valueOf(r.path.getFirst());
            if (i < mark ? passed.contains(top) : still.contains(top)) dropRow(r);
        }
        passedOnRerun.addAll(passed);
        retryMark = -1;
    }

    /** A case's identity across runs: its container path and case. */
    private static String key(List<Object> path, Map<String, Object> c) {
        return path + "\u001f" + J.map(c, "test").get("case");
    }

    /** Drop the cases under every top-level container but {@code kept}: the others run again. */
    synchronized void dropClassesExcept(Set<String> kept) {
        drop(r -> r.path.isEmpty() || !kept.contains(String.valueOf(r.path.getFirst())));
    }

    private void drop(Predicate<Row> which) {
        for (Row r : rows) {
            if (!r.dropped && which.test(r)) dropRow(r);
        }
    }

    private void dropRow(Row r) {
        if (!r.path.isEmpty()) {
            String top = String.valueOf(r.path.getFirst());
            if (!published.contains(top)) pending.remove(top);
        }
        r.dropped = true;
        live--;
        if (r.red()) failed--;
    }

    /**
     * Write the counted cases not published, then a container for every parent path of theirs
     * with its counts, then the {@code diagnostics} of the run, as JSON lines to {@code results}.
     */
    synchronized void writeTo(Path results, List<Map<String, Object>> diagnostics) throws IOException {
        out.flush();
        if (liveReport != null) liveReport.flush();
        List<Row> kept = new ArrayList<>();
        try (BufferedReader in = Files.newBufferedReader(file, StandardCharsets.UTF_8);
                BufferedWriter w = Files.newBufferedWriter(results, StandardCharsets.UTF_8)) {
            for (Row r : rows) {
                String line = in.readLine();
                if (line == null) throw new IOException("test results spool " + file + " ends early");
                if (r.dropped || r.published) continue;
                w.write(line);
                w.write('\n');
                kept.add(r);
            }
            for (String c : containerLines(kept, true)) {
                w.write(c);
                w.write('\n');
            }
            for (Map<String, Object> d : diagnostics) {
                w.write(MiniJson.write(J.obj("type", "diagnostic", "diagnostic", d)));
                w.write('\n');
            }
        }
    }

    /**
     * A container line for every parent path of {@code of}, with its counts, in the order the paths
     * first appear; a top-level one that passed on a rerun marked so when {@code rerun} says to.
     */
    private List<String> containerLines(List<Row> of, boolean rerun) {
        Map<List<Object>, long[]> containers = new LinkedHashMap<>();
        for (Row r : of) {
            if (r.dropped) continue;
            for (int i = 1; i <= r.path.size(); i++) {
                long[] n = containers.computeIfAbsent(r.path.subList(0, i), k -> new long[4]);
                n[0]++;
                if (r.red()) n[1]++;
                if (r.outcome == SKIPPED) n[2]++;
                n[3] += r.ms;
            }
        }
        List<String> out = new ArrayList<>(containers.size());
        for (Map.Entry<List<Object>, long[]> e : containers.entrySet()) {
            long[] n = e.getValue();
            boolean again = rerun
                    && e.getKey().size() == 1
                    && passedOnRerun.contains(String.valueOf(e.getKey().getFirst()));
            out.add(MiniJson.write(J.obj(
                    "type",
                    "test-container",
                    "result",
                    J.obj(
                            "container",
                            new ArrayList<>(e.getKey()),
                            "tests",
                            n[0],
                            "failed",
                            n[1],
                            "skipped",
                            n[2],
                            "durationMs",
                            n[3],
                            "passedOnRerun",
                            again ? true : null))));
        }
        return out;
    }

    /** Close and remove the spool. */
    @Override
    public synchronized void close() throws IOException {
        try {
            out.close();
            if (liveReport != null) liveReport.close();
            if (reread != null) reread.close();
        } finally {
            Files.deleteIfExists(file);
        }
    }
}
