// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.PomParseException;
import cc.jumpkick.repo.RepoArtifactResolver;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.repo.SpdxLicenses;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.time.Instant;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.BooleanSupplier;
import java.util.function.Function;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * Fold the three resolved graphs plus the file dependencies into {@link Lockfile} rows. The same
 * module at the same version accumulates every scope that reaches it; the same module at a
 * different version is a separate row carrying only that graph's scopes — that is the lockfile's
 * row identity. Every Maven row is downloaded (in parallel, through {@link ArtifactMaterializer})
 * before it is written, so a row never lands without the checksum of the file it names.
 */
final class LockfileAssembler {

    private final RepoGroup repos;
    private final Function<String, RepoGroup> reposFor;
    private final KmpRedirects kmp;
    private final Function<String, EffectivePomBuilder> pomBuilderFor;
    private final PlatformConstraints constraints;
    private final Map<String, List<String>> activatedFeatures;
    private Set<String> workspaceModules = Set.of();

    /** The platform words a package is locked for, null for every platform's; see {@link #platforms}. */
    private Function<String, @Nullable List<String>> platformsOf = pkg -> null;

    /** The package keys the manifest declares: every platform's whatever else reaches them. */
    private Set<String> declaredKeys = Set.of();

    /** The platforms the lock is made for. */
    private List<String> covered = List.of();

    /**
     * A package only some platforms take without an artifact: no repository publishes it, or with
     * {@code unasked} none could be asked.
     */
    private record Missing(@Nullable IOException unasked) {}

    /** The missing ones, by {@code <package key>@<version>}: left out of the rows, and see {@link #gaps}. */
    private final Map<String, Missing> missing = new ConcurrentHashMap<>();

    /** The replaced lock's rows that pin a file, by {@code <package key>@<version>}. */
    private Map<String, Lockfile.Artifact> held = Map.of();

    /** The platforms the replaced lock has a row for, by {@code <package key>@<version>}. */
    private Map<String, List<String>> replacedRows = Map.of();

    /** The platforms the replaced lock says lack an artifact, by {@code <package key>@<version>}. */
    private Map<String, List<String>> heldGaps = Map.of();

    private Instant askedSince = Instant.EPOCH;

    /**
     * @param reposFor the group a package's artifact is fetched from: {@code repos} plus the
     *     repositories a dependency POM declared for the subtree the package was reached through
     * @param pomBuilderFor the POM builder a package's POM is read through: the one the solve read
     *     it with, over the same repositories as {@code reposFor}
     * @param activatedFeatures cross-package features activated per library module, for {@code pinnedBy}
     */
    LockfileAssembler(
            RepoGroup repos,
            Function<String, RepoGroup> reposFor,
            KmpRedirects kmp,
            Function<String, EffectivePomBuilder> pomBuilderFor,
            PlatformConstraints constraints,
            Map<String, List<String>> activatedFeatures) {
        this.repos = repos;
        this.reposFor = reposFor;
        this.kmp = kmp;
        this.pomBuilderFor = pomBuilderFor;
        this.constraints = constraints;
        this.activatedFeatures = activatedFeatures;
    }

    /** Packages the workspace builds: present in the graph so parents name them, never a lock row. */
    void workspaceModules(Set<String> gas) {
        this.workspaceModules = gas == null ? Set.of() : Set.copyOf(gas);
    }

    /**
     * The platforms the lock is made for, and which of them take each package ({@link
     * MavenPackageSource#platformsOf}): a row only edges whose classifier names the platform reach is
     * marked with them, and its digest is the one the repository publishes when this host's build
     * never takes it.
     */
    void platforms(List<String> covered, Function<String, @Nullable List<String>> platformsOf) {
        this.covered = covered;
        this.platformsOf = platformsOf;
    }

    /**
     * The lock being replaced. Another platform's row, and one of a {@code pom}-packaged module that
     * holds a jar, keep the digest and source it has for the same package at the same version, as
     * long as that repository is still asked for it: the file is normally not on this machine, and
     * offline nobody can say its digest again.
     */
    void held(Lockfile lock) {
        Map<String, Lockfile.Artifact> rows = new HashMap<>();
        for (Lockfile.Artifact row : lock.artifacts()) {
            if (row.checksum() != null) rows.putIfAbsent(row.name() + "@" + row.version(), row);
        }
        this.held = rows;
    }

