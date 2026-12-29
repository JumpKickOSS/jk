// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.Path;
import java.util.List;
import java.util.TreeSet;
import java.util.function.Predicate;

/**
 * The folders of a project's tree that are other members' of its workspace. A member may lie in another
 * ({@code shop} and {@code shop/core}), and the workspace root's manifest lists both, so neither's own
 * says so: what lies in the inner one is the inner one's alone, never a source, a resource or a test
 * suite of the outer.
 */
public final class MemberFolders {

    private MemberFolders() {}

    /**
     * The members' directories strictly below {@code dir}, absolute, that a workspace rooted at {@code
     * dir} or above it lists; sorted. They are members too while each project is read alone ({@link
     * ProjectAlone}).
     */
    public static List<Path> below(Path dir) {
        Path at = WorkingDirectory.resolve(dir);
        List<Path> out = List.of();
        SearchCeiling ceiling = SearchCeiling.current();
        Path root = at;
        for (int depth = 0; root != null && depth <= WorkspaceScan.MAX_DEPTH; depth++, root = ceiling.above(root)) {
            TreeSet<String> members = members(root);
            if (members.isEmpty()) continue;
            String under = prefix(at);
            List<Path> found = members.tailSet(under, false).stream()
                    .takeWhile(m -> m.startsWith(under))
                    .map(Path::of)
                    .toList();
            if (out.isEmpty()) {
                out = found;
            } else if (!found.isEmpty()) {
                TreeSet<Path> both = new TreeSet<>(out);
                both.addAll(found);
                out = List.copyOf(both);
            }
        }
        return out;
    }

    /** Whether a directory of a walk from {@code root} is another member's: the walk passes over it. */
    public static Predicate<Path> skip(Path root) {
        List<Path> members = below(root);
        if (members.isEmpty()) return dir -> false;
        return dir -> members.contains(WorkingDirectory.resolve(dir));
    }

    /**
     * Whether {@code folder}, below the project at {@code dir}, is or lies in another project: a member
     * between the two, or a directory there with a {@code jk.toml} of its own, a path dependency's say.
     */
    public static boolean holds(Path dir, Path folder) {
        Path own = WorkingDirectory.resolve(dir);
        Path at = WorkingDirectory.resolve(folder);
        if (at.equals(own) || !at.startsWith(own)) return false;
        for (Path p = at; p != null && !p.equals(own); p = p.getParent()) {
            if (ManifestPaths.describesProject(p)) return true;
        }
        for (Path member : below(own)) if (at.startsWith(member)) return true;
        return false;
    }

    private static String prefix(Path dir) {
        String s = dir.toString();
        String separator = dir.getFileSystem().getSeparator();
        return s.endsWith(separator) ? s : s + separator;
    }

    /** One request's memo of a workspace's members. */
    private record Memo(Path root) {}

    /** The directories the manifest at {@code root} lists as members, absolute. */
    private static TreeSet<String> members(Path root) {
        if (!RequestScope.hasRequest()) return read(root);
        return RequestScope.current().get(new Memo(root), k -> read(root));
    }

    private static TreeSet<String> read(Path root) {
        TreeSet<String> out = new TreeSet<>();
        List<String> entries = WorkspaceScan.membersWritten(ManifestPaths.manifestIn(root));
        if (entries.isEmpty()) return out;
        List<String> members;
        try {
            members = WorkspaceModules.expand(root, entries);
        } catch (JkBuildParseException refused) {
            // Whoever loads the workspace says what is wrong with the list; each entry that can be read counts.
            members = entries.stream().filter(e -> !WorkspaceModules.isGlob(e)).toList();
        }
        for (String member : members) out.add(root.resolve(member).normalize().toString());
        return out;
    }
}
