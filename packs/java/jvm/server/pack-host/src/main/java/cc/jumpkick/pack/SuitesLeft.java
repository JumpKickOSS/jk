// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The suites a run whose caller named none left out, as its test JVMs counted them ({@code
 * suite_left} events of jk's runner). They are written among the results, so a run answered from
 * the cache says them as the run itself did: one diagnostic line of code {@value #CODE} per
 * suite, which jkd sums over the members into the outcome.
 */
final class SuitesLeft {

    /** The neutral code jkd reads a suite left out by ({@code protocol.CodeSuiteLeft}). */
    static final String CODE = "core:suite-left";

    /** What one suite holds: tests, and test classes whose tests were not counted. */
    private record Held(long tests, long classes) {}

    private final Map<String, Held> suites = new TreeMap<>();

    /** One {@code suite_left} event. A suite run again counts the same tests again: the most is kept. */
    synchronized void event(Map<String, Object> e) {
        String suite = J.str(e, "suite");
        if (suite == null || suite.isBlank()) return;
        suites.merge(
                suite,
                new Held(J.num(e, "tests", 0), J.num(e, "classes", 0)),
                (a, b) -> new Held(Math.max(a.tests, b.tests), Math.max(a.classes, b.classes)));
    }

    /** Appends a line per suite to the results at {@code report}. */
    synchronized void writeTo(Path report) throws IOException {
        if (suites.isEmpty()) return;
        StringBuilder out = new StringBuilder();
        suites.forEach((suite, held) -> out.append(
                        MiniJson.write(J.obj("type", "diagnostic", "diagnostic", line(suite, held))))
                .append('\n'));
        Files.writeString(report, out, StandardCharsets.UTF_8, StandardOpenOption.APPEND);
    }

    private static Map<String, Object> line(String suite, Held held) {
        return J.obj(
                "severity",
                "info",
                "code",
                CODE,
                "message",
                "suite " + suite + " was not run",
                "data",
                J.obj(
                        "suite",
                        suite,
                        "tests",
                        held.tests > 0 ? held.tests : null,
                        "containers",
                        held.classes > 0 ? held.classes : null));
    }

    /** Where a run keeps its counts, beside the walls it is split by. */
    private static @Nullable Path file(@Nullable Path wallsFile) {
        return wallsFile == null ? null : wallsFile.resolveSibling(wallsFile.getFileName() + ".left");
    }

    /**
     * The counts of the run before this one: this one leaves out the classes that passed in it, and
     * with them the tests of theirs that another suite claims.
     */
    synchronized void recall(@Nullable Path wallsFile) {
        Path file = file(wallsFile);
        if (file == null) return;
        try {
            for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                if (MiniJson.parse(line) instanceof Map<?, ?> m) {
                    @SuppressWarnings("unchecked")
                    Map<String, Object> e = (Map<String, Object>) m;
                    event(e);
                }
            }
        } catch (NoSuchFileException none) {
            // The run before counted none.
        } catch (IOException | RuntimeException unread) {
            Log.debug("the suites the run before left out are not read: " + file, unread);
        }
    }

    /** Keeps the counts for {@link #recall}. */
    synchronized void remember(@Nullable Path wallsFile) {
        Path file = file(wallsFile);
        if (file == null) return;
        try {
            if (suites.isEmpty()) {
                Files.deleteIfExists(file);
                return;
            }
            List<String> lines = suites.entrySet().stream()
                    .map(s -> MiniJson.write(
                            J.obj("suite", s.getKey(), "tests", s.getValue().tests, "classes", s.getValue().classes)))
                    .toList();
            Files.createDirectories(file.getParent());
            Files.write(file, lines, StandardCharsets.UTF_8);
        } catch (IOException unwritten) {
            Log.debug("the suites the run left out are not kept: " + file, unwritten);
        }
    }
}