    /**
     * The lock being replaced, whichever of its rows are {@link #held}: what it had for a platform and
     * is published no more is said, and what it says is not published stands where nobody can be asked.
     */
    void replaced(Lockfile lock) {
        Map<String, List<String>> rows = new HashMap<>();
        for (Lockfile.Artifact row : lock.artifacts()) {
            if (!row.platforms().isEmpty()) rows.putIfAbsent(row.name() + "@" + row.version(), row.platforms());
        }
        this.replacedRows = rows;
        Map<String, List<String>> gaps = new HashMap<>();
        for (Lockfile.Unpublished gap : lock.unpublished()) gaps.put(gap.name() + "@" + gap.version(), gap.platforms());
        this.heldGaps = gaps;
    }

    /** See {@link LockOrchestrator#withAskedSince}. */
    void askedSince(Instant begun) {
        this.askedSince = begun;
    }

    private Lockfile.@Nullable Artifact heldRow(Resolution.ResolvedModule mod, Coordinate coord, RepoGroup group) {
        Lockfile.Artifact row = held.get(mod.module() + "@" + mod.version());
        if (row == null) return null;
        // A redeploy moves a snapshot's bytes under its version: online its digest is read again.
        if (Versions.isNonUniqueSnapshot(mod.version())
                && !SessionContext.current().config().offlineOr(false)) return null;
        for (MavenRepo repo : group.repositoriesFor(coord)) {
            if (sourceOf(group, repo).equals(row.source())) return row;
        }
        return null;
    }

