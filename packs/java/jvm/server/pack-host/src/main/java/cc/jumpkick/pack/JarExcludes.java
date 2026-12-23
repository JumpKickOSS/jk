// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.nio.file.FileSystems;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Predicate;

/**
 * {@code [java.jar] exclude}: globs over a jar entry's name ({@code org/acme/Foo.class}), as Gradle's
 * {@code jar { exclude(...) }} and the jar plugin's {@code <excludes>} write them: {@code *} within
 * a directory, {@code **} across them, a leading {@code **}{@code /} matching at the root too, and a
 * pattern ending in {@code /} (or naming a directory) its whole tree.
 */
final class JarExcludes {

    private JarExcludes() {}

    /** Whether an entry name is one {@code globs} leave out. */
    static Predicate<String> matcher(List<String> globs) {
        List<PathMatcher> matchers = new ArrayList<>();
        for (String raw : globs) {
            String glob = raw.endsWith("/") ? raw + "**" : raw;
            matchers.add(FileSystems.getDefault().getPathMatcher("glob:" + glob));
            if (glob.startsWith("**/"))
                matchers.add(FileSystems.getDefault().getPathMatcher("glob:" + glob.substring(3)));
            // A directory named alone excludes what lies under it, as an Ant pattern's directory does.
            if (!glob.endsWith("**")) matchers.add(FileSystems.getDefault().getPathMatcher("glob:" + glob + "/**"));
        }
        return name -> {
            Path entry = Path.of(name);
            for (PathMatcher m : matchers) {
                if (m.matches(entry)) return true;
            }
            return false;
        };
    }
}
