// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.model.BuildBlock;
import java.nio.file.FileSystems;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.List;

/**
 * The declared source includes and excludes of a member's main or test roots ({@code [java.build]
 * include-src} / {@code exclude-src}, {@code [java.test] include-src} / {@code exclude-src}), each a
 * glob over a file's path under the root it was found in, as maven-compiler-plugin's {@code
 * <includes>} and {@code <excludes>} read.
 *
 * @param include the globs that take a source; empty for every source
 * @param exclude the globs that leave one out after that
 */
public record SourceFilter(List<String> include, List<String> exclude) {

    public static final SourceFilter ALL = new SourceFilter(List.of(), List.of());

    public SourceFilter {
        include = List.copyOf(include);
        exclude = List.copyOf(exclude);
    }

    /** The globs {@code b} declares for its main ({@code test} false) or test roots. */
    public static SourceFilter of(BuildBlock b, boolean test) {
        BuildBlock.SourceGlobs g = b.sourceGlobs();
        return test
                ? new SourceFilter(g.testInclude(), b.testExcludeSrc())
                : new SourceFilter(g.include(), g.exclude());
    }

    public boolean isAll() {
        return include.isEmpty() && exclude.isEmpty();
    }

    /**
     * Whether the file at {@code rel} (its path under its source root) is one the compile takes. A
     * {@code **}{@code /} glob also matches at the root, as Maven's do.
     */
    public boolean takes(String rel) {
        if (!include.isEmpty() && include.stream().noneMatch(g -> matches(includeGlob(g), rel))) return false;
        return exclude.stream().noneMatch(g -> excludes(g, rel));
    }

    /** Whether the exclude {@code glob} leaves out the file at {@code rel}. */
    public static boolean excludes(String glob, String rel) {
        return matches(excludeGlob(glob), rel);
    }

    /**
     * An include as a glob over {@code .java} files: a trailing {@code /} is the whole directory
     * (as Maven reads it), and a glob whose last segment ends in {@code *} or {@code **} takes the
     * {@code .java} files it matches, the only files a Java compile reads.
     */
    public static String includeGlob(String glob) {
        String g = glob.replace('\\', '/').trim();
        if (g.endsWith("/")) return g + "**/*.java";
        if (g.endsWith("**")) return g + "/*.java";
        if (g.endsWith("*")) return g + ".java";
        return g;
    }

    /** An exclude as a glob: a trailing {@code /} is the whole directory, as Maven reads it. */
    public static String excludeGlob(String glob) {
        String g = glob.replace('\\', '/').trim();
        return g.endsWith("/") ? g + "**" : g;
    }

    /**
     * Whether {@code rel} matches {@code glob}, segment by segment, a {@code **} segment matching
     * any number of segments (none too, so a leading {@code **}{@code /} matches at the root), as
     * jkd matches an input glob and its excludes.
     */
    private static boolean matches(String glob, String rel) {
        String g = glob.replace('\\', '/');
        while (g.startsWith("/")) g = g.substring(1);
        return matches(g.split("/", -1), 0, rel.replace('\\', '/').split("/", -1), 0);
    }

    private static boolean matches(String[] pat, int p, String[] name, int n) {
        while (p < pat.length) {
            if (pat[p].equals("**")) {
                for (int i = n; i <= name.length; i++) {
                    if (matches(pat, p + 1, name, i)) return true;
                }
                return false;
            }
            if (n >= name.length || !segment(pat[p]).matches(Path.of(name[n]))) return false;
            p++;
            n++;
        }
        return n == name.length;
    }

    private static PathMatcher segment(String glob) {
        return FileSystems.getDefault().getPathMatcher("glob:" + glob);
    }
}