    /** Rows in declaration order: Maven rows first, then the file dependencies. */
    Lockfile assemble(JkBuild project, ScopeSolves.Solved solved, List<Dependency> fileDeps, LockProgress progress)
            throws IOException, InterruptedException {
        // The rule the classpath reader applies to the rows, here applied to the solve.
        List<String> injected = TestEngines.injectedKeys(
                project,
                TestEngines.declaredTestKeys(project),
                TestEngines.declaredClasspathKeys(project),
                Set::of,
                keys -> reachableFrom(keys, solved.main(), solved.test()));
        Map<String, EnumSet<Scope>> mainTags = ScopeTags.ofMain(project, solved.main(), solved.mainEdges());
        Map<String, EnumSet<Scope>> testTags = tagScopes(project, solved.test(), LockRoots.TEST_SCOPES, injected);
        Map<String, EnumSet<Scope>> processorTags =
                tagScopes(project, solved.processor(), LockRoots.PROCESSOR_SCOPES, List.of());

        MavenRepo first = repos.repos().getFirst();
        String fallbackSource = first.name() + "+" + first.baseUrl();

        List<Lockfile.Artifact> packages = new ArrayList<>();
        // module@version → mutable tag set while merging graphs
        Map<String, EnumSet<Scope>> tagsByKey = new LinkedHashMap<>();
        Map<String, Resolution.ResolvedModule> modByKey = new LinkedHashMap<>();

        mergeGraph(solved.main(), mainTags, Scope.MAIN, tagsByKey, modByKey);
        mergeGraph(solved.test(), testTags, Scope.TEST, tagsByKey, modByKey);
        mergeGraph(solved.processor(), processorTags, Scope.PROCESSOR, tagsByKey, modByKey);
        withEdgesOfTests(solved.test(), tagsByKey, modByKey);
        withConditionalEdges(solved.joined(), modByKey);
        // A member's coordinate is the member on the main and test classpaths, and no row; on the
        // processor path it is the published artifact the processor graph resolved (Error Prone's
        // Guava in Guava's own build), a row of that path alone.
        Map<String, Resolution.ResolvedModule> processorModules = new LinkedHashMap<>();
        for (Resolution.ResolvedModule mod : solved.processor().modules().values()) {
            processorModules.put(mod.module() + "@" + mod.version(), mod);
        }
        for (var it = modByKey.entrySet().iterator(); it.hasNext(); ) {
            var e = it.next();
            if (!builtByWorkspace(e.getKey())) continue;
            Resolution.ResolvedModule published = processorModules.get(e.getKey());
            if (published == null) {
                it.remove();
            } else {
                e.setValue(published);
                tagsByKey.put(e.getKey(), EnumSet.of(Scope.PROCESSOR));
            }
        }

        Map<String, Resolution.ResolvedModule> processorsOwn = processorsOwn(processorModules, modByKey);
        Map<String, EnumSet<Scope>> processorsOwnTags = new HashMap<>();
        processorsOwn.forEach((key, mod) -> {
            processorsOwnTags.put(key, processorTags.getOrDefault(mod.module(), EnumSet.of(Scope.PROCESSOR)));
            Objects.requireNonNull(tagsByKey.get(key)).removeAll(LockView.PROCESSOR);
        });

        Set<String> declared = new HashSet<>();
        for (Scope scope : LockRoots.SCOPES) {
            for (Dependency d : project.dependencies().of(scope)) declared.add(d.packageKey());
        }
        declaredKeys = declared;
        ArtifactMaterializer materializer =
                new ArtifactMaterializer((mod, tags, abort) -> toArtifact(mod, tags, fallbackSource, abort), progress);
        Map<String, List<String>> addedByKey = solved.addedBy();
        for (Lockfile.Artifact row : materializer.materialize(new ArrayList<>(modByKey.entrySet()), tagsByKey)) {
            if (missing.containsKey(row.name() + "@" + row.version())) continue;
            List<String> addedBy = addedByKey.get(row.name());
            packages.add(addedBy == null ? row : row.withAddedBy(addedBy));
        }
        for (Lockfile.Artifact row :
                materializer.materialize(new ArrayList<>(processorsOwn.entrySet()), processorsOwnTags)) {
            if (!missing.containsKey(row.name() + "@" + row.version())) packages.add(row);
        }
        List<Lockfile.Unpublished> gaps = gaps(modByKey, progress);
        Map<String, List<String>> platformsByName = new HashMap<>();
        for (Lockfile.Artifact row : packages) {
            if (!row.platforms().isEmpty()) platformsByName.put(row.name(), row.platforms());
        }
        if (!missing.isEmpty() || !platformsByName.isEmpty()) {
            // An edge goes with the row it leads to. A platform's row keeps no edge onto another
            // platform's (the POM its classified jars share names every platform's): no build takes both.
            packages.replaceAll(row -> {
                List<String> kept = new ArrayList<>(row.deps().size());
                for (String dep : row.deps()) {
                    if (missing.containsKey(dep)) continue;
                    int at = dep.lastIndexOf('@');
                    List<String> theirs = platformsByName.get(at < 0 ? dep : dep.substring(0, at));
                    if (theirs != null
                            && !row.platforms().isEmpty()
                            && theirs.stream().noneMatch(row.platforms()::contains)) {
                        continue;
                    }
                    kept.add(dep);
                }
                return kept.size() == row.deps().size() ? row : row.withDeps(kept);
            });
        }

        for (Dependency dep : fileDeps) {
            String version = dep.version() instanceof VersionSelector.Exact ex
                    ? ex.version()
                    : dep.version().raw();
            progress.materialized(dep.module(), version);
            EnumSet<Scope> tags = EnumSet.noneOf(Scope.class);
            for (Scope scope : LockRoots.SCOPES) {
                for (Dependency d : project.dependencies().of(scope)) {
                    if (d.isFile() && d.module().equals(dep.module())) tags.add(scope);
                }
            }
            if (tags.isEmpty()) tags.add(Scope.MAIN);
            packages.add(new Lockfile.Artifact(
                    dep.module(),
                    version,
                    RepoArtifactResolver.JK_LOCAL,
                    "sha256:" + dep.sha256(),
                    null,
                    new ArrayList<>(tags),
                    List.of(),
                    null));
        }
        return new Lockfile(packages).withPlatforms(covered, gaps);
    }

