// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.EffectivePom;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.KmpRedirects;
import cc.jumpkick.resolver.PlatformConstraints;
import cc.jumpkick.resolver.PubGrubResolver;
import cc.jumpkick.resolver.Resolution;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import cc.jumpkick.task.TransferBoard;
import cc.jumpkick.util.FileLocks;
import cc.jumpkick.util.ToolUse;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileAlreadyExistsException;
import java.nio.file.FileSystemException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * A transitive step-dependency's runtime closure as a directory of jars under the CAS
 * ({@code tools/plugin-tools/<key>}), handed to a step for {@code -cp <dir>/*}.
 *
 * <p>{@code jk lock} resolves the closure from the tool's POMs the way it resolves a module's —
 * PubGrub, under BOM pins when {@code managed-by} or {@code with} is set, a Kotlin-multiplatform
 * root redirected to its JVM target so the classpath carries classes and not a metadata jar — and
 * pins it as a closure row naming every jar, each jar a {@code tool} row of its own. A build
 * resolves nothing: it fetches the jars the closure row names, each against its digest, into a
 * staging directory that is published atomically, so a closure is whole or absent. A closure that
 * fails to materialize names the tool, the directory and the cause.
 *
 * <p>The directory's key is the pinned jars and their digests, and the directory carries a {@value
 * #LISTING} listing its jars: one that lost a jar is materialized again in place.
 */
final class ToolClosures {

    /** Every jar of the closure, one file name per line, written last into the staging directory. */
    static final String LISTING = ".closure";

    private ToolClosures() {}

    /** A closure as {@code jk lock} resolves it: its roots and BOM as resolved, and every jar. */
    record Resolved(
            Coordinate root,
            List<Coordinate> with,
            @Nullable String managedBy,
            List<ClosureJar> jars) {}

    /**
     * {@code dep}'s closure resolved from its POMs: what {@code jk lock} pins.
     *
     * <p><b>A floating tool lands on a release whose whole closure is served.</b> Its floating
     * root, {@code with} and {@code managed-by} coordinates take the newest release a repository
     * serves the POM of. A POM served is not the closure served: Maven Central may answer the
     * root's POM and refuse this network before the rest, while its mirror lacks the release. So
     * the closure of a floating tool is checked whole — its solve, and every jar it names, fetched
     * now as the lock would fetch it next — and when some file of it no repository serves, the
     * release its floating coordinates landed on is passed over by all of them and the closure is
     * solved again on the one before: coordinates that float on one version property fall back
     * together, never to a mix. At most {@value #MAX_FALLBACKS} times. {@code unserved} is told
     * once, per family, what was passed over. A closure with no floating coordinate is solved once,
     * as written, and fetches nothing here.
     *
     * <p>A jar whose classifier names the platform is resolved for each of {@code platforms}.
     */
    static Resolved resolve(
            PluginContributions.StepDep dep, List<Platform> platforms, RepoGroup repos, Consumer<String> unserved)
            throws IOException, InterruptedException {
        Set<String> passedOver = new LinkedHashSet<>();
        String lastMissing = null;
        for (int attempt = 0; ; attempt++) {
            List<PluginBuild.Floated> floated = new ArrayList<>();
            Roots roots;
            try {
                roots = roots(dep, repos, passedOver, floated::add);
            } catch (IllegalStateException none) {
                if (lastMissing == null) throw none;
                throw new IOException(noneServed(dep, lastMissing) + " (" + none.getMessage() + ")", none);
            }
            String missing;
            Resolved resolved = null;
            try {
                resolved = closure(roots, platforms, repos);
                missing = floated.isEmpty() ? null : firstUnserved(resolved.jars(), repos);
            } catch (UnsatisfiableException e) {
                missing = floated.isEmpty() ? null : e.unavailable().orElse(null);
                if (missing == null) throw e;
            }
            if (missing == null) {
                for (String line : familyNotes(floated)) unserved.accept(line);
                return Objects.requireNonNull(resolved, "resolved");
            }
            Set<String> landed = new LinkedHashSet<>();
            for (PluginBuild.Floated f : floated) landed.add(f.version());
            if (attempt == MAX_FALLBACKS || !passedOver.addAll(landed)) throw new IOException(noneServed(dep, missing));
            lastMissing = missing;
            Log.info("tool " + dep.coordinateSpec() + " at " + String.join(", ", landed) + ": no repository serves "
                    + missing + " of its closure; trying the release before it");
        }
    }

    private static String noneServed(PluginContributions.StepDep dep, String missing) {
        return "tool " + dep.coordinateSpec() + ": no release it admits has its whole closure served; no repository"
                + " serves " + missing;
    }

    /** How many releases a floating tool's closure falls back over before the lock fails. */
    static final int MAX_FALLBACKS = 3;

    /** A closure's roots as its floating coordinates settled: the root and {@code with}s, and the BOM. */
    private record Roots(List<Coordinate> roots, @Nullable String managedBy) {}

    private static Roots roots(
            PluginContributions.StepDep dep,
            RepoGroup repos,
            Set<String> passedOver,
            Consumer<PluginBuild.Floated> floated)
            throws IOException, InterruptedException {
        // Resolve floating ${config.version} segments first so the closure tracks the concrete line.
        List<Coordinate> roots = new ArrayList<>();
        roots.add(PluginBuild.resolveCoordinate(repos, dep.coordinateSpec(), passedOver, floated));
        for (String w : dep.with()) {
            roots.add(PluginBuild.resolveCoordinate(repos, w, passedOver, floated));
        }
        String managedByResolved = null;
        if (dep.managedBySpec() != null) {
            Coordinate bom = PluginBuild.resolveCoordinate(repos, dep.managedBySpec(), passedOver, floated);
            managedByResolved = bom.group() + ":" + bom.artifact() + ":" + bom.version();
        }
        return new Roots(roots, managedByResolved);
    }

    /**
     * The jars {@code root} runs on, from its POMs, as a tool's closure is resolved (the root among
     * them): what a third-party plugin pinned by coordinate forks with.
     */
    static List<ClosureJar> runtimeJars(Coordinate root, List<Platform> platforms, RepoGroup repos)
            throws IOException, InterruptedException {
        return closure(new Roots(List.of(root), null), platforms, repos).jars();
    }

    private static Resolved closure(Roots roots, List<Platform> platforms, RepoGroup repos)
            throws IOException, InterruptedException {
        List<Coordinate> list = roots.roots();
        // A tool runs in a worker on the engine's own JDK.
        KmpRedirects kmp =
                new KmpRedirects(repos, "standard-jvm", Runtime.version().feature());
        PubGrubResolver resolver = resolver(roots.managedBy(), repos, kmp).withLockPlatforms(platforms);
        Resolution resolution = resolver.resolve(declared(list));
        return new Resolved(
                list.getFirst(),
                list.subList(1, list.size()),
                roots.managedBy(),
                jars(list, resolution, kmp, resolver::platformsOf));
    }

    /**
     * The first of {@code jars} this host loads that no repository serves, or null when every one is
     * served: each fetched at once, as the lock's digest pass fetches it next (from the store, then).
     * Another platform's jar that is not published is that platform's gap.
     */
    private static @Nullable String firstUnserved(List<ClosureJar> closure, RepoGroup repos)
            throws IOException, InterruptedException {
        Platform host = Platform.host();
        List<Coordinate> jars =
                closure.stream().filter(j -> j.on(host)).map(ClosureJar::jar).toList();
        List<ArtifactFanOut.Fetch<Boolean>> fetches = new ArrayList<>(jars.size());
        for (Coordinate jar : jars)
            fetches.add(() -> repos.tryFetchArtifact(jar).isPresent());
        List<Boolean> served = ArtifactFanOut.concurrently(fetches);
        for (int i = 0; i < jars.size(); i++) {
            if (!served.get(i)) return jars.get(i).toString();
        }
        return null;
    }

    /**
     * One line per family of floating coordinates that passed something over: those that wrote one
     * selector and settled alike are said together.
     */
    private static List<String> familyNotes(List<PluginBuild.Floated> floated) {
        Map<List<Object>, List<String>> families = new LinkedHashMap<>();
        Map<List<Object>, PluginBuild.Floated> first = new LinkedHashMap<>();
        for (PluginBuild.Floated f : floated) {
            if (f.served().unserved().isEmpty()) continue;
            List<Object> key = List.of(f.selector(), f.served());
            families.computeIfAbsent(key, k -> new ArrayList<>()).add(f.module());
            first.putIfAbsent(key, f);
        }
        List<String> out = new ArrayList<>();
        for (var e : families.entrySet()) {
            PluginBuild.Floated f = Objects.requireNonNull(first.get(e.getKey()));
            out.add(f.served().note(e.getValue(), f.selector()));
        }
        return out;
    }

    /**
     * The closure directory for {@code dep}, as the lock's closure row pins it: materialized on first
     * use and served from the CAS after. A tool without a closure row, or a jar without its own row,
     * is lock drift, refused; so is a jar whose bytes are not the pinned ones.
     */
    static Path materialize(PluginContributions.StepDep dep, RepoGroup repos, Cas cas, @Nullable Lockfile lock)
            throws IOException, InterruptedException {
        String rootSpec = Objects.requireNonNull(dep.coordinateSpec(), "coordinate");
        ToolEntry row =
                lock == null ? null : ToolEntry.closureIn(lock.tools(), rootSpec, dep.with(), dep.managedBySpec());
        if (lock == null || row == null) {
            throw new IOException("jk-lock.toml pins no tool closure for " + rootSpec + "; run jk lock");
        }
        Map<Coordinate, String> pinned = pinned(rootSpec, row, lock);
        List<Coordinate> roots = new ArrayList<>();
        roots.add(row.root());
        for (String w : row.with()) roots.add(Coordinate.parse(w));

        Path dir = root(cas).resolve(cacheKey(row.root(), pinned));
        if (complete(dir)) return used(cas, dir);
        Path staging = null;
        try {
            staging = Files.createTempDirectory(Files.createDirectories(dir.getParent()), ".closure-");
            // The closure's jars at once, as a declared set on the run's board: the sync stage and
            // its estimate then see every file still to come, not only the one streaming. One by
            // one, jk's IntelliJ plugin tools took 19 s after the IDE zip with the bar at its top.
            TransferBoard board = SessionContext.current().io().transfers();
            List<ArtifactFanOut.Fetch<Fetched>> fetches = new ArrayList<>(pinned.size());
            for (Coordinate coord : pinned.keySet()) {
                fetches.add(() -> new Fetched(coord, PluginBuild.fetchPinned(repos, coord, lock)));
            }
            for (Fetched f : ArtifactFanOut.all(
                    fetches, f -> board.claimLanding(f.coord().toString()))) {
                alias(staging, f.coord(), f.jar());
            }
            writeListing(staging);
            publish(staging, dir);
        } catch (IOException e) {
            if (staging != null) PathUtil.deleteRecursively(staging);
            throw failure(roots, dir, e);
        }
        return used(cas, dir);
    }

    /**
     * The jars {@link #materialize} would fetch for {@code dep}: its lock row's closure, or none when
     * its directory is already whole.
     */
    static List<Coordinate> missingJars(PluginContributions.StepDep dep, Cas cas, @Nullable Lockfile lock)
            throws IOException {
        String rootSpec = Objects.requireNonNull(dep.coordinateSpec(), "coordinate");
        ToolEntry row =
                lock == null ? null : ToolEntry.closureIn(lock.tools(), rootSpec, dep.with(), dep.managedBySpec());
        if (lock == null || row == null) return List.of();
        Map<Coordinate, String> pinned = pinned(rootSpec, row, lock);
        if (complete(root(cas).resolve(cacheKey(row.root(), pinned)))) return List.of();
        return List.copyOf(pinned.keySet());
    }

    /** The jars of {@code row} this host loads, each to the digest its own row pins. */
    private static Map<Coordinate, String> pinned(String root, ToolEntry row, Lockfile lock) throws IOException {
        Map<Coordinate, String> pinned = new LinkedHashMap<>();
        for (ClosureJar jar : ClosureJar.forHost("tool " + root, row.closureJars(), Platform.host())) {
            pinned.put(jar.jar(), PluginBuild.lockedSha256(jar.jar(), lock));
        }
        return pinned;
    }

    /** One jar of a closure and where its bytes are. */
    private record Fetched(Coordinate coord, Path jar) {}

    /**
     * The family of the store's tools every closure directory lives in — a tool closure's and a
     * lock closure's repository alike.
     */
    static final String FAMILY = "plugin-tools";

    /** Where closure directories live: {@code <store>/tools/plugin-tools}. */
    static Path root(Cas cas) {
        return cas.root().resolve("tools").resolve(FAMILY);
    }

    /** Record a use of the closure directory {@code dir}, which the collector counts down from; answers it. */
    static Path used(Cas cas, Path dir) {
        ToolUse.record(cas.root().resolve("tools"), FAMILY, dir);
        return dir;
    }

    private static List<Dependency> declared(List<Coordinate> roots) {
        List<Dependency> declared = new ArrayList<>();
        for (Coordinate root : roots) {
            declared.add(
                    new Dependency(root.group() + ":" + root.artifact(), VersionSelector.parse("=" + root.version())));
        }
        return declared;
    }

    /** One graph over every root, BOM-aligned when a BOM manages it, KMP roots redirected. */
    private static PubGrubResolver resolver(@Nullable String managedByResolved, RepoGroup repos, KmpRedirects kmp)
            throws IOException, InterruptedException {
        Map<String, String> bomConstraints = Map.of();
        if (managedByResolved != null) {
            bomConstraints = loadBomConstraints(repos, managedByResolved);
        }
        return new PubGrubResolver(repos, bomConstraints, Map.of(), kmp);
    }

    /**
     * Every resolved jar and every root, each GAV once per classifier: a classified jar is a jar of
     * its own beside the plain one. A multiplatform root whose JVM target is in the resolution is
     * left out: its own jar holds Kotlin metadata and no class, and the target supplies the classes.
     * {@code platformsOf} names the platforms of a package only some load, null for any other.
     */
    static List<ClosureJar> jars(
            List<Coordinate> roots,
            Resolution resolution,
            KmpRedirects kmp,
            Function<String, @Nullable List<String>> platformsOf)
            throws IOException, InterruptedException {
        // Dedupe by GAV and classifier so package-id keys of two types don't list one jar twice.
        LinkedHashSet<String> seen = new LinkedHashSet<>();
        List<ClosureJar> out = new ArrayList<>();
        for (var resolved : resolution.modules().values()) {
            Coordinate coord = resolved.coordinate();
            if (!seen.add(jarKey(coord))) continue;
            if (kmp.selectionFor(coord.module(), coord.version()).isPresent()) continue;
            List<String> platforms = platformsOf.apply(resolved.module());
            out.add(new ClosureJar(coord, platforms == null ? List.of() : platforms));
        }
        // Ensure declared roots are present even if the solver key form differed.
        for (Coordinate root : roots) {
            if (!seen.add(jarKey(root))) continue;
            if (kmp.selectionFor(root.module(), root.version()).isPresent()) continue;
            out.add(ClosureJar.everywhere(root));
        }
        return out;
    }

    /** {@code group:artifact:version[:classifier]}: the identity of one jar of the closure. */
    private static String jarKey(Coordinate coord) {
        return coord.classifier() == null ? coord.toGav() : coord.toGav() + ":" + coord.classifier();
    }

    /**
     * Link (or copy) {@code jar} into {@code staging} as {@code <artifact>-<version>[-<classifier>].jar},
     * the name the repository serves it under; a second artifact of that name from another group
     * lands as {@code <group>_<artifact>-<version>[-<classifier>].jar} so neither hides the other.
     * Answers the alias.
     */
    static Path alias(Path staging, Coordinate coord, Path jar) throws IOException {
        String name = coord.artifact() + "-" + coord.version()
                + (coord.classifier() == null ? "" : "-" + coord.classifier()) + ".jar";
        Path alias = staging.resolve(name);
        if (Files.exists(alias)) {
            alias = staging.resolve(coord.group() + "_" + name);
        }
        try {
            Files.createLink(alias, jar);
        } catch (IOException | UnsupportedOperationException e) {
            Files.copy(jar, alias);
        }
        return alias;
    }

    /**
     * {@code staging}, a whole closure, becomes {@code dir}. A whole closure already at {@code dir}
     * — another module materialized the same key meanwhile — is adopted as it stands and the
     * staging discarded, whether it is seen before the move or the move lands on it; a directory
     * there but incomplete — a jar lost, or no listing — is replaced. A whole closure is never
     * deleted: a step may be running on it.
     */
    static void publish(Path staging, Path dir) throws IOException {
        publish(staging, dir, ToolClosures::complete);
    }

    /** {@link #publish(Path, Path)} for a tool's directory of any kind; {@code whole} tells a whole one. */
    static void publish(Path staging, Path dir, Predicate<Path> whole) throws IOException {
        // Under the directory's lock, so the check and the replace are one step: two builders of
        // one directory (two modules, two engines) cannot see it incomplete, and then one of them
        // delete the whole directory the other just published and a step is reading.
        FileLocks.withLock(lockFile(dir), () -> {
            if (whole.test(dir)) {
                PathUtil.deleteRecursively(staging);
                return;
            }
            if (Files.isDirectory(dir)) PathUtil.deleteRecursively(dir);
            try {
                AtomicWrites.publish(staging, dir);
            } catch (IOException e) {
                if (!whole.test(dir)) throw e;
                PathUtil.deleteRecursively(staging);
            }
        });
    }

    /** The lock {@link #publish} holds for {@code dir}: a dot-file beside it, which the collector leaves alone. */
    static Path lockFile(Path dir) {
        return dir.resolveSibling("." + dir.getFileName() + ".lock");
    }

    /**
     * The failure a step reports: the tool whose closure it is, the directory it was bound for,
     * and the cause — spelled out for a filesystem exception, whose own message is only a path.
     */
    static IOException failure(List<Coordinate> roots, Path dir, IOException cause) {
        List<String> gavs = new ArrayList<>();
        for (Coordinate root : roots) gavs.add(root.toGav());
        return new IOException(
                "the runtime closure of " + String.join(", ", gavs) + " did not materialize under " + dir + ": "
                        + describe(cause),
                cause);
    }

    private static String describe(IOException cause) {
        String message = cause.getMessage();
        if (!(cause instanceof FileSystemException fs)) {
            return message == null ? cause.getClass().getSimpleName() : message;
        }
        String detail =
                switch (fs) {
                    case FileAlreadyExistsException ignored -> " already exists";
                    case NoSuchFileException ignored -> " does not exist";
                    default -> fs.getReason() == null ? "" : " (" + fs.getReason() + ")";
                };
        String what = fs.getOtherFile() == null ? fs.getFile() : fs.getFile() + " -> " + fs.getOtherFile();
        return cause.getClass().getSimpleName() + ": " + what + detail;
    }

    /**
     * True when {@code dir} holds a whole closure: its {@value #LISTING} is present and every jar
     * it lists is a non-empty file. A directory without the listing, whatever it holds, is not.
     */
    static boolean complete(Path dir) {
        Path manifest = dir.resolve(LISTING);
        if (!Files.isRegularFile(manifest)) return false;
        try {
            for (String name : Files.readAllLines(manifest, StandardCharsets.UTF_8)) {
                if (name.isBlank()) continue;
                Path jar = dir.resolve(name);
                if (!Files.isRegularFile(jar) || Files.size(jar) == 0) return false;
            }
            return true;
        } catch (IOException e) {
            return false;
        }
    }

    /** List every jar staged so far into {@value #LISTING}, sorted, one per line. */
    static void writeListing(Path staging) throws IOException {
        List<String> names = new ArrayList<>();
        PathUtil.forEachRegularFile(staging, dir -> !dir.equals(staging), (file, attrs) -> {
            String name = file.getFileName().toString();
            if (name.endsWith(".jar")) names.add(name);
        });
        Collections.sort(names);
        Files.writeString(staging.resolve(LISTING), String.join("\n", names) + "\n", StandardCharsets.UTF_8);
    }

    /**
     * The CAS dir name of a pinned closure: its root's artifact and version, readable, and a hash of
     * every jar with its digest, so two closures that differ in any byte are two directories.
     */
    static String cacheKey(Coordinate root, Map<Coordinate, String> pinned) {
        List<String> lines = new ArrayList<>();
        for (Map.Entry<Coordinate, String> jar : pinned.entrySet()) lines.add(jar.getKey() + "=" + jar.getValue());
        Collections.sort(lines);
        String hash = Hashing.sha256Hex(String.join("\n", lines).getBytes(StandardCharsets.UTF_8));
        return root.artifact() + "-" + root.version() + "__" + hash.substring(0, 40);
    }

    /**
     * Load {@code group:artifact → version} pins from a BOM POM (and its imported BOMs via
     * EffectivePom expansion).
     */
    private static Map<String, String> loadBomConstraints(RepoGroup repos, String bomGav)
            throws IOException, InterruptedException {
        // BOM coordinates are type=pom (default parse is jar).
        String spec = bomGav.contains("!") ? bomGav : bomGav + "!pom";
        Coordinate bom = Coordinate.parse(spec);
        EffectivePom bomPom = new EffectivePomBuilder(repos).build(bom);
        return bomConstraintsOf(bomPom, bomGav);
    }

    /**
     * The {@code group:artifact → version} pins {@code bomPom} manages, with the maven-resolver
     * family aligned by its owner: the same derivation the lock path applies (the {@code
     * maven-resolver.version} property, else a managed api/impl pin), so a 2.x named-locks cannot
     * land next to a 1.9 api on the tool classpath either. The provenance map is the lock path's
     * concern; this path discards it.
     */
    static Map<String, String> bomConstraintsOf(EffectivePom bomPom, String bomGav) throws IOException {
        Map<String, String> constraints = new LinkedHashMap<>();
        for (Pom.Dep m : bomPom.managedDependencies()) {
            if (m.version() == null || m.version().isBlank()) continue;
            constraints.putIfAbsent(m.module(), m.version());
        }
        PlatformConstraints.alignMavenResolverFamily(constraints, new HashMap<>(), bomPom, bomGav);
        if (constraints.isEmpty()) {
            throw new IOException("managed-by BOM " + bomGav + " contributed no managed dependency pins");
        }
        return constraints;
    }
}
