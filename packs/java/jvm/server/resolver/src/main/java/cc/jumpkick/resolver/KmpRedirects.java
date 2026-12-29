// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.host.Log;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.repo.GradleModuleMetadata;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.atomic.AtomicReference;
import org.jspecify.annotations.Nullable;

/**
 * What a module's Gradle {@code .module} metadata says for this build's {@code
 * org.gradle.jvm.environment} and {@code java} level: a KMP root's redirect — the root becomes a POM-only alias and the
 * platform target is the classpath artifact — and the version constraints its variants publish.
 * A module that publishes no metadata, or metadata that does not parse, is read as plain Maven: no
 * redirect, no constraints. Metadata its POM announces and that could not be fetched is a failure: the
 * lock written without it would be another one.
 */
public final class KmpRedirects {

    /** No-op instance for callers with no repo context (git/path-only locks). */
    public static final KmpRedirects NONE = new KmpRedirects(null, "standard-jvm", Integer.MAX_VALUE);

    /** A resolved root: the runtime target plus every platform sibling the POM must not follow. */
    public record Selection(GradleModuleMetadata.Redirect target, Set<String> allTargets) {}

    /**
     * One module's metadata facts: its runtime redirect, if any, its version constraints, and the
     * {@code java} levels that read them alike.
     */
    public record ModuleFacts(
            Optional<Selection> redirect,
            List<GradleModuleMetadata.Constraint> constraints,
            List<GradleModuleMetadata.FixtureDependency> fixtures,
            GradleModuleMetadata.Levels levels) {
        static final ModuleFacts NONE =
                new ModuleFacts(Optional.empty(), List.of(), List.of(), GradleModuleMetadata.Levels.ALL);
    }

    private final @Nullable RepoGroup repos;
    private final String jvmEnvironment;
    private final int javaLevel;
    private final Map<String, ModuleFacts> cache = new ConcurrentHashMap<>();

    /** The levels every module asked about so far reads as {@link #javaLevel} does. */
    private final AtomicReference<GradleModuleMetadata.Levels> levels =
            new AtomicReference<>(GradleModuleMetadata.Levels.ALL);

    /**
     * Process-wide selection memo: Gradle module metadata is immutable per GAV on disk, and the
     * redirect for a given {@code jvmEnvironment} and {@code java} level does not change mid-process.
     * Warm re-locks (and the three scope solves) would otherwise re-parse hundreds of {@code .module}
     * files. Keyed by the repositories asked <em>and</em> {@code env + level + module@version} — which {@code
     * .module} is fetched depends on the repo set. No TTL: release GAV content is immutable. Only
     * what a repository published is kept, never that it had none.
     *
     * <p>Values are futures, not results: the winner parks a future and runs the
     * network lookup <em>outside</em> the map, so unrelated keys sharing a CHM bin never
     * serialize behind a slow {@code .module} fetch the way {@code computeIfAbsent} made them.
     * Completed futures stay as the memo. Bounded like the sibling process memos; past the cap
     * lookups run uncached.
     */
    private static final Map<String, CompletableFuture<Answer>> PROCESS_CACHE = new ConcurrentHashMap<>();

    private static final int PROCESS_CACHE_MAX = 8_192;

    /** Drop the process-wide selection memo; for tests. */
    public static void clearProcessCache() {
        PROCESS_CACHE.clear();
    }

    /** Drop the selection memo and the loaded marker answers; how many entries went. For the idle engine. */
    public static int dropProcessMemo() {
        int dropped = PROCESS_CACHE.size();
        PROCESS_CACHE.clear();
        return dropped + GradleMarkerAnswers.drop();
    }

    /**
     * Every non-selected platform sibling of every redirected root seen this resolve. A platform
     * artifact's own POM can name a SIBLING concretely
     * (datastore-core-okio-jvm → datastore-core-jvm) — an edge that is variant-aware in GMM
     * space but bypasses the root's selection in POM space and double-defines every class at
     * dex. The lock excludes these globally; the selected sibling supplies the classes.
     */
    private final Map<String, String> droppedSiblings = new ConcurrentHashMap<>();