    /**
     * What a build on some covered platform needs and no repository publishes, which the lock records
     * for {@code FrozenCoverage} to refuse. This host's own is a warning now, and so is another's that
     * the replaced lock had a row for. One that could not be asked for offline stays one where the
     * replaced lock says so for every platform that needs it, with a warning; any other, and this
     * host's own, fails, naming it.
     */
    private List<Lockfile.Unpublished> gaps(Map<String, Resolution.ResolvedModule> modules, LockProgress progress)
            throws IOException {
        Map<String, Lockfile.Unpublished> gaps = new PlatformGaps(
                        modules, declaredKeys, pkg -> declaredKeys.contains(pkg) ? null : platformsOf.apply(pkg))
                .on(covered, missing.keySet());
        Platform host = Platform.host();
        String here = host == null ? null : host.word();
        Map<String, Set<String>> notAsked = new TreeMap<>();
        Map<String, Set<String>> gone = new TreeMap<>();
        List<String> lackedHere = new ArrayList<>();
        for (var e : gaps.entrySet()) {
            Lockfile.Unpublished gap = e.getValue();
            Missing of = missing.get(e.getKey());
            boolean ours = here != null && gap.platforms().contains(here);
            String what = PackageId.parse(gap.name()).ga() + " " + gap.version();
            if (of != null && of.unasked() != null) {
                if (ours || !heldGaps.getOrDefault(e.getKey(), List.of()).containsAll(gap.platforms()))
                    throw of.unasked();
                notAsked.computeIfAbsent(what, k -> new TreeSet<>()).addAll(gap.platforms());
                continue;
            }
            List<String> had = replacedRows.getOrDefault(e.getKey(), List.of());
            for (String platform : gap.platforms()) {
                if (had.contains(platform) && !platform.equals(here))
                    gone.computeIfAbsent(what, k -> new TreeSet<>()).add(platform);
            }
            if (ours) {
                lackedHere.add(LockOrchestrator.NO_ROW + what + " (" + classifier(gap) + ") for " + here
                        + ", this machine's platform: no repository publishes it, so a build here fails; where nothing"
                        + " needs it, leave it out on every platform with `exclude = [\""
                        + PackageId.parse(gap.name()).ga() + "\"]` on the dependency that brings it");
            }
        }
        notAsked.forEach((what, platforms) -> progress.warning(LockOrchestrator.NO_ROW + what + " for "
                + String.join(", ", platforms)
                + ": no repository published it when the lock before this one was written, and this run is offline; an"
                + " online `jk lock` asks again"));
        gone.forEach((what, platforms) -> progress.warning(LockOrchestrator.NO_ROW + what + " for "
                + String.join(", ", platforms)
                + ": the lock before this one held it, and no repository publishes it now; a build there fails until"
                + " one does and `jk lock` runs again"));
        lackedHere.forEach(progress::warning);
        return List.copyOf(gaps.values());
    }

    private static String classifier(Lockfile.Unpublished gap) {
        return PackageId.parse(gap.name()).classifier();
    }

    /**
     * A row's {@code source}: {@code <name>+<url>} for a repository, and the bare {@link
     * RepositorySpec#LOCAL_INSTALL} for one of this machine's installs, whose directory is this
     * machine's and is read where each machine keeps it.
     */
    static String sourceOf(RepoGroup group, MavenRepo repo) {
        return group.isLocalInstall(repo) ? RepositorySpec.LOCAL_INSTALL : repo.name() + "+" + repo.baseUrl();
    }

    /**
     * Fold a graph's modules into the multi-row lock map. Same module@version accumulates scopes;
     * a different version of the same module becomes a separate row with only this graph's scopes.
     */
    private static void mergeGraph(
            Resolution resolution,
            Map<String, EnumSet<Scope>> graphTags,
            Scope defaultScope,
            Map<String, EnumSet<Scope>> tagsByKey,
            Map<String, Resolution.ResolvedModule> modByKey) {
        for (Resolution.ResolvedModule mod : resolution.modules().values()) {
            EnumSet<Scope> tags = graphTags.getOrDefault(mod.module(), EnumSet.of(defaultScope));
            if (tags.isEmpty()) tags = EnumSet.of(defaultScope);
            String key = mod.module() + "@" + mod.version();
            EnumSet<Scope> existing = tagsByKey.get(key);
            if (existing != null) {
                existing.addAll(tags);
            } else {
                tagsByKey.put(key, EnumSet.copyOf(tags));
                modByKey.put(key, mod);
            }
        }
    }

    /**
     * The modules of {@code processors} that need a row beside the one main or the tests have at their
     * version: that one has no edge onto a package the processors' does, since an exclusion of main's
     * took it. The processor path is a class path of its own, which no other table excludes from; and
     * an edge added to main's row would ship what main has by another path as provided.
     */
    private static Map<String, Resolution.ResolvedModule> processorsOwn(
            Map<String, Resolution.ResolvedModule> processors, Map<String, Resolution.ResolvedModule> rows) {
        Map<String, Resolution.ResolvedModule> out = new LinkedHashMap<>();
        processors.forEach((key, mod) -> {
            Resolution.ResolvedModule row = rows.get(key);
            if (row != null && !packages(row).containsAll(packages(mod))) out.put(key, mod);
        });
        return out;
    }

    private static Set<String> packages(Resolution.ResolvedModule mod) {
        return mod.deps().stream().map(LockView::module).collect(Collectors.toSet());
    }

