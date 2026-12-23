// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * A group root: a {@code jk.toml} whose {@code [workspaces]} table lists self-contained workspaces,
 * and nothing else. The root contributes nothing a member inherits: a member builds the same with
 * or without it, each keeping its own lock, version and {@code target/}. From the root a build verb
 * runs over the members in the order the {@code path} dependencies between them give.
 *
 * <pre>{@code
 * [workspaces]
 * members = ["cache", "insights", "examples/*"]
 * exclude = [{ path = "examples/android-app", reason = "downloads the Android SDK" }]
 *
 * [profiles.all.workspaces]
 * include = ["examples/android-app"]
 * }</pre>
 *
 * <p>A member is a workspace or a single project; it is never a group root itself. An excluded
 * member stays a member (it is named, released and checked like any other) but the root's verbs
 * skip it, printing its reason, unless the profile {@code -p} names includes it again or a selected
 * member depends on it.
 *
 * @param root the group root's directory
 * @param members every member, in declared order, globs expanded
 * @param missing literal {@code members} entries with no project in their directory
 * @param profiles each root profile's {@code include} patterns, by profile name
 */
public record WorkspaceGroup(
        Path root, List<Member> members, List<String> missing, Map<String, List<String>> profiles) {

    /** The table that makes a {@code jk.toml} a group root. */
    public static final String TABLE = "workspaces";

    /** The verbs that run at a group root over its members, in the order groups.md lists them. */
    public static final List<String> ROOT_VERBS = List.of(
            "build", "compile", "test", "native", "image", "sync", "train", "install", "guard", "format", "explain",
            "clean", "lock");

    /**
     * One member.
     *
     * @param path its directory relative to the root, {@code /}-separated
     * @param dir its directory
     * @param excludedBecause the reason its {@code exclude} entry gives, or {@code null} when the
     *     root's verbs run it by default
     */
    public record Member(String path, Path dir, @Nullable String excludedBecause) {}

    /** True when {@code dir}'s {@code jk.toml} declares {@code [workspaces]}. */
    public static boolean declares(Path dir) {
        Path manifest = dir.resolve(ManifestPaths.MANIFEST);
        if (!Files.isRegularFile(manifest)) return false;
        return TomlFile.read(manifest).hasTable(TABLE);
    }

    /**
     * The refusal for a group root read as a project: it has no identity, dependencies or build of
     * its own, so a command that needs one runs in a member. Null when {@code document} declares no
     * {@code [workspaces]}.
     */
    static @Nullable JkBuildParseException asProject(TomlParseResult document) {
        if (!document.contains(TABLE)) return null;
        List<String> named = new ArrayList<>();
        TomlArray members = document.get(List.of(TABLE)) instanceof TomlTable t ? t.getArray("members") : null;
        if (members != null) {
            for (int i = 0; i < members.size() && named.size() < 3; i++) {
                if (members.get(i) instanceof String s && !s.isBlank()) named.add(s);
            }
        }
        String example = named.isEmpty() ? "<member>" : named.getFirst();
        return JkBuildParseException.at(
                document,
                TABLE,
                "this jk.toml groups workspaces"
                        + (named.isEmpty() ? "" : " (" + String.join(", ", named) + ")")
                        + " and is not a project: run this command in a member (jk -C " + example
                        + " …); jk " + String.join(", ", ROOT_VERBS.subList(0, ROOT_VERBS.size() - 1)) + " and "
                        + ROOT_VERBS.getLast() + " run over every member from here");
    }
}
