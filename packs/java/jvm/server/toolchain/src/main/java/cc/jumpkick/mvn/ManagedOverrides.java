// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ManagedOverride;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.function.Predicate;

/**
 * The versions a POM manages otherwise than the parent and the BOMs that {@code
 * [java.platform-dependencies]} names. A property of the project ({@code <tomcat.version>}, or the one of
 * a BOM its parent imports, {@code <jackson-bom.version>}) changes what the parent manages in
 * Maven's effective model alone: a repository's copy of the parent, which is what a lock reads,
 * knows nothing of it. So is the choice between two BOMs, the first in Maven and the highest in jk.
 * The effective table is compared with what the written platforms say, whatever made the difference. A
 * BOM the project moves up is a platform row of its own; every other difference is a {@code
 * [java.managed-dependencies]} row, which beats every platform.
 */
final class ManagedOverrides {

    private final Map<String, Optional<Map<String, String>>> tables = new HashMap<>();

    /**
     * Adds to {@code byScope} what {@code em} manages otherwise than the platforms of {@code mgmt},
     * read through {@code repos}; {@code reactor} says which coordinates are POMs of the build itself.
     */
    List<ManagedOverride> add(
            EffectiveModel em,
            EffectiveModel.Management mgmt,
            RepoGroup repos,
            Predicate<String> reactor,
            Map<Scope, List<Dependency>> byScope,
            ImportReport.Builder report) {
        List<String> written = new ArrayList<>();
        for (Pom.Dep bom : mgmt.platform()) {
            if (PluginFacts.usable(bom.version()) != null) written.add(bom.module() + ":" + bom.version());
        }
        EffectiveModel.Ancestor parent = mgmt.parentPlatform();
        if (parent != null) written.add(parent.gav());
        EffectivePomBuilder builder = new EffectivePomBuilder(repos);
        Map<String, String> says = new HashMap<>();
        for (String gav : written) {
            if (reactor.test(gav)) continue;
            Optional<Map<String, String>> table = table(builder, gav, report);
            if (table.isEmpty()) return List.of();
            says = highest(says, table.get());
        }
        Map<String, String> maven = new TreeMap<>(em.managedTable());
        maven.keySet().removeAll(mgmt.own());
        List<ManagedOverride> out = new ArrayList<>();
        Map<String, String> left = differing(maven, says);
        if (left.isEmpty()) return out;
        for (Pom.Dep bom : mgmt.parentBoms()) {
            String version = PluginFacts.usable(bom.version());
            if (version == null) continue;
            Optional<Map<String, String>> table = table(builder, bom.module() + ":" + version, report);
            if (table.isEmpty()) continue;
            Map<String, String> with = highest(says, table.get());
            Map<String, String> then = differing(maven, with);
            if (then.size() >= left.size() || !left.keySet().containsAll(then.keySet())) continue;
            says = with;
            left = then;
            byScope.computeIfAbsent(Scope.PLATFORM, s -> new ArrayList<>()).add(DependencyMapping.toDependency(bom));
            out.add(new ManagedOverride(Scope.PLATFORM, bom.module(), version, ""));
        }
        Map<String, Pom.Dep> exclusions = em.managedExclusions();
        List<Dependency> rows = byScope.computeIfAbsent(Scope.MANAGED, s -> new ArrayList<>());
        for (Map.Entry<String, String> e : left.entrySet()) {
            String module = e.getKey();
            // The row takes the entry's place, so it says what that excludes too.
            Pom.Dep excluding = exclusions.get(module);
            Dependency row = row(module, e.getValue());
            rows.add(excluding == null ? row : ExclusionMapping.apply(row, excluding, report));
            out.add(new ManagedOverride(Scope.MANAGED, module, e.getValue(), says.getOrDefault(module, "")));
        }
        if (rows.isEmpty()) byScope.remove(Scope.MANAGED);
        // Jackson 2 and 3 have one artifact name each: a key that moved for the other's sake is no row of the report.
        else PomDependencies.uniquifyHandles(Map.of(Scope.MANAGED, rows), ImportReport.builder());
        return out;
    }

