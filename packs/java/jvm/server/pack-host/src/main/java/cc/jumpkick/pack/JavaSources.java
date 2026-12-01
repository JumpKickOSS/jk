// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.BuildBlock;
import java.io.IOException;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The Java sources a member's compiles take from a source root: every {@code .java} file under it,
 * narrowed by the build's declared source includes and less its source excludes ({@code [build]
 * include-src} / {@code exclude-src} for the main roots, {@code [test] include-src} / {@code
 * exclude-src} for the test roots), each a glob over a file's path under the root it was found in,
 * as maven-compiler-plugin's {@code <includes>} and {@code <excludes>} read. One function for
 * every reader of a root's sources (the compiles, the Kotlin and Groovy compiles that read the
 * Java beside them, the javadoc, the guard's builds, the graph's facts), so none compiles or
 * describes a file another leaves out.
 */
final class JavaSources {

    private JavaSources() {}

    /** The declared includes and excludes of {@code b}'s main ({@code test} false) or test roots. */
    record Filter(List<String> include, List<String> exclude) {
        static final Filter ALL = new Filter(List.of(), List.of());

        static Filter of(BuildBlock b, boolean test) {
            BuildBlock.SourceGlobs g = b.sourceGlobs();
            return test ? new Filter(g.testInclude(), b.testExcludeSrc()) : new Filter(g.include(), g.exclude());
        }

        boolean isAll() {
            return include.isEmpty() && exclude.isEmpty();
        }

        /**
         * Whether the file at {@code rel} (its path under its source root, slash-separated) is one
         * the compile takes. A {@code **}{@code /} glob also matches at the root, as Maven's do.
         */
        boolean takes(String rel) {
            if (!include.isEmpty() && include.stream().noneMatch(g -> matches(includeGlob(g), rel))) return false;
            return exclude.stream().noneMatch(g -> matches(excludeGlob(g), rel));
        }
    }

    /**
     * The inputs of role {@code role} for the {@code .java} files under the member-relative {@code
     * root} that {@code filter} takes: one glob, or one per include, each with the excludes (and
     * {@code alsoExclude}, member-relative paths) as the glob's own.
     */
    static List<Map<String, Object>> inputs(String role, String root, Filter filter, List<String> alsoExclude) {
        String r = trimmed(root);
        List<Object> exclude = new ArrayList<>(alsoExclude);
        for (String g : filter.exclude()) {
            String glob = relative(excludeGlob(g));
            if (glob != null) exclude.add(under(r, glob));
        }
        List<String> globs = new ArrayList<>();
        if (filter.include().isEmpty()) {
            globs.add(under(r, "**/*.java"));
        } else {
            for (String g : filter.include()) {
                String glob = relative(includeGlob(g));
                if (glob != null) globs.add(under(r, glob));
            }
        }
        List<Map<String, Object>> out = new ArrayList<>();
        for (String glob : globs) {
            out.add(
                    exclude.isEmpty()
                            ? J.obj("role", role, "glob", glob)
                            : J.obj("role", role, "glob", glob, "exclude", new ArrayList<>(exclude)));
        }
        return out;
    }

    /**
     * The compile spec's {@code leftOut}: the member-relative roots {@code filter} applies to and
     * its globs, from which the worker finds the files no compile takes ({@link #leftOut(Path,
     * Map)}); null when the build declares no globs.
     */
    static @Nullable Map<String, Object> leftOutSpec(List<String> roots, Filter filter) {
        if (filter.isAll() || roots.isEmpty()) return null;
        return J.obj(
                "roots", new ArrayList<Object>(roots),
                "include", new ArrayList<Object>(filter.include()),
                "exclude", new ArrayList<Object>(filter.exclude()));
    }

    /**
     * The {@code .java} files under the roots of {@code spec} ({@link #leftOutSpec}, relative to
     * {@code memberDir}) that its globs leave out: the files the graph is told no build compiles.
     */
    static List<Path> leftOut(Path memberDir, Map<String, Object> spec) throws IOException {
        if (spec.isEmpty()) return List.of();
        Filter filter = new Filter(J.strs(spec, "include"), J.strs(spec, "exclude"));
        List<Path> out = new ArrayList<>();
        for (String r : J.strs(spec, "roots")) {
            Path root = memberDir.resolve(r).normalize();
            if (!Files.isDirectory(root)) continue;
            PathUtil.forEachRegularFile(root, (f, attrs) -> {
                if (f.toString().endsWith(".java")
                        && !filter.takes(root.relativize(f).toString().replace('\\', '/'))) out.add(f);
            });
        }
        out.sort(null);
        return out;
    }

    /** {@link #inputs(String, String, Filter, List)} without further excludes. */
    static List<Map<String, Object>> inputs(String role, String root, Filter filter) {
        return inputs(role, root, filter, List.of());
    }

    /**
     * An include as a glob over {@code .java} files: a trailing {@code /} is the whole directory
     * (as Maven reads it), and a glob whose last segment ends in {@code *} or {@code **} takes the
     * {@code .java} files it matches, the only files a Java compile reads.
     */
    static String includeGlob(String glob) {
        String g = glob.replace('\\', '/').trim();
        if (g.endsWith("/")) return g + "**/*.java";
        if (g.endsWith("**")) return g + "/*.java";
        if (g.endsWith("*")) return g + ".java";
        return g;
    }

    /** An exclude as a glob: a trailing {@code /} is the whole directory, as Maven reads it. */
    static String excludeGlob(String glob) {
        String g = glob.replace('\\', '/').trim();
        return g.endsWith("/") ? g + "**" : g;
    }

    /** {@code glob} without a leading {@code /} or {@code ./}; null when it climbs ({@code ..}) or is empty. */
    private static @Nullable String relative(String glob) {
        String g = glob;
        while (g.startsWith("/") || g.startsWith("./")) g = g.substring(g.startsWith("/") ? 1 : 2);
        if (g.isEmpty()) return null;
        for (String seg : g.split("/", -1)) {
            if (seg.equals("..") || seg.equals(".") || seg.isEmpty()) return null;
        }
        return g;
    }

    private static String trimmed(String root) {
        String r = root.replace('\\', '/');
        while (r.endsWith("/")) r = r.substring(0, r.length() - 1);
        while (r.startsWith("./")) r = r.substring(2);
        return r;
    }

    private static String under(String root, String glob) {
        return root.isEmpty() || root.equals(".") ? glob : root + "/" + glob;
    }

    /**
     * Whether {@code rel} matches {@code glob}, segment by segment, a {@code **} segment matching
     * any number of segments (none too, so a leading {@code **}{@code /} matches at the root), as
     * jkd matches an input glob and its excludes: the javadoc and an outside root take what the
     * compile's inputs take.
     */
    static boolean matches(String glob, String rel) {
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
