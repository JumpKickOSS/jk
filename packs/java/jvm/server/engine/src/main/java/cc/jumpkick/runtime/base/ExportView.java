// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.resolver.JupiterLine;
import cc.jumpkick.resolver.TestEngines;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * A module as another build tool has to be told it: everything jk brings unasked is written down.
 * The tests' framework, engines and launcher, the language runtime, the root's BOMs and managed
 * pins become dependencies of the module's own, and every version is the lock's.
 */
final class ExportView {

    private ExportView() {}

    /**
     * {@code build} (the root itself, or one of its {@code members}) at {@code dir}, with {@code
     * locked} (package id to version) the versions its lock pins and {@code jupiter} whether that
     * lock added Jupiter to its tests.
     */
    static JkBuild of(
            Path dir,
            JkBuild root,
            JkBuild build,
            Collection<JkBuild> members,
            Map<String, String> locked,
            boolean jupiter) {
        JkBuild own = WorkspaceMerge.resolveSiblingCoordinates(root, build, members);
        Map<Scope, List<Dependency>> scopes = new EnumMap<>(Scope.class);
        own.dependencies().byScope().forEach((scope, deps) -> scopes.put(scope, new ArrayList<>(deps)));
        if (build != root) {
            JkBuild shared = WorkspaceMerge.resolveSiblingCoordinates(root, root, members);
            for (Scope scope : List.of(Scope.PLATFORM, Scope.MANAGED)) {
                for (Dependency d : shared.dependencies().of(scope)) add(scopes, scope, Set.of(scope), d);
            }
        }

        LanguageRuntimes langs = LanguageRuntimes.of(own, dir);
        VersionSelector kotlin = null;
        if (langs.kotlin()) {
            // The runtime is locked at its compiler's version, which is the one to compile with.
            kotlin = pinned(LanguageRuntimes.KOTLIN, locked);
            if (kotlin == null) kotlin = own.project().kotlin();
            if (kotlin != null) {
                add(scopes, Scope.MAIN, MAIN, new Dependency(LanguageRuntimes.KOTLIN, kotlin));
            }
        }

        boolean aggregator = own.isWorkspaceRoot() && !Files.isDirectory(dir.resolve("src"));
        if (!aggregator) {
            for (Dependency d : TestEngines.seedRoots(own)) add(scopes, Scope.TEST, TESTS, d);
            if (jupiter) add(scopes, Scope.TEST, TESTS, TestEngines.JUPITER);
            VersionSelector engine = pinned(JupiterLine.ENGINE, locked);
            // The aggregate artifact brings the engine itself.
            Set<Dependency> tests = Set.copyOf(scopes.getOrDefault(Scope.TEST, List.of()));
            boolean aggregate = tests.stream().anyMatch(d -> d.module().equals(TestEngines.JUPITER.module()));
            if (engine != null && !aggregate)
                add(scopes, Scope.TEST, TESTS, new Dependency(JupiterLine.ENGINE, engine));
        }

        scopes.replaceAll((scope, deps) -> deps.stream()
                .map(d -> {
                    VersionSelector v = pinned(d, locked);
                    return v == null ? d : d.withVersion(v);
                })
                .collect(Collectors.toCollection(ArrayList::new)));
        return own.withDependencyScopes(scopes).withProject(own.project().withKotlin(kotlin));
    }

    private static final Set<Scope> MAIN = Set.of(Scope.EXPORT, Scope.MAIN);
    private static final Set<Scope> TESTS = Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.TEST);

    /** Adds {@code d} to {@code scope} unless one of {@code held} names its module. */
    private static void add(Map<Scope, List<Dependency>> scopes, Scope scope, Set<Scope> held, Dependency d) {
        for (Scope s : held) {
            for (Dependency have : scopes.getOrDefault(s, List.of())) {
                if (have.module().equals(d.module())) return;
            }
        }
        scopes.computeIfAbsent(scope, k -> new ArrayList<>()).add(d);
    }

    private static @Nullable VersionSelector pinned(String module, Map<String, String> locked) {
        return pinned(new Dependency(module, VersionSelector.parse("latest")), locked);
    }

    private static @Nullable VersionSelector pinned(Dependency d, Map<String, String> locked) {
        if (d.isWorkspace() || d.isGit() || d.isPath() || d.isFile()) return null;
        String version = locked.get(d.packageKey());
        if (version == null || version.isBlank()) version = locked.get(d.module());
        return version == null || version.isBlank() ? null : new VersionSelector.Exact("=" + version, version);
    }
}
