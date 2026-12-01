// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.jsonl.MiniJson;
import java.io.BufferedReader;
import java.io.BufferedWriter;
import java.io.Closeable;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;

/**
 * The cases one suite reported, held at a few dozen bytes each: every case's JSON line goes to a
 * spool file beside the results as it arrives, and only what the counts and a heap retry read
 * stays in the driver's heap (its container path, shared by every case of that container, its
 * outcome and duration). A suite of 85,000 cases (commons-lang) held as maps ran the {@code junit}
 * driver out of its heap; the results file is written from the spool, line by line, in the
 * neutral {@code jk:jsonl} form ({@link CaseReport}), which jkd reads itself.
 *
 * <p>Thread-safe: test JVMs of a split suite report at once.
 */
final class CaseSpool implements Closeable {

    private static final byte PASSED = 0;
    private static final byte FAILED = 1;
    private static final byte SKIPPED = 2;

    /** One reported case: its line is the spool's line at the same index. */
    private static final class Row {
        final List<Object> path;
        final byte outcome;
        final long ms;
        boolean dropped;

        Row(List<Object> path, byte outcome, long ms) {
            this.path = path;
            this.outcome = outcome;
            this.ms = ms;
        }
    }

    private final Path file;
    private final List<Row> rows = new ArrayList<>();
    private final Map<List<Object>, List<Object>> paths = new HashMap<>();
    /** One instance of each container name: a suite's paths share their class and outer suites. */
    private final Map<Object, Object> names = new HashMap<>();

    private BufferedWriter out;
    private int live;
    private int failed;

    /** A spool at {@code file}, emptied. */
    CaseSpool(Path file) throws IOException {
        this.file = file;
        Files.createDirectories(file.getParent());
        this.out = Files.newBufferedWriter(file, StandardCharsets.UTF_8);
    }

    /** Spool {@code c} (a neutral case: {@code test}, {@code outcome}, {@code durationMs}, …). */
    synchronized void add(Map<String, Object> c) {
        @SuppressWarnings("unchecked")
        List<Object> path = (List<Object>) J.map(c, "test").get("container");
        List<Object> canonical = new ArrayList<>(path.size());
        for (Object name : path) canonical.add(names.computeIfAbsent(name, k -> k));
        List<Object> shared = paths.computeIfAbsent(List.copyOf(canonical), k -> k);
        byte outcome =
                switch (String.valueOf(c.get("outcome"))) {
                    case "failed" -> FAILED;
                    case "skipped" -> SKIPPED;
                    default -> PASSED;
                };
        try {
            out.write(MiniJson.write(J.obj("type", "test-case", "result", c)));
            out.write('\n');
        } catch (IOException e) {
            throw new UncheckedIOException("test results spool " + file, e);
        }
        rows.add(new Row(shared, outcome, J.num(c, "durationMs", 0)));
        live++;
        if (outcome == FAILED) failed++;
    }

    /** The failed cases still counted. */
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
            if (!r.dropped && r.outcome == FAILED && !r.path.isEmpty()) out.add(String.valueOf(r.path.getFirst()));
        }
        return out;
    }

    /** Drop the cases under every top-level container but {@code kept}: the others run again. */
    synchronized void dropClassesExcept(Set<String> kept) {
        drop(r -> r.path.isEmpty() || !kept.contains(String.valueOf(r.path.getFirst())));
    }

    private void drop(Predicate<Row> which) {
        for (Row r : rows) {
            if (r.dropped || !which.test(r)) continue;
            r.dropped = true;
            live--;
            if (r.outcome == FAILED) failed--;
        }
    }

    /**
     * Write the counted cases, then a container for every parent path with its counts, as JSON
     * lines to {@code results} (the order the report has always had).
     */
    synchronized void writeTo(Path results) throws IOException {
        out.flush();
        Map<List<Object>, long[]> containers = new LinkedHashMap<>();
        try (BufferedReader in = Files.newBufferedReader(file, StandardCharsets.UTF_8);
                BufferedWriter w = Files.newBufferedWriter(results, StandardCharsets.UTF_8)) {
            for (Row r : rows) {
                String line = in.readLine();
                if (line == null) throw new IOException("test results spool " + file + " ends early");
                if (r.dropped) continue;
                w.write(line);
                w.write('\n');
                for (int i = 1; i <= r.path.size(); i++) {
                    long[] n = containers.computeIfAbsent(r.path.subList(0, i), k -> new long[4]);
                    n[0]++;
                    if (r.outcome == FAILED) n[1]++;
                    if (r.outcome == SKIPPED) n[2]++;
                    n[3] += r.ms;
                }
            }
            for (Map.Entry<List<Object>, long[]> e : containers.entrySet()) {
                long[] n = e.getValue();
                w.write(MiniJson.write(J.obj(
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
                                n[3]))));
                w.write('\n');
            }
        }
    }

    /** Close and remove the spool. */
    @Override
    public synchronized void close() throws IOException {
        try {
            out.close();
        } finally {
            Files.deleteIfExists(file);
        }
    }
}