    /**
     * Each row main's exclusions pruned with the edges the test graph keeps, where the tests'
     * own table declares the package, or one that leads to it. A row holds the first graph's module at its version;
     * what is added is test's alone, so only a walk that has it follows the edge. What another
     * path has in main's graph gets none: the tests have it by that path, and main's walk, which has
     * it too, would ship what is provided.
     */
    private static void withEdgesOfTests(
            Resolution tests, Map<String, EnumSet<Scope>> tagsByKey, Map<String, Resolution.ResolvedModule> modByKey) {
        for (Resolution.ResolvedModule mod : tests.modules().values()) {
            String key = mod.module() + "@" + mod.version();
            Resolution.ResolvedModule row = modByKey.get(key);
            if (row == null || row.excluded().isEmpty() || row.deps().containsAll(mod.deps())) continue;
            Set<String> pruned = MemberPartitions.prunedOf(row.excluded());
            List<String> deps = new ArrayList<>(row.deps());
            for (String dep : mod.deps()) {
                String pkg = dep.substring(0, dep.lastIndexOf('@'));
                boolean testsAlone = EnumSet.of(Scope.TEST).equals(tagsByKey.get(dep));
                if (testsAlone
                        && !deps.contains(dep)
                        && pruned.contains(PackageId.parse(pkg).ga())) deps.add(dep);
            }
            modByKey.put(key, row.withDeps(deps));
        }
    }

    /**
     * Each declaring row with an edge onto the conditional dependency it brought in. A row holds the
     * first graph's module at its version, so a test-graph join whose declarer is main's row is added
     * here: the joined row is test's alone, so only a test classpath walk follows the edge.
     */
    private static void withConditionalEdges(
            List<ScopeSolves.Joined> joined, Map<String, Resolution.ResolvedModule> modByKey) {
        for (ScopeSolves.Joined j : joined) {
            Resolution.ResolvedModule declarer = modByKey.get(j.declarer());
            if (declarer == null || declarer.deps().contains(j.dependency())) continue;
            List<String> deps = new ArrayList<>(declarer.deps());
            deps.add(j.dependency());
            modByKey.put(j.declarer(), declarer.withDeps(deps));
        }
    }

    private Map<String, EnumSet<Scope>> tagScopes(
            JkBuild project, Resolution resolution, List<Scope> scopes, List<String> injected) {
        Map<String, EnumSet<Scope>> tagsByModule = new HashMap<>();
        if (resolution.modules().isEmpty()) return tagsByModule;
        for (Scope scope : scopes) {
            Set<String> rootModules = new HashSet<>();
            for (Dependency d : project.dependencies().of(scope)) {
                // packageKey: kind=tests → g:a:jar:tests; else g:a:jar:
                rootModules.add(d.packageKey());
            }
            if (scope == Scope.TEST) rootModules.addAll(injected);
            if (rootModules.isEmpty()) continue;
            for (String module : reachableFrom(rootModules, resolution)) {
                tagsByModule
                        .computeIfAbsent(module, k -> EnumSet.noneOf(Scope.class))
                        .add(scope);
            }
        }
        return tagsByModule;
    }

    private boolean builtByWorkspace(String pkg) {
        try {
            return workspaceModules.contains(PackageId.parse(pkg).ga());
        } catch (RuntimeException e) {
            return false;
        }
    }

