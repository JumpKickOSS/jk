// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.SourceFilter;
import cc.jumpkick.layout.UnreadableDirectory;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * The Java sources a member's compiles take from a source root: every {@code .java} file under it,
 * narrowed by the build's declared source includes and less its source excludes ({@link
 * SourceFilter}). One function for
 * every reader of a root's sources (the compiles, the Kotlin and Groovy compiles that read the
 * Java beside them, the javadoc, the guard's builds), so none compiles or documents a file
 * another leaves out; the graph sees a left-out file as one a passing compile read the directory
 * of and left out, and keeps its syntactic facts.
 */
final class JavaSources {

    private JavaSources() {}

    /**
     * The inputs of role {@code role} for the {@code .java} files under the member-relative {@code
     * root} that {@code filter} takes: one glob, or one per include, each with the excludes (and
     * {@code alsoExclude}, member-relative paths) as the glob's own.
     */
    static List<Map<String, Object>> inputs(String role, String root, SourceFilter filter, List<String> alsoExclude) {
        String r = trimmed(root);
        List<Object> exclude = new ArrayList<>(alsoExclude);
        for (String g : filter.exclude()) {
            String glob = relative(SourceFilter.excludeGlob(g));
            if (glob != null) exclude.add(under(r, glob));
        }
        List<String> globs = new ArrayList<>();
        if (filter.include().isEmpty()) {
            globs.add(under(r, "**/*.java"));
        } else {
            for (String g : filter.include()) {
                String glob = relative(SourceFilter.includeGlob(g));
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
     * What to say of a member whose declared globs leave out every Java source it has under {@code
     * roots} (member-relative): it would build green and hold nothing. Null when they take one, when
     * there is none to take, or when nothing is declared. {@code elsewhere} is a member-relative
     * source another compile takes. {@code test} names the table the globs are in.
     */
    static @Nullable String noneTaken(
            Path member, Collection<String> roots, SourceFilter filter, @Nullable String elsewhere, boolean test) {
        if (filter.isAll()) return null;
        List<String> found = new ArrayList<>();
        for (String root : roots) {
            Path at = SiblingGraph.norm(member.resolve(root));
            if (Files.isRegularFile(at)) return null; // one file, named: the globs do not apply
            try {
                Predicate<Path> others = MemberFolders.skip(at);
                Predicate<Path> source = f -> f.toString().endsWith(".java")
                        && (elsewhere == null || !f.equals(SiblingGraph.norm(member.resolve(elsewhere))));
                if (PathUtil.anyRegularFile(
                        at,
                        others,
                        f -> source.test(f) && filter.takes(at.relativize(f).toString()))) return null;
                if (PathUtil.anyRegularFile(at, others, source::test)) found.add(root);
            } catch (IOException e) {
                throw UnreadableDirectory.of(at, e);
            }
        }
        if (found.isEmpty()) return null;
        String table = test ? "[java.test]" : "[java.build]";
        List<String> keys = new ArrayList<>();
        if (!filter.include().isEmpty()) keys.add("include-src = " + filter.include());
        if (!filter.exclude().isEmpty()) keys.add("exclude-src = " + filter.exclude());
        return table + " " + String.join(", ", keys) + " leaves out every Java source in " + String.join(", ", found)
                + ": " + (test ? "no test is compiled or run" : "nothing is compiled from them");
    }

    /** {@link #inputs(String, String, SourceFilter, List)} without further excludes. */
    static List<Map<String, Object>> inputs(String role, String root, SourceFilter filter) {
        return inputs(role, root, filter, List.of());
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
}
