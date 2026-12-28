// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.run.JkThreads;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * Test classes that pass only apart from a split suite's other test JVMs. The JVMs of a split
 * suite share the member's directory as their working directory (a test that reads {@code
 * src/test/resources} by a relative path needs it), so two classes that write the same relative
 * file ({@code target/…}) race when two JVMs run them at once, where Surefire's one fork never
 * overlaps them. Which classes do that cannot be known before they run: a class may write through
 * a helper, a library or a script it starts.
 *
 * <p>So a split suite with failures runs its failing classes again in one JVM, alone (no other
 * JVM of the suite running), within the same step: once, the failing classes only, at most
 * {@link #MAX_CLASSES} of them (more is not a race over a file, and the suite is reported failed
 * as it ran). A class that passes so is reported passed, its cases that had failed at attempt 2
 * and its class container {@code passedOnRerun}, with a warning naming it ({@link #CODE}): the
 * suite shares state its author should know of, never silently; and it is remembered beside the suite's class walls until its class
 * files change. Later splits run the remembered classes together, in one JVM of their own beside
 * the others' (one after another, so they no longer overlap one another); a remembered class that
 * fails even so, and passes when run alone, runs apart from then on: after the others, with no
 * other JVM of the suite running. A class that fails again is reported once, as it first failed:
 * the rerun's cases and output are dropped.
 */
final class SplitRerun {

    /** The most failing classes a split suite runs again apart. */
    static final int MAX_CLASSES = 5;

    /** The diagnostic code of what this says. */
    static final String CODE = "java:test-run-apart";

    /** What the memo marks a class that raced even in a JVM of its own beside the others. */
    static final String APART = "apart";

    /**
     * Runs {@code classes} as a pull queue over {@code jvms} test JVMs, workers {@code first} on;
     * the run's exit status.
     */
    interface Runner {
        int run(List<String> classes, int jvms, int first) throws IOException, InterruptedException;
    }

    private final CaseSpool spool;
    private final Consumer<String> info;
    private final Consumer<String> warn;
    private final AtomicBoolean quiet;
    private final Path classes;
    private final @Nullable Path memo;
    private final boolean enabled;
    /**
     * What the memo holds, whichever of its classes this run runs: a run of a few classes must not
     * forget the others.
     */
    private Map<String, Boolean> remembered = Map.of();
    /** The classes this run keeps out of the split, as the memo says ({@link #split}). */
    private Set<String> kept = Set.of();
    /** Those of {@link #kept} that run apart, after the others; the rest run together beside them. */
    private Set<String> apart = Set.of();
    /** What the suite's queue held: a failed case of anything else (a feature file's) names no turn of it. */
    private Set<String> queued = Set.of();

    /**
     * The rerun of the suite {@code spec} plans, its cases in {@code spool}, its test classes in
     * the tree {@code classes}; {@code info} says what it did as an earlier run found (context),
     * {@code warn} what this run found (classes that share state, which the suite's author should
     * fix), and {@code quiet} is set while the rerun's output is dropped.
     */
    SplitRerun(
            Map<String, Object> spec,
            CaseSpool spool,
            Path classes,
            Consumer<String> info,
            Consumer<String> warn,
            AtomicBoolean quiet) {
        this.spool = spool;
        this.info = info;
        this.warn = warn;
        this.quiet = quiet;
        this.classes = classes;
        String reads = J.str(spec, "readsFile");
        this.memo = reads == null || reads.isBlank() ? null : memoFile(Path.of(reads));
        this.enabled = !Boolean.FALSE.equals(spec.get("rerunApart"));
    }

    /** Where a suite's classes kept out of the split are remembered: beside its walls ({@code readsFile}). */
    static Path memoFile(Path readsFile) {
        return readsFile.resolveSibling(readsFile.getFileName() + ".apart");
    }

    /**
     * The classes of {@code queue} the split runs over its JVMs: all but those the memo keeps out,
     * which {@link #run} runs together beside them, or apart after them.
     */
    List<String> split(List<String> queue) {
        queued = Set.copyOf(queue);
        remembered = memo == null ? Map.of() : read(memo, classes);
        kept = new TreeSet<>(remembered.keySet());
        kept.retainAll(Set.copyOf(queue));
        Set<String> alone = new TreeSet<>();
        remembered.forEach((c, a) -> {
            if (a && kept.contains(c)) alone.add(c);
        });
        apart = alone;
        if (kept.isEmpty()) return queue;
        List<String> rest = new ArrayList<>(queue);
        rest.removeAll(kept);
        return rest;
    }

    /**
     * The split: {@code rest} over {@code jvms} JVMs, the classes kept together in one JVM of their
     * own beside them (one of the {@code jvms}: the last worker id), then those kept apart in one
     * JVM, with no other running. The first non-zero exit status, else 0.
     */
    int run(List<String> rest, int jvms, Runner runner) throws IOException, InterruptedException {
        List<String> together = new ArrayList<>(kept);
        together.removeAll(apart);
        int exit;
        if (together.isEmpty()) {
            exit = rest.isEmpty() ? 0 : runner.run(rest, jvms, 1);
        } else {
            info.accept("kept together in one test JVM beside the others, as an earlier run found they share state"
                    + " outside the JVM: " + String.join(", ", together));
            exit = beside(rest, together, jvms, runner);
        }
        if (apart.isEmpty()) return exit;
        info.accept("kept apart from the other test JVMs of this module, as an earlier run found they share state"
                + " outside the JVM even in a JVM of their own: " + String.join(", ", apart));
        int alone = runner.run(new ArrayList<>(apart), 1, 1);
        return exit != 0 ? exit : alone;
    }

    /**
     * {@code rest} over all but one of {@code jvms} JVMs and {@code together} in the last, at once;
     * one after the other when the suite runs one JVM at a time. The first non-zero exit status.
     */
    static int beside(List<String> rest, List<String> together, int jvms, Runner runner)
            throws IOException, InterruptedException {
        if (jvms < 2 || rest.isEmpty()) {
            int exit = rest.isEmpty() ? 0 : runner.run(rest, jvms, 1);
            int group = runner.run(together, 1, 1);
            return exit != 0 ? exit : group;
        }
        Future<Integer> group = JkThreads.platform().submit(() -> runner.run(together, 1, jvms));
        int exit;
        try {
            exit = runner.run(rest, jvms - 1, 1);
        } catch (IOException | InterruptedException | RuntimeException e) {
            group.cancel(true);
            throw e;
        }
        int g;
        try {
            g = group.get();
        } catch (ExecutionException e) {
            if (e.getCause() instanceof IOException io) throw io;
            if (e.getCause() instanceof RuntimeException r) throw r;
            throw new IllegalStateException(e.getCause());
        }
        return exit != 0 ? exit : g;
    }

    /**
     * After a split run over {@code jvms} JVMs at once that exited {@code exit}: its failing classes
     * run again apart when {@link #again} says so. {@code blocked} when the run ended in a way a
     * rerun does not answer (a hung JVM, classes never run). The run's exit status: 0 when every
     * failing class passed apart.
     */
    int rerun(int exit, int jvms, boolean blocked, Runner runner) throws IOException, InterruptedException {
        Set<String> failing = spool.failedClasses();
        failing.retainAll(queued);
        List<String> again = again(failing, apart, jvms, blocked, enabled);
        if (again.isEmpty()) return exit;
        int mark = spool.retryFrom();
        int e;
        quiet.set(true);
        try {
            e = runner.run(again, 1, 1);
        } finally {
            quiet.set(false);
        }
        Set<String> passed = passedApart(again, spool.classesFrom(mark), spool.failedClassesFrom(mark));
        Set<String> still = new LinkedHashSet<>(again);
        still.removeAll(passed);
        spool.settleRetry(mark, passed, still);
        if (passed.isEmpty()) return exit;
        Set<String> raced = new TreeSet<>(passed);
        raced.retainAll(kept);
        Set<String> fresh = new TreeSet<>(passed);
        fresh.removeAll(kept);
        if (!fresh.isEmpty())
            warn.accept(fresh.size() + (fresh.size() == 1 ? " test class" : " test classes")
                    + " passed when run apart from the other test JVMs of this module: they share state outside the JVM"
                    + " (or are flaky); kept together from now on: " + String.join(", ", fresh));
        if (!raced.isEmpty())
            warn.accept(raced.size() + (raced.size() == 1 ? " test class" : " test classes")
                    + " kept together failed beside the other test JVMs and passed alone; run apart from now on: "
                    + String.join(", ", raced));
        Map<String, Boolean> next = new TreeMap<>(remembered);
        for (String c : raced) next.put(c, true);
        for (String c : fresh) next.put(c, false);
        if (memo != null) {
            try {
                write(memo, classes, next);
            } catch (IOException unwritten) {
                // the next split runs them with the others again, and this one reruns them again
            }
        }
        return spool.failed() == 0 && e == 0 ? 0 : exit;
    }

    /**
     * The classes a split run over {@code jvms} JVMs at once runs again apart: those of {@code
     * failed} not already run {@code apart}, sorted; none when the rerun is off, the JVMs never
     * overlapped, the run was {@code blocked}, or more than {@link #MAX_CLASSES} failed. A class
     * kept together ran beside the others, and may have raced them.
     */
    static List<String> again(Set<String> failed, Set<String> apart, int jvms, boolean blocked, boolean enabled) {
        if (!enabled || jvms < 2 || blocked) return List.of();
        Set<String> out = new TreeSet<>(failed);
        out.removeAll(apart);
        return out.size() > MAX_CLASSES ? List.of() : new ArrayList<>(out);
    }

    /** The classes of {@code again} the rerun reported ({@code reported}) and that failed none of ({@code failed}). */
    static Set<String> passedApart(List<String> again, Set<String> reported, Set<String> failed) {
        Set<String> out = new LinkedHashSet<>();
        for (String c : again) if (reported.contains(c) && !failed.contains(c)) out.add(c);
        return out;
    }

    /**
     * The classes the memo at {@code file} keeps out of the split, each with whether it runs apart
     * ({@link #APART}) rather than together beside the others. One that is gone (no class file
     * under {@code classes}) is left out; when one changed (its class files' digest) there are none,
     * and the memo is removed.
     */
    static Map<String, Boolean> read(Path file, Path classes) {
        Map<String, String> remembered = new LinkedHashMap<>();
        Set<String> alone = new TreeSet<>();
        try {
            for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                String[] f = line.split("\t");
                if (f.length < 2 || f[0].isEmpty()) continue;
                remembered.put(f[1], f[0]);
                if (f.length > 2 && APART.equals(f[2])) alone.add(f[1]);
            }
        } catch (IOException none) {
            return Map.of();
        }
        Map<String, Boolean> out = new TreeMap<>();
        for (Map.Entry<String, String> e : remembered.entrySet()) {
            String now = digest(classes, e.getKey());
            if (now == null) continue;
            if (!now.equals(e.getValue())) {
                forget(file);
                return Map.of();
            }
            out.put(e.getKey(), alone.contains(e.getKey()));
        }
        return out;
    }

    /**
     * Remember {@code kept} at {@code file}: each class with its class files' digest under {@code
     * classes}, and {@link #APART} when it runs apart.
     */
    static void write(Path file, Path classes, Map<String, Boolean> kept) throws IOException {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, Boolean> c : kept.entrySet()) {
            String d = digest(classes, c.getKey());
            if (d == null) continue;
            sb.append(d).append('\t').append(c.getKey());
            if (c.getValue()) sb.append('\t').append(APART);
            sb.append('\n');
        }
        Files.createDirectories(file.getParent());
        AtomicWrites.replaceIfChanged(file, sb.toString().getBytes(StandardCharsets.UTF_8));
    }

    private static void forget(Path file) {
        try {
            Files.deleteIfExists(file);
        } catch (IOException left) {
            // read again and dropped again next time
        }
    }

    /**
     * The digest of top-level class {@code name}'s class files under {@code classes}: its own and
     * its nested classes' ({@code Name$…}), by name order; null when it has none.
     */
    static @Nullable String digest(Path classes, String name) {
        Path own = classes.resolve(name.replace('.', '/') + ".class");
        if (!Files.isRegularFile(own)) return null;
        String simple = own.getFileName().toString();
        String nested = simple.substring(0, simple.length() - ".class".length()) + "$";
        Set<Path> files = new TreeSet<>(List.of(own));
        try {
            for (Path p : PathUtil.childFiles(own.getParent())) {
                String n = p.getFileName().toString();
                if (n.startsWith(nested) && n.endsWith(".class")) files.add(p);
            }
            MessageDigest md = Hashing.newSha256();
            for (Path p : files) {
                md.update(p.getFileName().toString().getBytes(StandardCharsets.UTF_8));
                md.update(Files.readAllBytes(p));
            }
            return Hashing.hex(md.digest());
        } catch (IOException unreadable) {
            return null;
        }
    }
}
