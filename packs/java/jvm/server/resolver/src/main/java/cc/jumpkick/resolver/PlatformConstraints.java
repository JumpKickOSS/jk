// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePom;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The versions a project's {@code [java.managed-dependencies]} entries and platform BOMs manage, with
 * the entry or BOM each one came from, and the two ways they touch declared roots: an exact user
 * pin on a managed module wins over the table, and a version-less {@code platform-managed} root
 * takes the managed version. {@link #versions()} is the constraint map the solvers and the row
 * assembler consult; it stays mutable because the language-runtime inject adds to it after
 * collection and the declared test-framework pins ({@link TestEngines#declaredTriggerPins}) after
 * {@link #apply}.
 *
 * <p>The managed table folds first, so a BOM that manages one of its modules at another version
 * gives way: the project's own entry is its say. Two BOMs that manage one module at different
 * versions resolve as every other disagreement does: the higher version wins. What only a sibling of
 * a workspace member says ({@code lent}) folds after all of the member's own and gives way to it.
 * Each way the losing say is kept as an override the lock reports.
 */
public final class PlatformConstraints {

    private final Map<String, String> versions = new LinkedHashMap<>();
    private final Map<String, String> provenance = new LinkedHashMap<>();

    /** {@link #versions} as collected, before the solve's edits; see {@link #collectedVersion}. */
    private final Map<String, String> collected = new LinkedHashMap<>();

    /** Per module, the other BOMs whose say the winning entry overrode. */
    private final Map<String, ManagementOverride> overrides = new LinkedHashMap<>();

    /** Module → the exclusions of the BOM entry that manages it; a module an entry without any manages is absent. */
    private final Map<String, BomExclusions> bomExclusions = new LinkedHashMap<>();

    /** The modules a {@code [java.managed-dependencies]} entry pins; their provenance is {@code jk.toml:<handle>}. */
    private final Set<String> managedByManifest = new HashSet<>();

    /** The modules managed on a sibling's word alone, which a version written for one of them comes before. */
    private final Set<String> managedBySibling = new HashSet<>();

    /** Per managed module, the patterns its entries exclude, each with the {@code jk.toml:<handle>} that wrote it. */
    private final Map<String, Map<String, Set<String>>> managedExclusions = new LinkedHashMap<>();

    /**
     * A module the project's managed table and a BOM, or two BOMs, manage at different versions.
     *
     * @param module the managed {@code group:artifact}
     * @param kept the version the lock uses: the project's own entry's, else the highest a BOM says
     * @param keptBy the winning BOM as {@code group:artifact:version}, or the {@code
     *     jk.toml:<handle>} of the managed entry
     * @param overridden every other BOM with the version it asked for, in the order met
     */
    record ManagementOverride(
            String module, String kept, String keptBy, boolean keptByManifest, List<OtherSay> overridden) {}

    /** The {@code group:artifact} patterns {@code bom} ({@code group:artifact:version}) excludes under a module it manages. */
    record BomExclusions(String bom, List<String> patterns) {}

    /** What another BOM asked for on a module whose version the winning entry keeps. */
    record OtherSay(String bom, String asked, boolean sibling) {}

    /**
     * The lines the lock reports, one per (winner, other BOM) pair: a pair that meets on one module
     * names the module, its kept version and the other BOM's say; a pair that meets on several
     * counts them and lists them, the first {@value #LISTED_MODULES} in full.
     */
    static final class OverrideLines {
        private static final int LISTED_MODULES = 3;

        private record Pair(String winner, boolean byManifest, String later, boolean sibling) {}

        private record Meeting(String module, String kept, String keptBy, String asked) {}

        private final Map<Pair, List<Meeting>> byPair = new LinkedHashMap<>();

        void add(ManagementOverride o) {
            for (OtherSay say : o.overridden()) {
                Pair pair = new Pair(
                        o.keptByManifest() ? "[java.managed-dependencies]" : o.keptBy(),
                        o.keptByManifest(),
                        say.bom(),
                        say.sibling());
                byPair.computeIfAbsent(pair, k -> new ArrayList<>())
                        .add(new Meeting(o.module(), o.kept(), o.keptBy(), say.asked()));
            }
        }

        List<String> render() {
            List<String> out = new ArrayList<>(byPair.size());
            byPair.forEach((pair, meetings) -> out.add(render(pair, meetings)));
            return out;
        }

        private static String render(Pair pair, List<Meeting> meetings) {
            String rule = pair.byManifest()
                    ? ""
                    : pair.sibling()
                            ? "; a module's own BOMs come before those of the workspace members it uses"
                            : "; the highest version wins";
            if (meetings.size() == 1) {
                Meeting m = meetings.getFirst();
                String keeper = pair.byManifest()
                        ? " from [java.managed-dependencies] (" + m.keptBy() + ")"
                        : " from " + m.keptBy();
                return m.module() + " " + m.kept() + keeper + " wins over " + m.asked() + " from " + pair.later()
                        + rule;
            }
            StringBuilder out = new StringBuilder();
            if (pair.byManifest()) {
                out.append("the project's [java.managed-dependencies] entries win over ")
                        .append(pair.later())
                        .append(" on ")
                        .append(meetings.size())
                        .append(" modules: ");
            } else {
                out.append(pair.winner())
                        .append(" wins over ")
                        .append(pair.later())
                        .append(" on ")
                        .append(meetings.size())
                        .append(" modules: ");
            }
            List<Meeting> ordered = new ArrayList<>(meetings);
            ordered.sort(Comparator.comparing(Meeting::module));
            List<String> listed = new ArrayList<>();
            for (Meeting m : ordered.subList(0, Math.min(LISTED_MODULES, ordered.size()))) {
                String handle = pair.byManifest() ? " (" + m.keptBy() + ")" : "";
                listed.add(m.module() + " " + m.kept() + handle + " over " + m.asked());
            }
            out.append(String.join(", ", listed));
            if (meetings.size() > LISTED_MODULES) {
                out.append(" and ").append(meetings.size() - LISTED_MODULES).append(" more");
            }
            return out.append(rule).toString();
        }
    }

    private PlatformConstraints() {}

    /**
     * What one BOM says, read off its effective POM once and shared by every table that imports it:
     * the version it manages each module at and the exclusions it writes on a module.
     */
    record BomTable(Map<String, String> versions, Map<String, List<String>> exclusions) {
        BomTable {
            // In the BOM's declaration order: the fold reports two BOMs' disagreements in it.
            versions = Collections.unmodifiableMap(new LinkedHashMap<>(versions));
            exclusions = Collections.unmodifiableMap(new LinkedHashMap<>(exclusions));
        }

        static BomTable of(EffectivePom bomPom) {
            return new BomTable(managedVersionsByModule(bomPom), bomExclusionsByModule(bomPom));
        }
    }

    /**
     * The {@link BomTable} of each BOM a lock has read, keyed by {@code group:artifact:version}. One
     * lock collects a platform table for the merged manifest and again for every workspace member,
     * and the members of a reactor import the same few BOMs, so the tables are derived once and each
     * collection copies from them; a member's own table stays its own because {@link #apply} and
     * the runtime inject edit it.
     */
    static final class BomTables {
        private final Map<String, BomTable> byGav = new ConcurrentHashMap<>();

        BomTable of(String gav, EffectivePom bomPom) {
            return byGav.computeIfAbsent(gav, k -> BomTable.of(bomPom));
        }
    }

    /**
     * Fold every {@code [java.managed-dependencies]} entry, then load every {@code [java.platform-dependencies]}
     * BOM in declaration order and fold its managed versions in; a module an earlier entry manages
     * at another version keeps the project's own entry, else the highest. {@code tables} is the
     * lock's memo of what each BOM says; a caller that collects once may hand a fresh one.
     */
    static PlatformConstraints collect(
            JkBuild project, RepoGroup repos, EffectivePomBuilder pomBuilder, BomTables tables)
            throws IOException, InterruptedException {
        return collect(project, repos, pomBuilder, tables, Set.of());
    }

    /** As above; the entries and BOMs of {@code lent} are a sibling's, folded after every other. */
    static PlatformConstraints collect(
            JkBuild project, RepoGroup repos, EffectivePomBuilder pomBuilder, BomTables tables, Set<String> lent)
            throws IOException, InterruptedException {
        PlatformConstraints c = new PlatformConstraints();
        c.fold(project, repos, pomBuilder, tables, lent);
        c.collected.putAll(c.versions);
        return c;
    }

    /** {@code group:artifact -> version} for every managed module. */
    Map<String, String> versions() {
        return versions;
    }

    /**
     * The {@code exclude} lists of the {@code [java.managed-dependencies]} entries, per {@code
     * group:artifact}: each pattern with the {@code jk.toml:<handle>} that declared it. They apply
     * to every edge onto the module, as Maven's dependencyManagement exclusions do.
     */
    Map<String, Map<String, Set<String>>> managedExclusions() {
        return managedExclusions;
    }

    /**
     * What the BOM entry that manages {@code module} excludes under it; {@code null} when it excludes
     * nothing, or a {@code [java.managed-dependencies]} entry manages the module in its place. As
     * under Maven, the patterns join those a POM writes on its own edge onto the module, and reach a
     * declared root only when that excludes nothing itself.
     */
    @Nullable
    BomExclusions bomExclusions(String module) {
        return bomExclusions.get(module);
    }

    /** Every module whose managing BOM entry excludes something; see {@link #bomExclusions(String)}. */
    Map<String, BomExclusions> bomExclusions() {
        return bomExclusions;
    }

    /**
     * What pinned {@code ga} at exactly {@code version}: a BOM as {@code group:artifact:version}, a
     * {@code [java.managed-dependencies]} entry as {@code jk.toml:<handle>}, or {@code null} when nothing did.
     */
    @Nullable
    String pinnedBy(String ga, String version) {
        String constrained = versions.get(ga);
        return constrained != null && constrained.equals(version) ? provenance.get(ga) : null;
    }

    /**
     * Per module the table still pins at the version it collected, {@code group:artifact →} the BOM
     * ({@code group:artifact:version}) or {@code [java.managed-dependencies]} entry ({@code
     * jk.toml:<handle>}) the pin came from. A module an exact root stripped, or whose version a
     * later edit replaced, is left out: no entry or BOM speaks for it.
     */
    Map<String, String> pinOrigins() {
        Map<String, String> out = new LinkedHashMap<>();
        provenance.forEach((ga, by) -> {
            String version = versions.get(ga);
            if (version != null && version.equals(collected.get(ga))) out.put(ga, by);
        });
        return out;
    }

    /**
     * The version the table managed {@code ga} at as collected from the manifest's entries and BOMs,
     * whatever the solve did to it since: an exact root strips the table's say on its module from
     * {@link #versions()}, and this still answers what the table said. {@code null} when no entry
     * or BOM of the table manages {@code ga}.
     */
    @Nullable
    String collectedVersion(String ga) {
        return collected.get(ga);
    }

    /**
     * Take {@code module}'s version and provenance as {@code from}'s table has them, where this
     * table does not manage it and {@code from} does. A workspace's shared table adopts a
     * versionless root's module this way from the table that folds every member's BOM. The BOM's
     * exclusions stay with {@code from}: they prune the rows of the members that hold the BOM, which
     * read them through rows of their own ({@link MemberPartitions}), not the workspace's plain row.
     */
    void adopt(String module, PlatformConstraints from) {
        String version = from.versions.get(module);
        if (version == null || versions.containsKey(module)) return;
        versions.put(module, version);
        collected.put(module, version);
        provenance.put(module, Objects.requireNonNull(from.provenance.get(module)));
    }

    /**
     * Apply the constraints to the declared roots: drop the table's say on modules the user pinned
     * exactly (except the injected runtimes, which carry the BOM's own version), then give every
     * {@code platform-managed} root its managed version — or, on a module an exact root of another
     * table pins, that pin's version: a written version is a user root, and a user root beats the
     * BOM for the coordinate in every table, as it does when a workspace merge sets one member's
     * {@code managed} row beside another member's pin. A root of {@code lent}, whose version a sibling
     * wrote, is no user root of this project: where the project's own table manages the module it
     * takes that version, as a consumer's dependencyManagement governs what a library brings. Where
     * siblings alone speak, it has the highest version that one of them, or a BOM of theirs, says.
     */
    LockRoots.Roots apply(LockRoots.Roots declared, Set<String> injectedRuntimes, Map<String, List<String>> lent) {
        LockRoots.Roots roots = new LockRoots.Roots(
                governed(declared.main(), injectedRuntimes, lent),
                governed(declared.test(), injectedRuntimes, lent),
                declared.processor(),
                declared.fileDeps());
        Map<String, String> pinned = exactPins(roots);
        Set<String> kept = new HashSet<>(injectedRuntimes);
        for (String module : managedBySibling) if (lent.containsKey(module)) kept.add(module);
        stripBomForExactRoots(roots.main(), versions, provenance, kept, managedByManifest);
        // A version of the tests that is the table's own takes nothing from it: main's graph has no other word.
        stripBomForExactRoots(roots.test(), versions, provenance, kept, versions.keySet());
        stripBomForExactRoots(roots.processor(), versions, provenance, kept, managedByManifest);
        overrides.keySet().retainAll(versions.keySet());
        return new LockRoots.Roots(
                materializePlatformManaged(roots.main(), pinned),
                materializePlatformManaged(roots.test(), pinned),
                materializePlatformManaged(roots.processor(), pinned),
                roots.fileDeps());
    }

    /**
     * {@code roots}, each of {@code lent} under the version and exclusions of the project's own table
     * where that manages it, else at the highest version of its siblings'.
     */
    private List<Dependency> governed(
            List<Dependency> roots, Set<String> injectedRuntimes, Map<String, List<String>> lent) {
        List<Dependency> out = new ArrayList<>(roots.size());
        for (Dependency d : roots) {
            String version = versions.get(d.module());
            List<String> asked = lent.get(d.module());
            if (asked == null || injectedRuntimes.contains(d.module()) || d.isWorkspace() || d.isGit() || d.isPath()) {
                out.add(d);
                continue;
            }
            if (version == null || managedBySibling.contains(d.module())) {
                boolean versioned = d.version() instanceof VersionSelector.Exact || d.isPlatformManaged();
                String highest = Stream.concat(asked.stream(), Stream.ofNullable(version))
                        .max(Versions::compare)
                        .orElse(null);
                out.add(versioned && highest != null ? d.withVersion(VersionSelector.parse("=" + highest)) : d);
                continue;
            }
            Set<String> excluded = new LinkedHashSet<>(d.exclusions());
            BomExclusions managed = bomExclusions.get(d.module());
            if (managed != null) excluded.addAll(managed.patterns());
            out.add(d.asPlatformManaged().withExclusions(new ArrayList<>(excluded)));
        }
        return out;
    }

    /** {@code module -> version} for every root with a written exact version, the first per module. */
    private static Map<String, String> exactPins(LockRoots.Roots roots) {
        Map<String, String> pinned = new LinkedHashMap<>();
        for (List<Dependency> declared : List.of(roots.main(), roots.test(), roots.processor())) {
            for (Dependency d : declared) {
                if (!d.isPlatformManaged() && d.version() instanceof VersionSelector.Exact exact) {
                    pinned.putIfAbsent(d.module(), exact.version());
                }
            }
        }
        return pinned;
    }

    private void fold(
            JkBuild project, RepoGroup repos, EffectivePomBuilder pomBuilder, BomTables tables, Set<String> lent)
            throws IOException, InterruptedException {
        List<Dependency> managed = project.dependencies().of(Scope.MANAGED);
        List<Dependency> boms = project.dependencies().of(Scope.PLATFORM);
        foldManaged(managed.stream().filter(d -> !lent.contains(d.module())).toList(), repos);
        foldBoms(boms.stream().filter(d -> !lent.contains(d.module())).toList(), repos, pomBuilder, tables, Set.of());
        Set<String> own = Set.copyOf(versions.keySet());
        foldManaged(managed.stream().filter(d -> lent.contains(d.module())).toList(), repos);
        foldBoms(boms.stream().filter(d -> lent.contains(d.module())).toList(), repos, pomBuilder, tables, own);
        managedBySibling.addAll(versions.keySet());
        managedBySibling.removeAll(own);
    }

    /** Folds {@code boms} in, in order; {@code governed} are the modules the member's own table has managed, which keep their version. */
    private void foldBoms(
            List<Dependency> boms,
            RepoGroup repos,
            EffectivePomBuilder pomBuilder,
            BomTables tables,
            Set<String> governed)
            throws IOException, InterruptedException {
        for (Dependency platformDep : boms) {
            // Resolve caret/tilde/latest/snapshot against repo metadata, then load *that* BOM's
            // catalog. Exact pins skip metadata. Open ranges are still rejected.
            String bomVersion =
                    PlatformBomVersions.resolve(repos, platformDep.group(), platformDep.name(), platformDep.version());
            Coordinate bomCoord = Coordinate.of(platformDep.group(), platformDep.name(), bomVersion);
            EffectivePom bomPom = load(platformDep, bomCoord, pomBuilder);
            String bomLabel = bomCoord.toGav();
            BomTable table = tables.of(bomLabel, bomPom);
            for (Map.Entry<String, String> m : table.versions().entrySet()) {
                String existing = versions.get(m.getKey());
                if (existing == null) {
                    versions.put(m.getKey(), m.getValue());
                    provenance.put(m.getKey(), bomLabel);
                } else if (!existing.equals(m.getValue())) {
                    laterBomDisagrees(m.getKey(), existing, bomLabel, m.getValue(), governed.contains(m.getKey()));
                }
                // The entry that manages the module speaks whole: its version and its exclusions.
                if (bomLabel.equals(provenance.get(m.getKey()))) {
                    List<String> patterns = table.exclusions().get(m.getKey());
                    if (patterns == null) bomExclusions.remove(m.getKey());
                    else bomExclusions.put(m.getKey(), new BomExclusions(bomLabel, patterns));
                }
            }
            // An entry of the BOM that writes no version excludes all the same, where none that writes one speaks.
            table.exclusions().forEach((module, patterns) -> {
                if (!versions.containsKey(module))
                    bomExclusions.putIfAbsent(module, new BomExclusions(bomLabel, patterns));
            });
            // Quarkus (and other) BOMs pin maven-resolver-api/impl via dependencyManagement but
            // often omit named-locks. Bare edges are exact under a platform (EffectivePom fill),
            // but keep the family in the platform map for preferredVersion / pinned-by when an
            // edge arrives without a fill.
            alignMavenResolverFamily(versions, provenance, bomPom, bomLabel);
        }
    }

    /**
     * The BOM's effective POM. A BOM the manifest declares that no repository has is the missing
     * POM itself; one a plugin's table implied is refused naming the table, since the user wrote
     * a version, not the coordinate the lock went looking for.
     */
    private static EffectivePom load(Dependency platformDep, Coordinate bomCoord, EffectivePomBuilder pomBuilder)
            throws IOException, InterruptedException {
        try {
            return pomBuilder.build(bomCoord);
        } catch (MavenRepo.ArtifactNotFoundException e) {
            String table = platformDep.impliedBy();
            if (table == null || e instanceof MavenRepo.NotAskedException) throw e;
            throw new IllegalStateException(
                    "platform BOM " + bomCoord.toGav() + " is in no declared repository (" + e.getMessage()
                            + "); set `[" + JavaTable.key(table) + "] version` to a published release",
                    e);
        }
    }

    /**
     * Every {@code [java.managed-dependencies]} entry becomes the module's version, provenance {@code
     * jk.toml:<handle>}, and its {@code exclude} list joins the module's managed exclusions. A
     * floating selector is resolved against the repositories' metadata as a BOM's is; the first
     * entry on a module wins the version. One without a version says nothing of it.
     */
    private void foldManaged(List<Dependency> entries, RepoGroup repos) throws IOException, InterruptedException {
        for (Dependency managed : entries) {
            if (!managed.isPlatformManaged()) {
                String version = PlatformBomVersions.resolve(repos, managed.group(), managed.name(), managed.version());
                if (versions.putIfAbsent(managed.module(), version) == null) {
                    provenance.put(managed.module(), "jk.toml:" + managed.library());
                    managedByManifest.add(managed.module());
                }
            }
            if (managed.exclusions().isEmpty()) continue;
            Map<String, Set<String>> patterns =
                    managedExclusions.computeIfAbsent(managed.module(), k -> new LinkedHashMap<>());
            for (String pattern : managed.exclusions()) {
                patterns.computeIfAbsent(pattern, k -> new LinkedHashSet<>()).add("jk.toml:" + managed.library());
            }
        }
    }

    /**
     * A later BOM manages {@code module} at {@code asked} where an earlier entry said {@code kept}: the
     * project's own managed entry stands, so does what a member's own table says over a sibling's BOM
     * ({@code governed}), and between BOMs the higher version wins. The losing say is kept for {@link #renderedOverrides}.
     */
    private void laterBomDisagrees(String module, String kept, String bomLabel, String asked, boolean governed) {
        String keptBy = Objects.requireNonNull(provenance.get(module));
        boolean byManifest = managedByManifest.contains(module);
        if (byManifest || governed || Versions.compare(kept, asked) >= 0) {
            overrides
                    .computeIfAbsent(
                            module, k -> new ManagementOverride(module, kept, keptBy, byManifest, new ArrayList<>()))
                    .overridden()
                    .add(new OtherSay(bomLabel, asked, governed));
            return;
        }
        ManagementOverride prior = overrides.remove(module);
        List<OtherSay> losers = new ArrayList<>(prior == null ? List.of() : prior.overridden());
        losers.add(new OtherSay(keptBy, kept, false));
        versions.put(module, asked);
        provenance.put(module, bomLabel);
        overrides.put(module, new ManagementOverride(module, asked, bomLabel, false, losers));
    }

    /**
     * One line per (winner, other BOM) pair, in the order the pairs were met, folding every module
     * the pair disagrees on. A module the project pins exactly is not here: the pin beats every BOM.
     */
    List<String> renderedOverrides() {
        OverrideLines lines = new OverrideLines();
        overrides.values().forEach(lines::add);
        return lines.render();
    }

    /**
     * The {@code <exclusions>} a BOM's {@code dependencyManagement} writes on a module, as
     * {@code group:artifact} patterns ({@code *} where the BOM wrote one), each from the module's first
     * plain entry, else its first classified one, whether it writes a version or not.
     */
    private static Map<String, List<String>> bomExclusionsByModule(EffectivePom bomPom) {
        Map<String, Pom.Dep> plain = new LinkedHashMap<>();
        Map<String, Pom.Dep> classifiedOnly = new LinkedHashMap<>();
        for (Pom.Dep m : bomPom.managedDependencies()) {
            (classified(m) ? classifiedOnly : plain).putIfAbsent(m.module(), m);
        }
        classifiedOnly.forEach(plain::putIfAbsent);
        Map<String, List<String>> out = new LinkedHashMap<>();
        for (Pom.Dep m : plain.values()) {
            if (m.exclusions().isEmpty()) continue;
            List<String> patterns = new ArrayList<>(m.exclusions().size());
            for (Pom.Dep.Exclusion x : m.exclusions()) patterns.add(x.groupId() + ":" + x.artifactId());
            out.put(m.module(), List.copyOf(patterns));
        }
        return out;
    }

    private static boolean classified(Pom.Dep m) {
        return m.classifier() != null && !m.classifier().isBlank();
    }

    /**
     * One version per {@code group:artifact} from a BOM's managed entries. Maven manages per
     * classifier, and a BOM's own plain entry can sit beside classified variants an import
     * carries at another version; the platform map is per module, so the plain entry is the
     * module's version and a classified entry only speaks for a module that has no plain one.
     */
    private static Map<String, String> managedVersionsByModule(EffectivePom bomPom) {
        Map<String, String> plain = new LinkedHashMap<>();
        Map<String, String> classifiedOnly = new LinkedHashMap<>();
        for (Pom.Dep m : bomPom.managedDependencies()) {
            if (m.version() == null || m.version().isBlank()) continue;
            (classified(m) ? classifiedOnly : plain).putIfAbsent(m.module(), m.version());
        }
        for (Map.Entry<String, String> e : classifiedOnly.entrySet()) plain.putIfAbsent(e.getKey(), e.getValue());
        return plain;
    }

    /**
     * Artifacts that must share one {@code maven-resolver} line. When a platform BOM manages any
     * core resolver jar (or declares {@code maven-resolver.version}), pin the rest of the family
     * to that line if still unconstrained.
     */
    private static final List<String> MAVEN_RESOLVER_FAMILY = List.of(
            "maven-resolver-api",
            "maven-resolver-spi",
            "maven-resolver-util",
            "maven-resolver-impl",
            "maven-resolver-named-locks",
            "maven-resolver-connector-basic",
            "maven-resolver-transport-wagon",
            "maven-resolver-transport-http",
            "maven-resolver-transport-file");

    /**
     * Fill maven-resolver family gaps in {@code bomConstraints} so named-locks cannot float to a major line that
     * breaks {@code NamedLockFactory.getLock(String)}. Public: the plugin tool-closure path aligns the same facts.
     */
    public static void alignMavenResolverFamily(
            Map<String, String> bomConstraints,
            Map<String, String> constraintProvenance,
            EffectivePom bomPom,
            String bomLabel) {
        String line = bomPom.properties().get("maven-resolver.version");
        if (line == null || line.isBlank()) {
            // Prefer the BOM's own managed api/impl pin over a line already present from an
            // earlier BOM (those are already in bomConstraints; we only fill gaps).
            for (Pom.Dep m : bomPom.managedDependencies()) {
                if (m.version() == null || m.version().isBlank() || m.module() == null) continue;
                if ("org.apache.maven.resolver:maven-resolver-api".equals(m.module())
                        || "org.apache.maven.resolver:maven-resolver-impl".equals(m.module())) {
                    line = m.version();
                    if (m.module().endsWith(":maven-resolver-api")) break;
                }
            }
        }
        if (line == null || line.isBlank()) return;
        String provenance = bomLabel + " (maven-resolver family)";
        for (String art : MAVEN_RESOLVER_FAMILY) {
            String mod = "org.apache.maven.resolver:" + art;
            if (bomConstraints.putIfAbsent(mod, line) == null) {
                constraintProvenance.put(mod, provenance);
            }
        }
    }

    /** The modules that only a sibling's table manages: the version is a floor there. */
    Set<String> managedBySibling() {
        return managedBySibling;
    }

    private static void stripBomForExactRoots(
            List<Dependency> declared,
            Map<String, String> bomConstraints,
            Map<String, String> constraintProvenance,
            Set<String> injectedRuntimes,
            Set<String> managedByManifest) {
        for (Dependency d : declared) {
            if (d.isPlatformManaged()) continue;
            if (!(d.version() instanceof VersionSelector.Exact exact)) continue;
            // A root that agrees with the project's own managed entry has nothing to override: the
            // entry keeps governing every edge onto the module at that version, as a POM's
            // dependencyManagement does.
            if (managedByManifest.contains(d.module()) && exact.version().equals(bomConstraints.get(d.module())))
                continue;
            // An INJECTED runtime root is jk's own bookkeeping, not a user override — it
            // already carries the BOM's managed version, and stripping the BOM here would
            // flip every other edge of the GA to raw POM fills (grails-core declares a
            // groovy NEWER than grails-bom manages → unsat).
            if (injectedRuntimes.contains(d.module())) continue;
            if (bomConstraints.containsKey(d.module())) {
                bomConstraints.remove(d.module());
                constraintProvenance.remove(d.module());
            }
        }
    }

    /**
     * Every {@code platform-managed} root at its managed version — the table's, or the version an
     * exact root of another table {@code pinned} the module at — and every root a BOM manages
     * without exclusions of its own under the BOM's managed exclusions — a root's own {@code exclude}
     * list always wins outright, as under Maven.
     */
    private List<Dependency> materializePlatformManaged(List<Dependency> declared, Map<String, String> pinned) {
        List<Dependency> roots = new ArrayList<>(declared.size());
        for (Dependency d : declared) {
            Dependency root = d;
            if (d.isPlatformManaged()) {
                String managed = versions.getOrDefault(d.module(), pinned.get(d.module()));
                // The launcher jk injects rides a managed Jupiter; a BOM that manages Jupiter but not
                // the launcher still names the line it runs on.
                if (managed == null && d.module().equals(JupiterLine.LAUNCHER)) {
                    managed = JupiterLine.launcherForManaged(versions);
                    if (managed == null) managed = JupiterLine.launcherForManaged(pinned);
                }
                if (managed == null) {
                    throw new IllegalStateException("`" + d.module()
                            + "` has no version and no platform BOM manages it; add a `version` or a BOM that does");
                }
                root = Dependency.of(d.library(), d.module(), VersionSelector.parse("=" + managed))
                        .withOptional(d.optional())
                        .withKind(d.kind())
                        .withClassifier(d.classifier())
                        .withFeatures(d.requestedFeatures(), d.defaultFeatures())
                        .withExclusions(d.exclusions());
            }
            BomExclusions managed = bomExclusions.get(d.module());
            if (managed != null && root.exclusions().isEmpty() && !root.isWorkspace() && !root.isGit()) {
                root = root.withExclusions(managed.patterns());
            }
            roots.add(root);
        }
        return roots;
    }
}
