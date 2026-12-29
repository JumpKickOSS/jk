// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.Pom;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Consumer;

/**
 * The edges between members of an imported reactor: a dependency on a sibling becomes a
 * {@code workspace = true} edge, a reactor BOM leaves {@code [platform]} for
 * the rows that say what it manages, a reactor POM the
 * workspace does not build is dropped or, for a {@code <type>pom</type>} edge to an aggregator,
 * rewritten onto the dependent as the aggregator's own classpath dependencies.
 */
final class SiblingEdges {

    private SiblingEdges() {}

    /**
     * Map {@code group:artifact} → sibling project name for every unit in the workspace (root +
     * members) so inter-module deps become {@code workspace = true}.
     */
    static Map<String, String> siblingGaIndex(JkBuild root, Collection<JkBuild> modules) {
        Map<String, String> ga = new LinkedHashMap<>();
        ga.put(
                root.project().group() + ":" + root.project().name(),
                root.project().name());
        for (JkBuild m : modules) {
            ga.put(m.project().group() + ":" + m.project().name(), m.project().name());
        }
        return ga;
    }

    /**
     * Convert deps whose GA matches a workspace sibling into workspace edges, each under the handle
     * the Maven dependency was written under; an edge to a name in {@code sharedNames} carries the
     * dependency's group so it picks one member. Maven {@code <type>test-jar</type>}, or the classifier
     * {@code tests}, becomes
     * {@code kind = "tests"} (Mill testModuleDeps) under its {@code -tests} handle. A BOM of
     * the reactor leaves {@code [platform]}, for the lock fetches a BOM from a repository, which a
     * reactor BOM is not in: its versions are already on the declared dependencies, and what it
     * manages of the rest is written in its place ({@link ReactorManaged#rows}). A
     * dependency on a reactor POM the workspace does not build ({@code unbuilt}: an aggregator, a
     * module of an inactive profile) is dropped with a row, since no repository has it either; a
     * {@code <type>pom</type>} edge to an aggregator is rewritten in place: the aggregator's own
     * compile and runtime dependencies, which Maven put on the dependent's classpath through the
     * pom, are written on the dependent, a sibling among them as a workspace edge.
     */
    static JkBuild rewrite(
            JkBuild module,
            Map<String, String> siblingByGa,
            Set<String> sharedNames,
            Map<String, String> bomByGa,
            Map<String, ReactorModules.Unbuilt> unbuilt,
            Set<String> importedBoms,
            ReactorManaged managed,
            String moduleKey,
            ModuleRows rows) {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        Map<Scope, List<Dependency>> carried = new EnumMap<>(Scope.class);
        Set<String> declared = declaredModules(module);
        Set<String> dropped = new HashSet<>();
        List<String> boms = new ArrayList<>();
        boolean changed = false;
        for (Scope scope : Scope.values()) {
            List<Dependency> in = module.dependencies().of(scope);
            if (in.isEmpty()) continue;
            List<Dependency> out = new ArrayList<>(in.size());
            for (Dependency d : in) {
                // A managed version for a reactor module is the workspace's to supply; the row has
                // nothing to pin, whether the module is a member, an aggregator or a reactor BOM.
                if (scope == Scope.MANAGED && namesReactorPom(d.module(), siblingByGa, unbuilt, bomByGa)) {
                    changed = true;
                    continue;
                }
                String bomPath = scope == Scope.PLATFORM ? bomByGa.get(d.module()) : null;
                if (bomPath != null) {
                    changed = true;
                    importedBoms.add(bomPath);
                    boms.add(d.module());
                    rows.add(
                            moduleKey,
                            ImportReport.Severity.WARNING,
                            "reactor BOM " + bomPath + " (" + d.module() + ")" + MANAGES);
                    continue;
                }
                String siblingName = siblingByGa.get(d.module());
                if (siblingName == null) {
                    ReactorModules.Unbuilt reactorPom = unbuilt.get(d.module());
                    if (reactorPom != null) {
                        changed = true;
                        boolean platform = scope == Scope.PLATFORM;
                        List<String> written = reactorPom.carriesOnto(platform)
                                ? carry(
                                        reactorPom.classpath(),
                                        siblingByGa,
                                        sharedNames,
                                        declared,
                                        carried,
                                        said -> rows.add(moduleKey, ImportReport.Severity.WARNING, said))
                                : List.of();
                        rows.add(
                                moduleKey,
                                reactorPom.carriesOnto(platform)
                                        ? ImportReport.Severity.WARNING
                                        : ImportReport.Severity.ERROR,
                                reactorPom.row(d.module(), platform, written));
                        dropped.add(d.library());
                        continue;
                    }
                    // External test-jar keeps kind=tests (lock/resolve map to g:a:jar:tests).
                    out.add(d);
                    if (d.isTestsKind()) changed = true;
                    continue;
                }
                changed = true;
                if (scope == Scope.PLATFORM) {
                    boms.add(d.module());
                    rows.add(moduleKey, ImportReport.Severity.WARNING, "sibling BOM " + d.module() + MANAGES);
                    continue;
                }
                // The edge keeps the handle the Maven dependency was written under — the
                // artifactId, `-tests` for a test-jar, a collision rename — so a feature list
                // naming it still does, and the jar and the test-jar of one sibling stay two rows.
                // mapDependencies already forced tests-kind deps into a test scope, so kind is
                // carried as-is — never emitted where the parser would reject it.
                Dependency ws = sharedNames.contains(siblingName)
                        ? Dependency.workspace(siblingName, d.group())
                        : Dependency.workspace(siblingName);
                ws = ws.withLibrary(d.library()).withOptional(d.optional()).withExclusions(d.exclusions());
                if (!testsOf(d)) {
                    if (d.classifier() != null) rows.add(moduleKey, ImportReport.Severity.WARNING, noSuchJar(d));
                    out.add(ws);
                    continue;
                }
                ws = ws.withKind(DependencyKind.TESTS);
                if (scope == Scope.TEST || scope == Scope.TEST_DEV) {
                    out.add(ws);
                    continue;
                }
                carried.computeIfAbsent(Scope.TEST, k -> new ArrayList<>()).add(ws);
                rows.add(
                        moduleKey,
                        ImportReport.Severity.WARNING,
                        d.module() + ": tests jar in [" + scope.tomlTable() + "] moved to [java.test-dependencies]");
            }
            byScope.put(scope, out);
        }
        if (!changed) return module;
        for (String bom : boms) {
            managed.rows(bom).forEach((scope, in) -> {
                for (Dependency d : in) {
                    if (declared.contains(d.module())
                            || namesReactorPom(d.module(), siblingByGa, unbuilt, bomByGa)
                            || holds(carried, scope, d.module())) continue;
                    carried.computeIfAbsent(scope, k -> new ArrayList<>()).add(d);
                }
            });
        }
        for (var e : carried.entrySet()) {
            byScope.computeIfAbsent(e.getKey(), k -> new ArrayList<>()).addAll(e.getValue());
        }
        if (!carried.isEmpty()) {
            ImportReport.Builder handles = ImportReport.builder();
            PomDependencies.uniquifyHandles(byScope, handles);
            rows.addAll(moduleKey, handles.build());
        }
        for (List<Dependency> deps : byScope.values()) for (Dependency d : deps) dropped.remove(d.library());
        JkBuild rewritten = module.withDependencyScopes(byScope);
        return dropped.isEmpty() ? rewritten : rewritten.withFeatures(withoutHandles(module.features(), dropped));
    }