    /** {@code member} with the rows of {@link PomImporter#managed}. */
    JkBuild beside(
            JkBuild member,
            List<String> boms,
            Map<String, String> versions,
            RepoGroup repos,
            List<ManagedOverride> overrides,
            ImportReport.Builder report) {
        EffectivePomBuilder builder = new EffectivePomBuilder(repos);
        Map<String, String> says = new HashMap<>();
        for (String gav : boms) {
            Optional<Map<String, String>> table = table(builder, gav, report);
            if (table.isEmpty()) return member;
            says = highest(says, table.get());
        }
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(member.dependencies().byScope());
        Set<String> written = new HashSet<>();
        byScope.forEach((scope, of) -> of.stream()
                .filter(d -> !d.isPlatformManaged() && scope != Scope.PLATFORM)
                .forEach(d -> written.add(d.module())));
        List<Dependency> rows = new ArrayList<>(byScope.getOrDefault(Scope.MANAGED, List.of()));
        for (Map.Entry<String, String> e : new TreeMap<>(versions).entrySet()) {
            String said = says.getOrDefault(e.getKey(), "");
            if (said.equals(e.getValue()) || written.contains(e.getKey())) continue;
            Dependency row = row(e.getKey(), e.getValue());
            // An entry that only excludes takes the version: one module has one.
            boolean excludes = rows.stream().anyMatch(d -> d.module().equals(row.module()));
            if (excludes) rows.replaceAll(d -> d.module().equals(row.module()) ? d.withVersion(row.version()) : d);
            else rows.add(row);
            overrides.add(new ManagedOverride(Scope.MANAGED, e.getKey(), e.getValue(), said));
        }
        if (rows.isEmpty()) return member;
        byScope.put(Scope.MANAGED, rows);
        PomDependencies.uniquifyHandles(byScope, ImportReport.builder());
        return member.withDependencyScopes(byScope);
    }

    private static Dependency row(String module, String version) {
        return Dependency.of(module.substring(module.indexOf(':') + 1), module, VersionSelector.parse(version));
    }

    /** What of {@code maven} the platforms, which say {@code says}, manage at another version. */
    private static Map<String, String> differing(Map<String, String> maven, Map<String, String> says) {
        Map<String, String> out = new LinkedHashMap<>();
        maven.forEach((module, version) -> {
            String said = says.get(module);
            if (said != null && !said.equals(version)) out.put(module, version);
        });
        return out;
    }

    /** {@code a} with {@code b} beside it, as a lock folds two platforms: the higher version of a module. */
    private static Map<String, String> highest(Map<String, String> a, Map<String, String> b) {
        Map<String, String> out = new HashMap<>(a);
        b.forEach((module, version) -> out.merge(module, version, (x, y) -> Versions.compare(x, y) >= 0 ? x : y));
        return out;
    }

    /** What the BOM or parent {@code gav} manages as a repository has it; empty, with a row, when it cannot be read. */
    private Optional<Map<String, String>> table(EffectivePomBuilder builder, String gav, ImportReport.Builder report) {
        return tables.computeIfAbsent(gav, k -> {
            String[] c = gav.split(":", 3);
            try {
                Map<String, String> table = new HashMap<>();
                for (Pom.Dep d : builder.build(Coordinate.of(c[0], c[1], c[2])).managedDependencies()) {
                    if (d.version() != null && !d.version().isBlank()) table.putIfAbsent(d.module(), d.version());
                }
                return Optional.of(table);
            } catch (IOException | RuntimeException e) {
                report.warning(gav + " unreadable (" + e.getMessage()
                        + "): a version that the POM manages otherwise, by a property say, is not written");
                return Optional.empty();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return Optional.empty();
            }
        });
    }
}