    /**
     * Non-selected platform sibling → the selected sibling that replaces it (grows as
     * selections happen). Exclusion applies only when the selected side is actually in the
     * resolution — a graph reaching a platform artifact with no redirected root keeps it.
     */
    public Map<String, String> droppedSiblings() {
        return Collections.unmodifiableMap(droppedSiblings);
    }

    /**
     * @param javaLevel the consumer's {@code java}: a variant that needs a newer JVM is not
     *     compatible ({@code org.gradle.jvm.version})
     */
    public KmpRedirects(@Nullable RepoGroup repos, String jvmEnvironment, int javaLevel) {
        this.repos = repos;
        this.jvmEnvironment = jvmEnvironment == null || jvmEnvironment.isBlank() ? "standard-jvm" : jvmEnvironment;
        this.javaLevel = javaLevel;
    }

    /** The redirect selection for {@code module}:{@code version}, or empty when none applies. */
    public Optional<Selection> selectionFor(String module, String version) throws IOException, InterruptedException {
        return facts(module, version).redirect();
    }

    /**
     * The version constraints {@code module}:{@code version} publishes in its Gradle metadata, or
     * none without metadata. A constraint bounds a module something else brings into the graph;
     * it never adds one.
     */
    public List<GradleModuleMetadata.Constraint> constraintsFor(String module, String version)
            throws IOException, InterruptedException {
        return facts(module, version).constraints();
    }

    /**
     * The jars that {@code module}:{@code version}'s Gradle metadata gives a class path, by file
     * name: asked for a module that has no default jar, whose POM says no more. Empty without
     * metadata, or offline where this machine does not hold it ({@link #facts} has said so).
     */
    public List<String> jarsOf(String module, String version) throws IOException, InterruptedException {
        if (repos == null) return List.of();
        Optional<MavenRepo.Fetched> file = moduleFile(PackageId.parse(module).withVersion(version));
        if (file.isEmpty()) return List.of();
        try {
            GradleModuleMetadata gmm = GradleModuleMetadata.whole(file.get().cachePath());
            levels.accumulateAndGet(gmm.levelsLike(javaLevel), GradleModuleMetadata.Levels::and);
            return gmm.runtimeJars(jvmEnvironment, javaLevel);
        } catch (IOException | RuntimeException unparsed) {
            Log.debug("module file of " + module + ":" + version + " unparsed; facts() has warned", unparsed);
            return List.of();
        }
    }

    /** The {@code .module} of {@code coord}, from the repository that served its POM when that announces one. */
    private Optional<MavenRepo.Fetched> moduleFile(Coordinate coord) throws IOException, InterruptedException {
        var pom = Objects.requireNonNull(repos, "NONE has no module files").tryFetchPom(coord);
        if (pom.isEmpty() || !GradleMarkerAnswers.marked(pom.get())) return Optional.empty();
        try {
            return Optional.of(pom.get()
                    .repo()
                    .fetchModuleMetadata(
                            new Coordinate(coord.group(), coord.artifact(), coord.version(), null, "module")));
        } catch (MavenRepo.ArtifactNotFoundException absent) {
            return Optional.empty();
        }
    }

    /** The test-fixtures jars this module's runtime variant depends on; see {@link GradleModuleMetadata#testFixtureDependencies}. */
    public List<GradleModuleMetadata.FixtureDependency> fixturesFor(String module, String version)
            throws IOException, InterruptedException {
        return facts(module, version).fixtures();
    }

    /**
     * The {@code java} levels that choose the variants of every module asked about so far as this
     * instance's level did; {@link GradleModuleMetadata.Levels#ALL} when none publishes a variant
     * per JVM.
     */
    public GradleModuleMetadata.Levels levels() {
        return levels.get();
    }

    private ModuleFacts facts(String module, String version) throws IOException, InterruptedException {
        ModuleFacts facts = lookupFacts(module, version);
        if (!facts.levels().all()) levels.accumulateAndGet(facts.levels(), GradleModuleMetadata.Levels::and);
        return facts;
    }

