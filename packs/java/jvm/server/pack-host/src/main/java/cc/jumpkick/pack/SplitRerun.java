// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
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
 * and its class container {@code passedOnRerun}, with an info diagnostic naming it ({@link
 * #CODE}), never silently; and it is remembered beside the suite's class walls, to run apart from
 * the start in later splits, until its class files change. A class that fails again is reported
 * once, as it first failed: the rerun's cases and output are dropped.
 */
final class SplitRerun {

    /** The most failing classes a split suite runs again apart. */
    static final int MAX_CLASSES = 5;

    /** The diagnostic code of what this says. */
    static final String CODE = "java:test-run-apart";

    /** Runs {@code classes} as a pull queue over {@code jvms} test JVMs; the run's exit status. */
    interface Runner {
        int run(List<String> classes, int jvms) throws IOException, InterruptedException;
    }

    private final CaseSpool spool;
    private final Consumer<String> info;
    private final AtomicBoolean quiet;
    private final Path classes;
    private final @Nullable Path memo;
    private final boolean enabled;
    /** The classes this run keeps apart, as the memo says ({@link #split}). */
    private Set<String> kept = Set.of();

    /**
     * The rerun of the suite {@code spec} plans, its cases in {@code spool}, its test classes in
     * the tree {@code classes}; {@code info} says what it did, and {@code quiet} is set while the
     * rerun's output is dropped.
     */
    SplitRerun(Map<String, Object> spec, CaseSpool spool, Path classes, Consumer<String> info, AtomicBoolean quiet) {
        this.spool = spool;
        this.info = info;
        this.quiet = quiet;
        this.classes = classes;
        String reads = J.str(spec, "readsFile");
        this.memo = reads == null || reads.isBlank() ? null : memoFile(Path.of(reads));
        this.enabled = !Boolean.FALSE.equals(spec.get("rerunApart"));
    }

    /** Where a suite's classes kept apart are remembered: beside its walls ({@code readsFile}). */
    static Path memoFile(Path readsFile) {
        return readsFile.resolveSibling(readsFile.getFileName() + ".apart");
    }

    /**
     * The classes of {@code queue} the split runs over its JVMs: all but those the memo keeps
     * apart, which {@link #run} runs after them in one JVM.
     */
    List<String> split(List<String> queue) {
        kept = memo == null ? Set.of() : read(memo, classes, queue);
        if (kept.isEmpty()) return queue;
        List<String> rest = new ArrayList<>(queue);
        rest.removeAll(kept);
        return rest;
    }

    /**
     * The split: {@code rest} over {@code jvms} JVMs, then the classes kept apart in one JVM, with
     * no other running. The first non-zero exit status, else 0.
     */
    int run(List<String> rest, int jvms, Runner runner) throws IOException, InterruptedException {
        int exit = rest.isEmpty() ? 0 : runner.run(rest, jvms);
        if (kept.isEmpty()) return exit;
        info.accept("kept apart from the other test JVMs of this module, as an earlier run found they share state"
                + " outside the JVM: " + String.join(", ", kept));
        int apart = runner.run(new ArrayList<>(kept), 1);
        return exit != 0 ? exit : apart;
    }

    /**
     * After a split run over {@code jvms} JVMs at once that exited {@code exit}: its failing classes
     * run again apart when {@link #again} says so. {@code blocked} when the run ended in a way a
     * rerun does not answer (a hung JVM, classes never run). The run's exit status: 0 when every
     * failing class passed apart.
     */
    int rerun(int exit, int jvms, boolean blocked, Runner runner) throws IOException, InterruptedException {
        List<String> again = again(spool.failedClasses(), kept, jvms, blocked, enabled);
        if (again.isEmpty()) return exit;
        int mark = spool.retryFrom();
        int e;
        quiet.set(true);
        try {
            e = runner.run(again, 1);
        } finally {
            quiet.set(false);
        }
        Set<String> passed = passedApart(again, spool.classesFrom(mark), spool.failedClassesFrom(mark));
        Set<String> still = new LinkedHashSet<>(again);
        still.removeAll(passed);
        spool.settleRetry(mark, passed, still);
        if (passed.isEmpty()) return exit;
        info.accept(passed.size() + (passed.size() == 1 ? " test class" : " test classes")
                + " passed when run apart from the other test JVMs of this module: they share state outside the JVM"
                + " (or are flaky); kept together from now on: " + String.join(", ", passed));
        Set<String> together = new TreeSet<>(kept);
        together.addAll(passed);
        if (memo != null) {
            try {
                write(memo, classes, together);
            } catch (IOException unwritten) {
                // the next split runs them with the others again, and this one reruns them again
            }
        }
        return spool.failed() == 0 && e == 0 ? 0 : exit;
    }

    /**
     * The classes a split run over {@code jvms} JVMs at once runs again apart: those of {@code
     * failed} not already {@code kept} apart, sorted; none when the rerun is off, the JVMs never
     * overlapped, the run was {@code blocked}, or more than {@link #MAX_CLASSES} failed.
     */
    static List<String> again(Set<String> failed, Set<String> kept, int jvms, boolean blocked, boolean enabled) {
        if (!enabled || jvms < 2 || blocked) return List.of();
        Set<String> out = new TreeSet<>(failed);
        out.removeAll(kept);
        return out.size() > MAX_CLASSES ? List.of() : new ArrayList<>(out);
    }

    /** The classes of {@code again} the rerun reported ({@code reported}) and that failed none of ({@code failed}). */
    static Set<String> passedApart(List<String> again, Set<String> reported, Set<String> failed) {
        Set<String> out = new LinkedHashSet<>();
        for (String c : again) if (reported.contains(c) && !failed.contains(c)) out.add(c);
        return out;
    }

    /**
     * The classes the memo at {@code file} keeps apart among {@code discovered}: none, and the memo
     * removed, when any class it names changed (its class files' digest under {@code classes}) or
     * is gone. A class not discovered (a selection that leaves it out) is not run, and stays.
     */
    static Set<String> read(Path file, Path classes, Collection<String> discovered) {
        Map<String, String> remembered = new LinkedHashMap<>();
        try {
            for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                int tab = line.indexOf('\t');
                if (tab > 0) remembered.put(line.substring(tab + 1), line.substring(0, tab));
            }
        } catch (IOException none) {
            return Set.of();
        }
        Set<String> out = new TreeSet<>();
        for (Map.Entry<String, String> e : remembered.entrySet()) {
            String now = digest(classes, e.getKey());
            if (now == null || !now.equals(e.getValue())) {
                forget(file);
                return Set.of();
            }
            if (discovered.contains(e.getKey())) out.add(e.getKey());
        }
        return out;
    }

    /** Remember {@code together} at {@code file}, each with its class files' digest under {@code classes}. */
    static void write(Path file, Path classes, Set<String> together) throws IOException {
        StringBuilder sb = new StringBuilder();
        for (String c : together) {
            String d = digest(classes, c);
            if (d != null) sb.append(d).append('\t').append(c).append('\n');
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