    /**
     * {@code root} with the managed rows every one of {@code members} has, which it leaves out of
     * them: a reactor BOM a parent imports is every module's, and the root's table is too.
     */
    static JkBuild hoistManaged(JkBuild root, Map<String, JkBuild> members) {
        if (members.size() < 2) return root;
        List<Dependency> shared = new ArrayList<>(
                members.values().iterator().next().dependencies().of(Scope.MANAGED));
        for (JkBuild m : members.values()) shared.retainAll(m.dependencies().of(Scope.MANAGED));
        List<Dependency> rows = new ArrayList<>(root.dependencies().of(Scope.MANAGED));
        shared.removeIf(d -> rows.stream().anyMatch(r -> r.module().equals(d.module()) && !r.equals(d)));
        if (shared.isEmpty()) return root;
        members.replaceAll((path, m) -> {
            List<Dependency> own = new ArrayList<>(m.dependencies().of(Scope.MANAGED));
            own.removeAll(shared);
            return withManaged(m, own);
        });
        for (Dependency d : shared) if (!rows.contains(d)) rows.add(d);
        return withManaged(root, rows);
    }

    private static JkBuild withManaged(JkBuild build, List<Dependency> rows) {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(build.dependencies().byScope());
        if (rows.isEmpty()) {
            byScope.remove(Scope.MANAGED);
        } else {
            byScope.put(Scope.MANAGED, rows);
            PomDependencies.uniquifyHandles(byScope, ImportReport.builder());
        }
        return build.withDependencyScopes(byScope);
    }

