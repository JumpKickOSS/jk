// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;

/**
 * The libraries each member's last compile in this process read (its classpath entries that are
 * packages, by member directory, main and test together): what a type move's analysis reads the
 * members' sources against ({@link TypeMoves}). A host that compiled nothing yet has none, and
 * the analysis reads the sources alone.
 */
final class CompileClasspaths {

    private static final Map<Path, Set<Path>> BY_MEMBER = new ConcurrentHashMap<>();

    private CompileClasspaths() {}

    /** Records the libraries a compile in member directory {@code dir} read. */
    static void record(Path dir, List<Path> libraries) {
        if (libraries.isEmpty()) return;
        BY_MEMBER.compute(dir.toAbsolutePath().normalize(), (k, was) -> {
            Set<Path> out = was == null ? new LinkedHashSet<>() : new LinkedHashSet<>(was);
            out.addAll(libraries);
            return out;
        });
    }

    /** The libraries of the members under {@code root} that are still there, in a stable order. */
    static List<Path> under(Path root) {
        Path r = root.toAbsolutePath().normalize();
        Set<Path> out = new LinkedHashSet<>();
        BY_MEMBER.entrySet().stream()
                .filter(e -> e.getKey().startsWith(r))
                .sorted(Map.Entry.comparingByKey())
                .forEach(e -> e.getValue().stream().filter(Files::exists).forEach(out::add));
        return new ArrayList<>(out);
    }
}
