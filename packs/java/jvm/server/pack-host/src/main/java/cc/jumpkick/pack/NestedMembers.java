// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A member's folder may lie in another member's, below a folder the outer one compiles, copies or
 * serves ({@code src}, {@code src/main/webapp}). What lies there is the inner one's alone ({@link
 * MemberFolders}), so the outer one's globs leave it out. A glob that names a folder in the inner one
 * was written to share it, and keeps it; so does what a build script says it reads.
 */
final class NestedMembers {

    private static final Set<String> AS_WRITTEN = Set.of(BuildLogic.ROLE_READS, BuildLogic.ROLE_SCRIPT);

    private NestedMembers() {}

    /** Takes the members below {@code dir} out of the globs of {@code actions}, those of the member there. */
    static void leaveOut(Path dir, List<Object> actions) {
        List<Path> below = MemberFolders.below(dir);
        if (below.isEmpty()) return;
        Path at = SiblingGraph.norm(dir);
        List<String> members = below.stream()
                .map(m -> at.relativize(m).toString().replace('\\', '/'))
                .toList();
        for (Object planned : actions) {
            @SuppressWarnings("unchecked")
            Map<String, Object> action = (Map<String, Object>) planned;
            for (Map<String, Object> in : J.maps(action, "inputs")) {
                String glob = J.str(in, "glob", "");
                if (glob.isEmpty() || in.get("base") != null || AS_WRITTEN.contains(J.str(in, "role", ""))) continue;
                String root = root(glob);
                if (root == null) continue;
                List<Object> exclude = new ArrayList<>(J.strs(in, "exclude"));
                int before = exclude.size();
                for (String member : members) {
                    if (member.startsWith(root) && !exclude.contains(member + "/**")) exclude.add(member + "/**");
                }
                if (exclude.size() > before) in.put("exclude", exclude);
            }
        }
    }

    /** The folder {@code glob} looks in, ending in a slash; empty for the member's own, null for a file's name. */
    private static @Nullable String root(String glob) {
        int wild = 0;
        while (wild < glob.length() && "*?[{".indexOf(glob.charAt(wild)) < 0) wild++;
        return wild == glob.length() ? null : glob.substring(0, glob.lastIndexOf('/', wild) + 1);
    }
}