    private ModuleFacts lookupFacts(String module, String version) throws IOException, InterruptedException {
        if (repos == null) return ModuleFacts.NONE;
        // Authoritative gate is the POM Gradle-metadata marker (see lookup) — not a group
        // allowlist. Missing a KMP redirect is a classpath bug; process memo makes plain-Maven
        // GAs cheap after the first head-scan miss.
        // Key by GA@ver — type/classifier (jar vs aar) share one POM/.module. BOM warm uses
        // default jar: keys; AndroidX solver packages are often aar: — separate keys forced a
        // full cold re-parse of every KMP root on first-in-process locks.
        String gaKey = gaAt(module, version);
        ModuleFacts local = cache.get(gaKey);
        if (local != null) {
            local.redirect().ifPresent(this::rememberDropped);
            return local;
        }
        String processKey = repos.processIdentity() + "\0" + jvmEnvironment + "\0" + javaLevel + "\0" + gaKey;
        // Single-flight: concurrent PubGrub prefetches must not re-parse the same .module.
        ModuleFacts found = processMemoized(processKey, module, version);
        cache.put(gaKey, found);
        found.redirect().ifPresent(this::rememberDropped);
        return found;
    }

    private static String gaAt(String module, String version) {
        try {
            if (PackageId.isMavenPackageKey(module)) {
                return PackageId.parse(module).ga() + "@" + version;
            }
        } catch (RuntimeException e) {
            // fall through
            Log.debug("gaAt: fall through", e);
        }
        return module + "@" + version;
    }

    private void rememberDropped(Selection selection) {
        String selected = PackageId.ofGa(
                        selection.target().group() + ":" + selection.target().module())
                .key();
        for (String sibling : selection.allTargets()) {
            String siblingKey = PackageId.ofGa(sibling).key();
            if (!siblingKey.equals(selected)) droppedSiblings.put(siblingKey, selected);
        }
    }

    /**
     * Future-based single-flight around {@link #lookup}: joiners wait on the winner's future
     * while the network lookup runs outside any map lock. No cycle risk here (unlike the
     * EffectivePomBuilder single-flight): lookup never re-enters {@code selectionFor}.
     * A lookup that fails, is interrupted or is not definite is dropped from the memo before its
     * future completes, so the next ask looks again; a joiner of such a one looks itself, since the
     * winner's failure may be its alone (a speculative read interrupted as its solve ended).
     */
    private ModuleFacts processMemoized(String processKey, String module, String version)
            throws IOException, InterruptedException {
        CompletableFuture<Answer> flight = PROCESS_CACHE.get(processKey);
        if (flight == null && PROCESS_CACHE.size() < PROCESS_CACHE_MAX) {
            CompletableFuture<Answer> mine = new CompletableFuture<>();
            flight = PROCESS_CACHE.putIfAbsent(processKey, mine);
            if (flight == null) {
                Answer answer = Answer.UNKNOWN;
                try {
                    answer = lookup(module, version);
                    return answer.facts();
                } finally {
                    if (!answer.definite()) PROCESS_CACHE.remove(processKey, mine);
                    mine.complete(answer);
                }
            }
        }
        if (flight != null) {
            Answer answer;
            try {
                answer = flight.get();
            } catch (ExecutionException e) {
                throw new IllegalStateException(e); // a flight completes with an answer alone
            }
            if (answer.definite()) return answer.facts();
        }
        return lookup(module, version).facts();
    }

    /**
     * A lookup's facts, and whether they are what the module's repository published (no marker, a
     * parsed module) rather than the plain-Maven view of one whose metadata is absent, does not parse
     * or, offline, is not on this machine.
     */
    private record Answer(ModuleFacts facts, boolean definite) {
        static final Answer NONE = new Answer(ModuleFacts.NONE, true);
        static final Answer UNKNOWN = new Answer(ModuleFacts.NONE, false);
    }