    private Lockfile.Artifact toArtifact(
            Resolution.ResolvedModule mod, EnumSet<Scope> tags, String fallbackSource, BooleanSupplier abort)
            throws IOException, InterruptedException {
        Coordinate coord = mod.coordinate();
        boolean kmpAlias = kmp.selectionFor(mod.module(), mod.version()).isPresent();

        String artifactFile = null;
        String source = fallbackSource;
        String checksum = null;
        RepoGroup group = reposFor.apply(mod.module());
        EffectivePomBuilder pomBuilder = pomBuilderFor.apply(mod.module());
        // A coordinate of type pom or a relocation stub has no artifact to ask for: its POM, read
        // by the solve, already says so. A packaging=pom POM says less than it seems — an assembly
        // publishes one beside its jar, and a type-less dependency means the jar to Maven whatever
        // the packaging — so the jar is asked for from the repository that served the POM, and a
        // miss leaves the file-less row a BOM or aggregator is.
        boolean pomOnly = !kmpAlias && isPomOnlyPackage(coord, pomBuilder);
        boolean pomPackaged = !kmpAlias && !pomOnly && pomPackaged(coord, pomBuilder);
        List<String> platforms = declaredKeys.contains(mod.module()) ? null : platformsOf.apply(mod.module());
        if (platforms != null && !kmpAlias && !pomOnly) {
            return platformRow(mod, coord, tags, platforms, group, abort);
        }
        RepoGroup.RepoFetched hit = null;
        if (!kmpAlias && !pomOnly) hit = group.tryFetchArtifact(coord, abort).orElse(null);
        Lockfile.Artifact kept = hit == null && pomPackaged ? heldRow(mod, coord, group) : null;
        // The jar a Gradle build publishes under a classifier and no other (Spring Boot's plain one
        // beside a boot jar) is in its module file alone.
        String jar = hit == null && kept == null && !kmpAlias && !pomOnly ? jarOfModuleFile(mod, coord) : null;
        if (jar != null) {
            Coordinate named = new Coordinate(coord.group(), coord.artifact(), coord.version(), jar, "jar");
            hit = group.tryFetchArtifact(named, abort).orElse(null);
            if (hit != null) {
                coord = named;
                artifactFile = named.artifact() + "-" + named.version() + "-" + jar + ".jar";
            }
        }
        if (hit == null && pomPackaged) pomOnly = true;
        if (hit == null
                && !kmpAlias
                && !pomOnly
                && (coord.type() == null || "jar".equals(coord.type()))
                && (coord.classifier() == null || coord.classifier().isEmpty())) {
            // Jar miss for a bare-GA dep whose POM packaging is aar: probe packaging
            // only on miss — the warm path stays probe-free — and name the .aar as the row's file.
            // The row keeps the package's key, which is what the edges onto it name.
            if (packagedAsAar(coord, pomBuilder)) {
                coord = new Coordinate(coord.group(), coord.artifact(), coord.version(), null, "aar");
                artifactFile = coord.artifact() + "-" + coord.version() + ".aar";
                hit = group.tryFetchArtifact(coord, abort).orElse(null);
            }
        }
        if (hit != null) {
            source = sourceOf(group, hit.repo());
            checksum = "sha256:" + hit.fetched().sha256();
            String build = buildFile(hit.repo(), mod, coord, checksum);
            if (build != null) artifactFile = build;
        } else if (kept != null) {
            source = kept.source();
            checksum = kept.checksum();
            if (kept.path() != null) artifactFile = kept.path();
        } else if (!kmpAlias && !pomOnly) {
            // a resolved package whose artifact 404s must not land as a checksum-less
            // lock row that ClasspathResolver silently drops. KMP aliases and packaging=pom
            // (BOMs / aggregators) legitimately have no file; everything else fails the lock.
            throw unfetchableArtifact(coord, fallbackSource);
        } else {
            // No file of its own: the row stands for its POM — or, for a KMP root, its Gradle
            // module file — at the repository that served it. That repository answered for the
            // coordinate; the group's first entry may have served nothing at all. The file is
            // named on the row so a reader can tell a row without a file by design from one whose
            // jar nobody fetched.
            MavenRepo holder = group.pomRepository(coord).orElse(null);
            if (holder != null) source = sourceOf(group, holder);
            if (coord.type() == null || !"pom".equalsIgnoreCase(coord.type())) {
                artifactFile = coord.artifact() + "-" + coord.version() + (kmpAlias ? ".module" : ".pom");
            }
        }

        if (tags.isEmpty()) tags = EnumSet.of(Scope.MAIN);

        String ga = PackageId.isMavenPackageKey(mod.module())
                ? PackageId.parse(mod.module()).ga()
                : mod.module();
        String pinnedBy = constraints.pinnedBy(ga, mod.version());
        // Record activated cross-package features on the library row when present.
        List<String> feat = activatedFeatures.get(ga);
        if (feat == null) feat = activatedFeatures.get(mod.module());
        if (feat != null && !feat.isEmpty() && pinnedBy == null) {
            pinnedBy = "features:" + String.join(",", feat);
        }

        return new Lockfile.Artifact(
                        mod.module(), // full package key (g:a:type:classifier)
                        mod.version(),
                        source,
                        checksum,
                        artifactFile,
                        new ArrayList<>(tags),
                        mod.deps(),
                        pinnedBy,
                        mod.excluded())
                .withLicenses(licensesOf(coord, pomBuilder));
    }

