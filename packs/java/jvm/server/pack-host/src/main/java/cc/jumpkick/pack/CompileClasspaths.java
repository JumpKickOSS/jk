// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;

/**
 * The libraries each member's last compile in this process read (its classpath entries that are
 * packages), by member directory and by compile (main, test, fixtures): what a type move's analysis
 * reads the members' sources against ({@link TypeMoves}). A host that compiled nothing yet has
 * none, and the analysis reads the sources alone.
 */
final class CompileClasspaths {

    /** What one compile read, and when it began ({@link #begin}). */
    private record Read(long began, List<Path> libraries) {}

    private static final Map<Path, Map<String, Read>> BY_MEMBER = new ConcurrentHashMap<>();

    private static final AtomicLong BEGUN = new AtomicLong();

    private CompileClasspaths() {}

    /** The place in order of a compile that begins now, for {@link #record}. */
    static long begin() {
        return BEGUN.incrementAndGet();
    }

    /**
     * Records the libraries the compile {@code action} in member directory {@code dir}, begun at
     * {@code began}, read, none included, in place of what the member's same compile read before;
     * what one that began later read stays.
     */
    static void record(Path dir, String action, long began, List<Path> libraries) {
        // By the compile's own name: the rest of the id is the member's name, which may change.
        String compile = action.substring(action.lastIndexOf(':') + 1);
        BY_MEMBER.compute(norm(dir), (k, was) -> {
            Map<String, Read> out = was == null ? new TreeMap<>() : new TreeMap<>(was);
            Read last = out.get(compile);
            if (last == null || last.began() < began) out.put(compile, new Read(began, List.copyOf(libraries)));
            return out;
        });
    }

    /** Forgets what the member at {@code dir} compiled with: it left the workspace. */
    static void forget(Path dir) {
        BY_MEMBER.remove(norm(dir));
    }

    /** Forgets every member under {@code root}, a workspace the host drops. */
    static void forgetUnder(Path root) {
        Path r = norm(root);
        BY_MEMBER.keySet().removeIf(dir -> dir.startsWith(r));
    }

    /** The libraries of the members under {@code root} that are still there, in a stable order. */
    static List<Path> under(Path root) {
        Path r = norm(root);
        Set<Path> out = new LinkedHashSet<>();
        BY_MEMBER.entrySet().stream()
                .filter(e -> e.getKey().startsWith(r))
                .sorted(Map.Entry.comparingByKey())
                .flatMap(e -> e.getValue().values().stream())
                .forEach(e -> e.libraries().stream().filter(Files::exists).forEach(out::add));
        return new ArrayList<>(out);
    }

    private static Path norm(Path p) {
        return p.toAbsolutePath().normalize();
    }
}
