// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.host.Log;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.repo.GradleModuleMetadata;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolve.ResolveProfile;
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
import java.util.concurrent.atomic.AtomicReference;
import org.jspecify.annotations.Nullable;

/**
 * What a module's Gradle {@code .module} metadata says for this build's {@code
 * org.gradle.jvm.environment} and {@code java} level: a KMP root's redirect — the root becomes a POM-only alias and the
 * platform target is the classpath artifact — and the version constraints its variants publish.
 * Missing/unparseable metadata → no redirect, no constraints (plain Maven).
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
     * .module} is fetched depends on the repo set. No TTL: release GAV content is immutable; force
     * / {@link #clearProcessCache} drop the memo.
     *
     * <p>Values are futures, not results: the winner parks a future and runs the
     * network lookup <em>outside</em> the map, so unrelated keys sharing a CHM bin never
     * serialize behind a slow {@code .module} fetch the way {@code computeIfAbsent} made them.
     * Completed futures stay as the memo. Bounded like the sibling process memos; past the cap
     * lookups run uncached.
     */
    private static final Map<String, CompletableFuture<Answer>> PROCESS_CACHE = new ConcurrentHashMap<>();

    private static final int PROCESS_CACHE_MAX = 8_192;

    static {
        MavenMetadataCache.onForceRevalidate(KmpRedirects::clearProcessCache);
    }

    /** Drop the process-wide selection memo; a forced revalidation does too. */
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
    public Optional<Selection> selectionFor(String module, String version) {
        return facts(module, version).redirect();
    }

    /**
     * The version constraints {@code module}:{@code version} publishes in its Gradle metadata, or
     * none without metadata. A constraint bounds a module something else brings into the graph;
     * it never adds one.
     */
    public List<GradleModuleMetadata.Constraint> constraintsFor(String module, String version) {
        return facts(module, version).constraints();
    }

    /** The test-fixtures jars this module's runtime variant depends on; see {@link GradleModuleMetadata#testFixtureDependencies}. */
    public List<GradleModuleMetadata.FixtureDependency> fixturesFor(String module, String version) {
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

    private ModuleFacts facts(String module, String version) {
        ModuleFacts facts = lookupFacts(module, version);
        if (!facts.levels().all()) levels.accumulateAndGet(facts.levels(), GradleModuleMetadata.Levels::and);
        return facts;
    }

    private ModuleFacts lookupFacts(String module, String version) {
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
        long t0 = ResolveProfile.on() ? Clock.SYSTEM.nanos() : 0L;
        ModuleFacts found = processMemoized(processKey, module, version);
        cache.put(gaKey, found);
        found.redirect().ifPresent(this::rememberDropped);
        if (ResolveProfile.on() && t0 != 0L) {
            // Count wall only when we may have done work (process miss is still inside computeIfAbsent).
            ResolveProfile.kmp(Clock.SYSTEM.nanos() - t0);
        }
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
     * {@code lookup} is fail-soft, so the future always completes normally; an answer that is not
     * definite is dropped from the memo before it completes, so the next ask looks again; the finally guard
     * only fires on an {@link Error}, unparking joiners without memoizing a guess. A joiner whose
     * winner's answer is not definite looks itself: the winner's failure may be its alone (a
     * speculative read interrupted as its solve ended), and the plain-Maven guess is not this
     * caller's answer.
     */
    private ModuleFacts processMemoized(String processKey, String module, String version) {
        CompletableFuture<Answer> flight = PROCESS_CACHE.get(processKey);
        boolean own = false;
        if (flight == null && PROCESS_CACHE.size() < PROCESS_CACHE_MAX) {
            CompletableFuture<Answer> mine = new CompletableFuture<>();
            CompletableFuture<Answer> raced = PROCESS_CACHE.putIfAbsent(processKey, mine);
            if (raced != null) {
                flight = raced;
            } else {
                try {
                    Answer answer = lookup(module, version);
                    // Only a definite answer is kept; a failed or interrupted lookup is asked again.
                    if (!answer.definite()) PROCESS_CACHE.remove(processKey, mine);
                    mine.complete(answer);
                } finally {
                    if (!mine.isDone()) {
                        mine.complete(Answer.UNKNOWN);
                        PROCESS_CACHE.remove(processKey, mine);
                    }
                }
                flight = mine;
                own = true;
            }
        }
        if (flight == null) return lookup(module, version).facts();
        Answer answer = flight.join();
        return answer.definite() || own
                ? answer.facts()
                : lookup(module, version).facts();
    }

    /**
     * A lookup's facts, and whether they are the repository's answer (no marker, no module file, a
     * parsed module) rather than a failure read as the plain-Maven view.
     */
    private record Answer(ModuleFacts facts, boolean definite) {
        static final Answer NONE = new Answer(ModuleFacts.NONE, true);
        static final Answer UNKNOWN = new Answer(ModuleFacts.NONE, false);
    }

    private Answer lookup(String module, String version) {
        try {
            PackageId id = PackageId.parse(module);
            Coordinate coord = id.withVersion(version);
            // The POM is already disk-cached by the dependency walk; the marker comment is the
            // cheap gate that keeps non-KMP modules to zero extra fetches. The answer is recorded
            // per POM digest, so each POM head is scanned once, not once per engine.
            var pomHit = Objects.requireNonNull(repos, "NONE never reaches the POM scan")
                    .tryFetchPom(coord);
            if (pomHit.isEmpty()) return Answer.UNKNOWN;
            if (!GradleMarkerAnswers.marked(pomHit.get())) return Answer.NONE;

            // Gradle publishes the .module beside the POM, so the repository that served the POM is
            // the one asked for it — a walk over every repository would 404 on each that publishes
            // no module metadata at all, under that host's permits.
            Coordinate moduleCoord = new Coordinate(coord.group(), coord.artifact(), coord.version(), null, "module");
            MavenRepo.Fetched moduleFile;
            try {
                moduleFile = pomHit.get().repo().fetchModuleMetadata(moduleCoord);
            } catch (MavenRepo.ArtifactNotFoundException absent) {
                return Answer.NONE;
            }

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
        } catch (IOException | InterruptedException | RuntimeException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            return Answer.UNKNOWN; // fail-soft: plain-Maven view this time, asked again next time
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