    /**
     * The classifier of the jar that the module file of {@code coord} gives a class path, for a module
     * whose default jar is nowhere; null when it gives none. A row has one file: the others of a
     * variant with several are said to be left out.
     */
    private @Nullable String jarOfModuleFile(Resolution.ResolvedModule mod, Coordinate coord)
            throws IOException, InterruptedException {
        if (coord.type() != null && !"jar".equals(coord.type())
                || coord.classifier() != null && !coord.classifier().isEmpty()) {
            return null;
        }
        String head = coord.artifact() + "-" + coord.version() + "-";
        List<String> classifiers = new ArrayList<>();
        for (String file : kmp.jarsOf(mod.module(), mod.version())) {
            if (file.startsWith(head)) classifiers.add(file.substring(head.length(), file.length() - ".jar".length()));
        }
        if (classifiers.isEmpty()) return null;
        if (classifiers.size() > 1) {
            RunNotices.warnOnce(
                    "gradle-module-jars:" + coord.toGav(),
                    () -> "jk: warning: " + coord.toGav() + ": its Gradle metadata names " + classifiers.size()
                            + " jars, and only the first is locked; declare the others with classifier = \""
                            + String.join("\", \"", classifiers.subList(1, classifiers.size())) + "\"");
        }
        return classifiers.getFirst();
    }

    /** Whether {@code coord}'s POM says {@code aar}; false when there is none or it does not read as one. */
    private static boolean packagedAsAar(Coordinate coord, EffectivePomBuilder pomBuilder)
            throws IOException, InterruptedException {
        try {
            return "aar".equals(pomBuilder.build(coord).packaging());
        } catch (MavenRepo.ArtifactNotFoundException | PomParseException e) {
            Log.debug("no POM names the packaging of " + coord, e);
            return false;
        }
    }

    /**
     * The row of a package only {@code platforms} take. This host's build takes it: its artifact is
     * downloaded, as every row's is. Another platform's: the digest the replaced lock holds ({@link
     * #held}), else the one its repository publishes beside it ({@code .sha256}) when there is one,
     * else the artifact is downloaded to digest it. One no repository publishes, or none could be
     * asked for, is noted and left out ({@link #gaps}).
     */
    private Lockfile.Artifact platformRow(
            Resolution.ResolvedModule mod,
            Coordinate coord,
            EnumSet<Scope> tags,
            List<String> platforms,
            RepoGroup group,
            BooleanSupplier abort)
            throws IOException, InterruptedException {
        String source;
        @Nullable String checksum;
        @Nullable String file = null;
        Platform host = Platform.host();
        boolean ours = host != null && platforms.contains(host.word());
        Lockfile.Artifact kept = ours ? null : heldRow(mod, coord, group);
        if (kept == null) group.forgetMiss(coord, askedSince);
        Optional<RepoGroup.RepoPublished> published =
                ours || kept != null ? Optional.empty() : group.tryPublishedSha256(coord);
        if (kept != null) {
            source = kept.source();
            checksum = kept.checksum();
            file = kept.path();
        } else if (published.isPresent()) {
            source = sourceOf(group, published.get().repo());
            checksum = "sha256:" + published.get().sha256();
            file = buildFile(published.get().repo(), mod, coord, checksum);
        } else {
            RepoGroup.RepoFetched hit = null;
            IOException unasked = null;
            try {
                hit = group.tryFetchArtifact(coord, abort).orElse(null);
            } catch (IOException e) {
                if (!(e.getCause() instanceof MavenRepo.NotAskedException)) throw e;
                unasked = e;
            }
            if (hit == null) {
                missing.put(mod.module() + "@" + mod.version(), new Missing(unasked));
                return new Lockfile.Artifact(mod.module(), mod.version(), "", null, null, List.of());
            }
            source = sourceOf(group, hit.repo());
            checksum = "sha256:" + hit.fetched().sha256();
            file = buildFile(hit.repo(), mod, coord, checksum);
        }
        if (tags.isEmpty()) tags = EnumSet.of(Scope.MAIN);
        return new Lockfile.Artifact(
                        mod.module(),
                        mod.version(),
                        source,
                        checksum,
                        file,
                        new ArrayList<>(tags),
                        mod.deps(),
                        constraints.pinnedBy(coord.group() + ":" + coord.artifact(), mod.version()),
                        mod.excluded())
                .withLicenses(licensesOf(coord, pomBuilderFor.apply(mod.module())))
                .withPlatforms(platforms);
    }

