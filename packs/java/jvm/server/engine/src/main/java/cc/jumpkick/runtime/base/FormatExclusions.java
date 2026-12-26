// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import java.nio.file.FileSystems;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.ArrayList;
import java.util.List;

/**
 * The sources jk never formats or checks: a module's generated roots ({@code [java.build] generated-src}
 * and the source roots a plugin contributes as {@code generated}) and {@code [format] exclude}
 * globs, which match paths relative to the directory of the manifest that writes them. A file whose
 * header says it is generated is skipped by the formatter itself; these cover the files with no such
 * header.
 */
public final class FormatExclusions {

    /** A glob over the paths relative to {@code base}. */
    private record Glob(Path base, PathMatcher matcher) {}

    private final List<Path> roots = new ArrayList<>();
    private final List<Glob> globs = new ArrayList<>();

    /** Excludes nothing until {@link #globs} or {@link #generated} adds to it. */
    public FormatExclusions() {}

    /** Adds the {@code [format] exclude} globs of the manifest in {@code dir}. */
    public FormatExclusions globs(Path dir, List<String> excludeGlobs) {
        Path base = dir.toAbsolutePath().normalize();
        for (String g : excludeGlobs)
            globs.add(new Glob(base, FileSystems.getDefault().getPathMatcher("glob:" + g)));
        return this;
    }

    /** Adds a generated root. */
    public FormatExclusions generated(Path dir) {
        roots.add(dir.toAbsolutePath().normalize());
        return this;
    }

    /** Whether {@code file} is a source jk leaves as it is. */
    public boolean excludes(Path file) {
        Path abs = file.toAbsolutePath().normalize();
        for (Path r : roots) {
            if (abs.startsWith(r)) return true;
        }
        for (Glob g : globs) {
            if (abs.startsWith(g.base()) && g.matcher().matches(g.base().relativize(abs))) return true;
        }
        return false;
    }
}