    /** What a row says of a BOM of the reactor. */
    private static final String MANAGES = ": versions applied to dependencies, and what else it manages written to"
            + " [java.managed-dependencies]; no [java.platform-dependencies] row for it (it is unpublished)";

    private static boolean holds(Map<Scope, List<Dependency>> rows, Scope scope, String module) {
        return rows.getOrDefault(scope, List.of()).stream()
                .anyMatch(d -> d.module().equals(module));
    }

    /** {@code features} with no list naming a dropped dependency's handle, which nothing declares now. */
    static Features withoutHandles(Features features, Set<String> dropped) {
        Map<String, Feature> byName = new LinkedHashMap<>();
        for (var e : features.byName().entrySet()) {
            Feature f = e.getValue();
            List<String> deps =
                    f.deps().stream().filter(n -> !dropped.contains(n)).toList();
            byName.put(e.getKey(), new Feature(f.name(), deps, f.features()));
        }
        return new Features(byName, features.defaults());
    }

    /** True when {@code module} is a POM of the reactor: a member, an aggregator or a reactor BOM. */
    static boolean namesReactorPom(
            String module,
            Map<String, String> siblingByGa,
            Map<String, ReactorModules.Unbuilt> unbuilt,
            Map<String, String> bomByGa) {
        return siblingByGa.containsKey(module) || unbuilt.containsKey(module) || bomByGa.containsKey(module);
    }

    /**
     * Whether {@code d}, onto a module of the build, is onto its tests: a test-jar, or the jar that
     * {@code maven-jar-plugin}'s {@code test-jar} goal gives the classifier {@code tests}.
     */
    private static boolean testsOf(Dependency d) {
        return d.isTestsKind() || PackageId.TESTS_CLASSIFIER.equals(d.classifier());
    }

    private static String noSuchJar(Dependency d) {
        return d.module() + ": classifier " + d.classifier() + " names a jar of a module of this build that jk does not"
                + " build; the dependency is written on the module's own classes";
    }

    /** Every {@code group:artifact} the module declares in any scope, so a carried dependency is not written twice. */
    private static Set<String> declaredModules(JkBuild module) {
        Set<String> modules = new HashSet<>();
        for (Scope scope : Scope.values()) {
            for (Dependency d : module.dependencies().of(scope)) {
                if (d.module() != null) modules.add(d.module());
            }
        }
        return modules;
    }

    /**
     * Write an aggregator's classpath dependencies onto the dependent, in the scope each holds
     * under Maven (compile or runtime), a sibling as a workspace edge. Returns what was written, as
     * {@code group:artifact} with {@code (workspace)} on a sibling; a coordinate the dependent
     * declares itself is left to that declaration.
     */
    private static List<String> carry(
            List<Pom.Dep> classpath,
            Map<String, String> siblingByGa,
            Set<String> sharedNames,
            Set<String> declared,
            Map<Scope, List<Dependency>> carried,
            Consumer<String> say) {
        List<String> written = new ArrayList<>();
        for (Pom.Dep dep : classpath) {
            if (!declared.add(dep.module())) continue;
            Dependency d = DependencyMapping.toDependency(dep);
            Scope scope = DependencyMapping.scope(dep.scope());
            String siblingName = siblingByGa.get(dep.module());
            boolean tests = siblingName == null ? d.isTestsKind() : testsOf(d);
            if (tests) scope = Scope.TEST;
            if (siblingName != null) {
                Dependency ws = sharedNames.contains(siblingName)
                        ? Dependency.workspace(siblingName, dep.groupId())
                        : Dependency.workspace(siblingName);
                ws = ws.withLibrary(d.library());
                if (!tests && d.classifier() != null) say.accept(noSuchJar(d));
                d = tests ? ws.withKind(DependencyKind.TESTS) : ws;
                written.add(dep.module() + " (workspace)");
            } else {
                written.add(dep.module());
            }
            carried.computeIfAbsent(scope, k -> new ArrayList<>()).add(d);
        }
        return written;
    }
}