    /**
     * The file a snapshot's row pins when its repository keeps each build under a name of its own
     * ({@link MavenRepo#buildFile}): the next deploy leaves that file and its bytes as they are, so
     * another machine still fetches what this lock pins. Offline, the held row's of the same bytes.
     */
    private @Nullable String buildFile(MavenRepo repo, Resolution.ResolvedModule mod, Coordinate coord, String checksum)
            throws InterruptedException {
        if (!Versions.isNonUniqueSnapshot(mod.version())) return null;
        if (!SessionContext.current().config().offlineOr(false))
            return repo.buildFile(coord).orElse(null);
        Lockfile.Artifact row = held.get(mod.module() + "@" + mod.version());
        return row != null && checksum.equals(row.checksum()) ? row.path() : null;
    }

    /** The licences {@code coord}'s effective POM declares, as SPDX ids where they map; null when it cannot be read. */
    private static @Nullable List<String> licensesOf(Coordinate coord, EffectivePomBuilder pomBuilder)
            throws InterruptedException {
        try {
            return SpdxLicenses.of(pomBuilder.build(coord).licenses());
        } catch (IOException | RuntimeException e) {
            Log.debug("licensesOf: no POM / unparseable, licences not recorded", e);
            return null;
        }
    }

    /**
     * True when this package publishes no primary artifact by its own account: coordinate type
     * {@code pom}, or a relocation stub, whose POM points at the target and stands beside no jar
     * of its own.
     */
    private static boolean isPomOnlyPackage(Coordinate coord, EffectivePomBuilder pomBuilder)
            throws IOException, InterruptedException {
        if (coord.type() != null && "pom".equalsIgnoreCase(coord.type())) {
            return true;
        }
        try {
            Pom.Relocation moved = pomBuilder.build(coord).relocation();
            return moved != null && moved.redirects(coord);
        } catch (MavenRepo.ArtifactNotFoundException | PomParseException e) {
            Log.debug("isPomOnlyPackage: no POM / unparseable, the jar is asked for", e);
            return false;
        }
    }

    /** True when the POM of {@code coord} declares {@code packaging=pom}: a BOM, an aggregator, or an assembly beside its jar. */
    private static boolean pomPackaged(Coordinate coord, EffectivePomBuilder pomBuilder)
            throws IOException, InterruptedException {
        try {
            return "pom".equalsIgnoreCase(pomBuilder.build(coord).packaging());
        } catch (MavenRepo.ArtifactNotFoundException | PomParseException e) {
            Log.debug("pomPackaged: no POM / unparseable", e);
            return false;
        }
    }

    /**
     * Fail lock when a package resolved to a version but no repo served its artifact.
     * Names the coordinate, the Maven layout path tried, and the repositories consulted.
     */
    private IllegalStateException unfetchableArtifact(Coordinate coord, String fallbackSource) {
        String rel = MavenLayout.artifactPath(coord);
        StringBuilder reposTried = new StringBuilder();
        for (MavenRepo r : repos.repos()) {
            if (reposTried.length() > 0) reposTried.append(", ");
            String base = r.baseUrl().toString();
            if (!base.endsWith("/")) base = base + "/";
            reposTried.append(r.name()).append('+').append(base).append(rel);
        }
        if (reposTried.length() == 0) {
            reposTried.append(fallbackSource).append('/').append(rel);
        }
        String display = coord.group() + ":" + coord.artifact() + ":" + coord.version();
        if (coord.type() != null && !coord.type().isBlank() && !"jar".equals(coord.type())) {
            display = display + " type=" + coord.type();
        }
        if (coord.classifier() != null && !coord.classifier().isEmpty()) {
            display = display + " classifier=" + coord.classifier();
        }
        return new IllegalStateException("artifact " + display + " not found at " + rel + " (tried: " + reposTried
                + "); its POM exists, so check the coordinate and repositories");
    }

    /** The package keys {@code first} or {@code second} reaches from {@code roots}, each walked on its own. */
    static Set<String> reachableFrom(Set<String> roots, Resolution first, Resolution second) {
        Set<String> reached = reachableFrom(roots, first);
        reached.addAll(reachableFrom(roots, second));
        return reached;
    }

    /** BFS through the resolved graph starting from {@code roots}. */
    static Set<String> reachableFrom(Set<String> roots, Resolution resolution) {
        Set<String> visited = new HashSet<>();
        Deque<String> queue = new ArrayDeque<>(roots);
        while (!queue.isEmpty()) {
            String module = queue.poll();
            if (!visited.add(module)) continue;
            Resolution.ResolvedModule resolved = resolution.modules().get(module);
            if (resolved == null) continue;
            for (String depRef : resolved.deps()) {
                int at = depRef.indexOf('@');
                queue.add(at > 0 ? depRef.substring(0, at) : depRef);
            }
        }
        return visited;
    }
}