    private Answer lookup(String module, String version) throws IOException, InterruptedException {
        Coordinate coord;
        try {
            coord = PackageId.parse(module).withVersion(version);
        } catch (RuntimeException notMaven) {
            return Answer.UNKNOWN;
        }
        // The POM is already disk-cached by the dependency walk; the marker comment is the
        // cheap gate that keeps non-KMP modules to zero extra fetches. The answer is recorded
        // per POM digest, so each POM head is scanned once, not once per engine.
        var pomHit =
                Objects.requireNonNull(repos, "NONE never reaches the POM scan").tryFetchPom(coord);
        if (pomHit.isEmpty()) return Answer.UNKNOWN;
        if (!GradleMarkerAnswers.marked(pomHit.get())) return Answer.NONE;

        // Gradle publishes the .module beside the POM, so the repository that served the POM is
        // the one asked for it — a walk over every repository would 404 on each that publishes
        // no module metadata at all, under that host's permits.
        Coordinate moduleCoord = new Coordinate(coord.group(), coord.artifact(), coord.version(), null, "module");
        MavenRepo.Fetched moduleFile;
        try {
            moduleFile = pomHit.get().repo().fetchModuleMetadata(moduleCoord);
        } catch (MavenRepo.NotAskedException offline) {
            RunNotices.warnOnce(
                    "gradle-metadata-offline:" + coord.toGav(),
                    () -> "jk: warning: " + coord.toGav() + ": this machine does not hold its Gradle metadata and this"
                            + " run is offline, so it is resolved from its POM alone; an online `jk lock` reads it");
            return Answer.UNKNOWN;
        } catch (MavenRepo.ArtifactNotFoundException absent) {
            return Answer.UNKNOWN;
        }
        try {
            GradleModuleMetadata gmm = GradleModuleMetadata.parse(moduleFile.cachePath());
            Optional<Selection> redirect = gmm.runtimeRedirect(jvmEnvironment, javaLevel)
                    .map(target -> new Selection(target, gmm.redirectTargetModules()));
            return new Answer(
                    new ModuleFacts(
                            redirect,
                            gmm.dependencyConstraints(jvmEnvironment, javaLevel),
                            gmm.testFixtureDependencies(jvmEnvironment, javaLevel),
                            gmm.levelsLike(javaLevel)),
                    true);
        } catch (IOException | RuntimeException unparsed) {
            RunNotices.warnOnce(
                    "gradle-metadata-unparsed:" + coord.toGav(),
                    () -> "jk: warning: " + coord.toGav() + ": the Gradle metadata it publishes does not parse ("
                            + unparsed.getMessage() + "), so it is resolved from its POM alone");
            return Answer.UNKNOWN;
        }
    }

    /** Chunk size for the marker scan; the marker sits in the first few KB of most POMs. */
    private static final int MARKER_SCAN_CHUNK = 8192;

    /** Hard cap on how far the preamble scan will go on a pathological file. */
    private static final int MARKER_SCAN_MAX = 256 * 1024;

    /**
     * True when the POM head contains Gradle's published-with-gradle-metadata marker. Reads full
     * chunks via {@code readNBytes} (a bare {@code read} may return fewer bytes than available and
     * silently drop a redirect) and carries an overlap across chunk boundaries so a straddling
     * marker is still seen. The marker comment always precedes the POM's content, so scanning
     * stops one chunk after the root element appears — a long license header pushes the marker
     * past the first chunk, but a plain-Maven POM still costs at most one extra chunk.
     */
    static boolean pomHasGradleMetadataMarker(Path pomPath) throws IOException {
        // Overlap enough to reassemble a marker split across a chunk boundary (ASCII marker:
        // byte-aligned regardless of surrounding multi-byte sequences).
        final int overlap = GradleModuleMetadata.POM_MARKER.length() - 1;
        try (var in = Files.newInputStream(pomPath)) {
            String carry = "";
            boolean sawRoot = false;
            int scanned = 0;
            while (scanned < MARKER_SCAN_MAX) {
                byte[] buf = in.readNBytes(MARKER_SCAN_CHUNK);
                if (buf.length == 0) return false;
                scanned += buf.length;
                String text = carry + new String(buf, StandardCharsets.UTF_8);
                if (text.contains(GradleModuleMetadata.POM_MARKER)) return true;
                if (sawRoot) return false; // marker precedes content; one chunk past <project is enough
                sawRoot = text.contains("<project");
                carry = text.length() <= overlap ? text : text.substring(text.length() - overlap);
            }
            return false;
        }
    }
}
