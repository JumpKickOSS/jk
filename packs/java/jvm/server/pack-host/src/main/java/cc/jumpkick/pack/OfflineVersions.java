// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LockGraph;
import cc.jumpkick.runtime.ToolPins;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * The versions an offline resolve chose for a selector that asks for the newest: the newest this
 * machine holds, which a lock would otherwise record as if a repository had been asked.
 */
final class OfflineVersions {

    private OfflineVersions() {}

    /**
     * One warning naming what {@code lock} takes for a floating selector of {@code manifest} and
     * {@code before} did not hold; none online, or where every repository asked is on this machine.
     */
    static List<String> chosen(JkBuild manifest, Path dir, Lockfile lock, @Nullable Lockfile before, RepoGroup repos) {
        Set<String> chosen = new TreeSet<>();
        Set<String> held = before == null
                ? Set.of()
                : before.artifacts().stream().map(OfflineVersions::row).collect(Collectors.toSet());
        for (LockGraph graph : LockGraph.classPaths(manifest, lock, dir, FeatureSelection.DEFAULTS)) {
            for (String root : graph.declaredRoots()) {
                Lockfile.Artifact a = graph.artifact(root);
                String selector = graph.rootSelector(root);
                if (a == null || selector == null || selector.isBlank() || held.contains(row(a))) continue;
                add(chosen, repos, LockGraph.ga(root), a.version(), VersionSelector.parse(selector));
            }
        }
        // A platform is no row: the rows it pinned name it, with the version it settled on.
        for (Dependency platform : manifest.dependencies().of(Scope.PLATFORM)) {
            String prefix = platform.module() + ":";
            for (Lockfile.Artifact a : lock.artifacts()) {
                if (a.pinnedBy() == null || !a.pinnedBy().startsWith(prefix) || held.contains(row(a))) continue;
                add(chosen, repos, platform.module(), a.pinnedBy().substring(prefix.length()), platform.version());
            }
        }
        language(
                chosen,
                repos,
                "org.jetbrains.kotlin:kotlin-compiler-embeddable",
                manifest.project().kotlin(),
                lock.kotlin(),
                before == null ? null : before.kotlin());
        language(
                chosen,
                repos,
                "org.scala-lang:scala3-compiler_3",
                manifest.project().scala(),
                lock.scala(),
                before == null ? null : before.scala());
        return chosen.isEmpty() ? List.of() : List.of(ToolPins.localNewest(new ArrayList<>(chosen)));
    }

    private static void language(
            Set<String> chosen,
            RepoGroup repos,
            String compiler,
            @Nullable VersionSelector selector,
            @Nullable String version,
            @Nullable String before) {
        if (selector != null && version != null && !version.equals(before))
            add(chosen, repos, compiler, version, selector);
    }

    private static void add(
            Set<String> chosen, RepoGroup repos, String module, String version, VersionSelector selector) {
        if (selector instanceof VersionSelector.Exact || !repos.unasked(Coordinate.ofModule(module, version))) return;
        chosen.add(module + " " + version + " for `" + selector.raw() + "`");
    }

    private static String row(Lockfile.Artifact a) {
        return a.name() + "@" + a.version();
    }
}
