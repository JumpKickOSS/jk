// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkM2Config;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.GroupClaims;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.lock.LockClosureStamp;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.ArtifactLocator;
import cc.jumpkick.repo.ArtifactMemo;
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.BiFunction;
import java.util.function.Consumer;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * The closures plugins resolve for the lock ({@code [[contribute.lock-closure]]}, {@code
 * LockExtension}): {@code jk lock} asks the plugin's worker for the files, pins each by digest, and
 * {@code jk sync} stages them, so a build reads them from the store and an offline build has them.
 *
 * <p>Only a module whose active plugins declare one is asked, and only when no row of the lock
 * being replaced answers for the module's current {@linkplain LockClosureInputs inputs}: a plain
 * {@code jk lock} with nothing changed forks nothing. {@code jk lock -F} asks again.
 */
public final class LockClosures {

    private LockClosures() {}

    /**
     * How the plugin that answers a closure is asked: forked on {@code spec}, its labels and
     * diagnostics to their sinks as they come, its other protocol lines returned (each {@code pin}
     * among them). The Java pack forks the plugin laid down beside it.
     */
    @FunctionalInterface
    public interface Asker {
        List<String> ask(ActivePlugin active, Path spec, Consumer<String> onLabel, Consumer<String> onDiagnostic)
                throws IOException, InterruptedException;
    }

    /**
     * Pins the closures each module's plugins contribute, over the repositories {@code
     * repositories} gives a module, asking each closure's plugin through {@code asker}, its forks
     * on {@code javaHome} (null: the module's JDK), told whether they may reach the network ({@code
     * offline}). With {@code anew} no row of {@code previous} answers: its rows are not the ones jk
     * wrote, and a file one lost would be missed only by the step that reads it.
     */
    public static Lockfile pin(
            Lockfile lock,
            @Nullable Lockfile previous,
            boolean anew,
            Path lockDir,
            Map<Path, JkBuild> modules,
            BiFunction<JkBuild, Path, RepoGroup> repositories,
            Asker asker,
            @Nullable Path javaHome,
            boolean offline,
            LockPipeline.Progress progress) {
        Cas cas = JkStores.storeCas();
        Map<String, ToolEntry> answered = new LinkedHashMap<>();
        Map<Coordinate, String> known = null;
        // Inputs are read off the lock as it will read back, so the next jk lock, which has it as its
        // previous one, computes the same digest for the same rows.
        Lockfile written = null;
        for (Map.Entry<Path, JkBuild> module : modules.entrySet()) {
            Path dir = module.getKey();
            JkBuild build = module.getValue();
            List<PluginContributions.LockClosureDep> closures = PluginContributions.lockClosures(build, dir);
            if (closures.isEmpty()) continue;
            if (written == null) written = LockSection.canonical(lock);
            Lockfile view = view(written, lockDir, dir);
            String modulePath = LockClosureInputs.module(lockDir, dir);
            for (PluginContributions.LockClosureDep closure : closures) {
                String key = closure.resolvedBy() + "|" + modulePath;
                if (answered.containsKey(key)) continue;
                String stamp = LockClosureStamp.of(closure.manifest());
                String inputs = LockClosureInputs.of(closure, build, lockDir, dir, view);
                ToolEntry row = previous == null || anew
                        ? null
                        : ToolEntry.resolvedIn(previous.tools(), closure.resolvedBy(), modulePath);
                if (row != null && (!row.inputsHex().equals(inputs) || !stamp.equals(row.plugin()))) row = null;
                RepoGroup repos = repositories.apply(build, dir);
                if (row != null && !claimantsServe(row.files(), repos)) {
                    if (offline) {
                        progress.warn(
                                "lock-closure-unconfirmed",
                                closure.resolvedBy() + " keeps files the claiming repository has not confirmed ("
                                        + claimedGroups(row.files(), repos)
                                        + "), as jk is offline; run jk lock online");
                    } else {
                        row = null;
                    }
                }
                if (row == null) {
                    progress.label("lock " + closure.resolvedBy());
                    if (known == null) known = knownDigests(lock, previous);
                    row = ToolEntry.resolved(
                            closure.resolvedBy(),
                            modulePath,
                            stamp,
                            inputs,
                            ask(
                                    new Asking(closure, build, dir, lock, view, known, repos),
                                    cas,
                                    asker,
                                    javaHome,
                                    offline,
                                    progress));
                }
                answered.put(key, row);
            }
        }
        if (answered.isEmpty()) return lock;
        List<ToolEntry> rows = new ArrayList<>(lock.tools());
        rows.addAll(answered.values());
        return lock.withTools(rows);
    }

    /**
     * Whether each of {@code files} whose group a repository claims is what a claimant serves: a row
     * locked before the claim names another repository's bytes. The claimant is asked for the files the
     * store does not hold of it; one it does not answer for is the plugin's to look for again.
     */
    private static boolean claimantsServe(Map<Coordinate, String> files, RepoGroup repos) {
        List<Coordinate> claimed =
                files.keySet().stream().filter(repos::claimed).toList();
        if (claimed.isEmpty()) return true;
        try {
            List<Optional<RepoGroup.RepoFetched>> served = ArtifactFanOut.artifacts(repos, claimed);
            for (int i = 0; i < claimed.size(); i++) {
                String pinned = files.get(claimed.get(i));
                if (served.get(i)
                        .filter(hit -> hit.fetched().sha256().equalsIgnoreCase(pinned))
                        .isEmpty()) return false;
            }
            return true;
        } catch (IOException unanswered) {
            Log.debug("lock closure: a claimed file is not served", unanswered);
            return false;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException("interrupted reading a lock closure's files", e);
        }
    }

    /** The claimed groups of {@code files}, sorted, for a message. */
    private static String claimedGroups(Map<Coordinate, String> files, RepoGroup repos) {
        return files.keySet().stream()
                .filter(repos::claimed)
                .map(Coordinate::group)
                .distinct()
                .sorted()
                .collect(Collectors.joining(", "));
    }

    /** The extra a plugin's steps find a closure's repository under: {@code lock-closure.<name>}. */
    static String extraName(String closure) {
        return "lock-closure." + closure;
    }

    /**
     * One closure a plugin resolved for the lock, as the repository a step receives: its extra name
     * and its directory, named by a hash of every pinned file and digest. Planning it reads the lock
     * alone, so a step whose result is cached keys on the name without building anything; {@link
     * #materialize} builds it, once, when a step runs.
     */
    public static final class Repo {
        private final PluginContributions.LockClosureDep closure;
        private final Map<Coordinate, String> pinned;
        private final Path dir;
        private final Cas cas;
        private final RepoGroup repos;
        private final boolean m2;
        private boolean built;

        private Repo(
                PluginContributions.LockClosureDep closure,
                Map<Coordinate, String> pinned,
                Cas cas,
                RepoGroup repos,
                boolean m2) {
            this.closure = closure;
            this.m2 = m2;
            this.pinned = pinned;
            this.dir = ToolClosures.root(cas).resolve(key(closure, pinned));
            this.cas = cas;
            this.repos = repos;
        }

        /** The extra the step receives it under ({@link #extraName}). */
        public String extra() {
            return extraName(closure.name());
        }

        /** True when the step or packager {@code consumer} reads it ({@code for-step}). */
        public boolean reaches(String consumer) {
            return closure.closure().reaches(consumer);
        }

        /** The step's action-key token: the directory's name is a hash of every file and digest. */
        public String token() {
            return extra() + ":" + dir.getFileName();
        }

        /**
         * The repository on disk: found whole, or built — the files jk does not hold yet fetched
         * all at once against their digests, every file linked, published atomically. Each call
         * records a use, which the tools collector counts down from.
         */
        public synchronized Path materialize() throws IOException, InterruptedException {
            if (built || ToolClosures.complete(dir)) {
                built = true;
                return ToolClosures.used(cas, dir);
            }
            Path staging = Files.createTempDirectory(Files.createDirectories(dir.getParent()), ".repo-");
            try {
                link(bytes(pinned, cas, repos, true, m2), staging);
                ToolClosures.publish(staging, dir);
            } catch (IOException | RuntimeException e) {
                PathUtil.deleteRecursively(staging);
                throw new IOException(
                        "the " + closure.resolvedBy() + " closure did not materialize under " + dir + ": "
                                + e.getMessage(),
                        e);
            }
            built = true;
            return ToolClosures.used(cas, dir);
        }
    }

    /**
     * The closures plugin {@code pluginId} (every plugin when null) resolved for the module, as the
     * lock pins them, planned and not built. A closure the lock answers nothing for is a stale lock.
     */
    static List<Repo> planned(
            JkBuild build,
            Path lockDir,
            Path moduleDir,
            @Nullable String pluginId,
            Cas cas,
            Lockfile lock,
            RepoGroup repos)
            throws IOException {
        List<Repo> out = new ArrayList<>();
        for (PluginContributions.LockClosureDep closure : PluginContributions.lockClosures(build, moduleDir)) {
            if (pluginId != null && !closure.manifest().id().equals(pluginId)) continue;
            out.add(new Repo(
                    closure, requireRow(closure, lockDir, moduleDir, lock).files(), cas, repos, m2()));
        }
        return out;
    }

    /** {@code extras} with each of {@code repos} built and added under its extra name. */
    static Map<String, Path> withRepositories(Map<String, Path> extras, List<Repo> repos)
            throws IOException, InterruptedException {
        if (repos.isEmpty()) return extras;
        Map<String, Path> out = new LinkedHashMap<>(extras);
        for (Repo repo : repos) out.put(repo.extra(), repo.materialize());
        return out;
    }

    /**
     * A closure repository's directory name: the plugin and closure, readable, and a hash of every
     * file with its digest, so two answers that differ in any byte are two directories.
     */
    private static String key(PluginContributions.LockClosureDep closure, Map<Coordinate, String> pinned) {
        List<String> lines = new ArrayList<>();
        for (Map.Entry<Coordinate, String> file : pinned.entrySet()) lines.add(file.getKey() + "=" + file.getValue());
        Collections.sort(lines);
        String hash = Hashing.sha256Hex(String.join("\n", lines).getBytes(StandardCharsets.UTF_8));
        return "lock-" + closure.manifest().id() + "-" + closure.name() + "__" + hash.substring(0, 40);
    }

    /**
     * Where each of {@code pinned} is on disk: where jk already keeps it ({@link #local}), else —
     * when {@code fetch} — fetched against its digest from {@code repos}, the missing ones all at
     * once and declared on the run's board; without {@code fetch}, a file jk does not hold is left
     * out.
     */
    private static Map<Coordinate, Path> bytes(
            Map<Coordinate, String> pinned, Cas cas, RepoGroup repos, boolean fetch, boolean m2)
            throws IOException, InterruptedException {
        ArtifactLocator locator = new ArtifactLocator(cas.root(), m2);
        Map<Coordinate, Path> out = new LinkedHashMap<>();
        List<ArtifactFanOut.Fetch<Map.Entry<Coordinate, Path>>> missing = new ArrayList<>();
        for (Map.Entry<Coordinate, String> file : pinned.entrySet()) {
            Coordinate coord = file.getKey();
            Path found = local(coord, file.getValue(), cas, repos, locator);
            if (found != null) {
                out.put(coord, found);
            } else if (fetch) {
                missing.add(() -> Map.entry(
                        coord,
                        repos.tryFetchArtifact(coord, file.getValue())
                                .orElseThrow(() -> new IOException("cannot fetch " + coord + " from any repository"))
                                .fetched()
                                .cachePath()));
            }
        }
        if (!missing.isEmpty()) {
            var board = SessionContext.current().io().transfers();
            for (Map.Entry<Coordinate, Path> fetched : ArtifactFanOut.all(
                    missing, hit -> board.claimLanding(hit.getKey().toString()))) {
                out.put(fetched.getKey(), fetched.getValue());
            }
        }
        return out;
    }

    /**
     * Link each of {@code files} into {@code staging} at its Maven-layout path (a copy where the
     * filesystem links nothing), then write the {@link ToolClosures#LISTING} of every file linked
     * last, so a directory without it is never taken for whole.
     */
    private static void link(Map<Coordinate, Path> files, Path staging) throws IOException {
        List<String> listed = new ArrayList<>();
        for (Map.Entry<Coordinate, Path> file : files.entrySet()) {
            String rel = MavenLayout.artifactPath(file.getKey());
            Path target = MavenLayout.safeResolve(staging, rel);
            Files.createDirectories(Objects.requireNonNull(target.getParent()));
            linkOrCopy(target, file.getValue());
            listed.add(rel);
        }
        Collections.sort(listed);
        Files.writeString(
                staging.resolve(ToolClosures.LISTING), String.join("\n", listed) + "\n", StandardCharsets.UTF_8);
    }

    private static void linkOrCopy(Path target, Path file) throws IOException {
        try {
            Files.createLink(target, file);
        } catch (IOException | UnsupportedOperationException e) {
            Files.copy(file, target);
        }
    }

    /**
     * Where jk already keeps {@code coord}'s bytes with digest {@code sha256}, without a request:
     * under one of {@code repos} as the compile classpath finds a locked jar (the Maven local
     * repository or the store's tree, checked against jk's memo), else in the store's blobs. Null
     * when jk holds no such bytes.
     */
    private static @Nullable Path local(
            Coordinate coord, String sha256, Cas cas, RepoGroup repos, ArtifactLocator locator) {
        String rel = MavenLayout.artifactPath(coord);
        for (MavenRepo repo : repos.repos()) {
            Optional<Path> found = locator.locate(repo.name() + "+" + repo.baseUrl(), rel, sha256);
            if (found.isPresent()) return found.get();
        }
        Path blob = cas.pathFor(sha256);
        return Files.isRegularFile(blob) ? blob : null;
    }

    /**
     * Whether the Maven local repository holds the repository artifacts, as the compile
     * classpath reads them.
     */
    private static boolean m2() {
        return JkM2Config.resolve().integration();
    }

    /**
     * What jk already holds of a closure about to be resolved, as a Maven-layout repository in a
     * directory of its own under the store (the caller deletes it): every file {@code pinned} names
     * — the lock's and the previous lock's pins, every closure's files among them, and what an
     * earlier closure of this lock just took in — and each row of the module's view with its POM.
     * The plugin's resolver reads it as its tail, so it downloads only what jk does not hold. A row
     * another repository served before a claim on its group is left out: the claimant is asked.
     */
    static Path seed(Lockfile view, Map<Coordinate, String> pinned, Cas cas, RepoGroup repos)
            throws IOException, InterruptedException {
        Map<Coordinate, String> known = new LinkedHashMap<>(pinned);
        List<Path> mirrors = mirrors(cas);
        for (Lockfile.Artifact a : view.artifacts()) {
            String checksum = a.checksum();
            if (checksum != null && !a.pomOnly() && repos.answersFrom(a.source(), a.coordinate())) {
                known.putIfAbsent(a.coordinate(), hex(checksum));
            }
            Coordinate pom = new Coordinate(a.moduleGroup(), a.moduleArtifact(), a.version(), null, "pom");
            if (known.containsKey(pom)) continue;
            for (Path mirror : mirrors) {
                if (!repos.answersFrom(mirror, a.moduleGroup())) continue;
                var memo = ArtifactMemo.read(ArtifactMemo.jkPath(mirror, MavenLayout.pomPath(pom)));
                if (memo.isPresent()) {
                    known.put(pom, memo.get().sha256());
                    break;
                }
            }
        }
        Path dir = Files.createTempDirectory(Files.createDirectories(ToolClosures.root(cas)), ".seed-");
        link(bytes(known, cas, repos, false, m2()), dir);
        return dir;
    }

    /** The store's repository mirrors: Maven-layout directories of every file jk fetched, by repository. */
    static List<Path> mirrors(Cas cas) throws IOException {
        List<Path> mirrors = new ArrayList<>();
        PathUtil.forEachChild(cas.root().resolve("repos"), (child, attrs) -> {
            if (attrs.isDirectory()) mirrors.add(child);
            return true;
        });
        Collections.sort(mirrors);
        return mirrors;
    }

    /**
     * The store's {@link #mirrors} as {@code repos} may read them: a mirror holding files of a group
     * claimed by a repository other than its own is offered as a copy without them, linked under
     * {@code work}, so the plugin's resolver asks the claimant for those, POMs included, and never
     * finds what a public repository served before the claim.
     */
    static List<Path> held(Cas cas, RepoGroup repos, Path work) throws IOException {
        List<Path> out = new ArrayList<>();
        for (Path mirror : mirrors(cas)) {
            if (!holdsAnothers(mirror, repos)) {
                out.add(mirror);
                continue;
            }
            Path own = Files.createDirectories(work.resolve(String.valueOf(mirror.getFileName())));
            PathUtil.forEachRegularFile(mirror, (file, attrs) -> {
                if (anothers(mirror, file, repos)) return;
                Path target = own.resolve(mirror.relativize(file).toString());
                Files.createDirectories(Objects.requireNonNull(target.getParent()));
                linkOrCopy(target, file);
            });
            out.add(own);
        }
        return out;
    }

    /** Whether {@code mirror} holds a file {@link #anothers}: only the directories a claim names are walked. */
    private static boolean holdsAnothers(Path mirror, RepoGroup repos) throws IOException {
        Set<Path> roots = new TreeSet<>();
        for (GroupClaims.Claim claim : repos.claims()) {
            String group = claim.pattern().endsWith("*")
                    ? claim.pattern().substring(0, Math.max(0, claim.pattern().length() - 2))
                    : claim.pattern();
            roots.add(group.isEmpty() ? mirror : mirror.resolve(group.replace('.', '/')));
        }
        boolean[] found = {false};
        for (Path root : roots) {
            if (found[0] || !Files.isDirectory(root)) continue;
            PathUtil.forEachRegularFile(
                    root, dir -> found[0], (file, attrs) -> found[0] |= anothers(mirror, file, repos));
        }
        return found[0];
    }

    /** Whether {@code file}, of {@code mirror}, is of a group claimed by a repository that is not the mirror's. */
    private static boolean anothers(Path mirror, Path file, RepoGroup repos) {
        for (String group :
                GroupClaims.groupsOf(mirror.relativize(file).toString().replace('\\', '/'))) {
            if (!repos.answersFrom(mirror, group)) return true;
        }
        return false;
    }

    /**
     * The digests of {@code known} a closure asked over {@code repos} may keep: those of a group a
     * repository claims only from a row of {@code lock} a claimant served. A tool's row names no
     * repository, and the previous lock's may be from before the claim.
     */
    private static Map<Coordinate, String> trusted(Map<Coordinate, String> known, Lockfile lock, RepoGroup repos) {
        Map<Coordinate, String> out = new LinkedHashMap<>(known);
        out.keySet().removeIf(repos::claimed);
        for (Lockfile.Artifact a : lock.artifacts()) {
            String checksum = a.checksum();
            if (checksum == null || a.pomOnly() || !repos.claimed(a.coordinate())) continue;
            if (repos.answersFrom(a.source(), a.coordinate())) out.put(a.coordinate(), hex(checksum));
        }
        return out;
    }

    private static String hex(String checksum) {
        return checksum.startsWith("sha256:") ? checksum.substring("sha256:".length()) : checksum;
    }

    /**
     * The extras a closure's worker finds the store's mirrors under ({@code lock-closure-held.0},
     * {@code .1}, …): its resolver reads them after the seed, so the parents, BOMs and runtime POMs
     * the lock's own resolve just fetched are not fetched again, one request at a time. Quarkus's
     * deployment closure of quarkus-getting-started is 518 files, 450 of them already in the store
     * when it was asked, most of those not in the seed (every pinned file, but no parent or BOM).
     */
    static final String HELD_EXTRA = "lock-closure-held";

    /** The row of {@code lock} that answers {@code closure} for the module's current inputs; none is a stale lock. */
    private static ToolEntry requireRow(
            PluginContributions.LockClosureDep closure, Path lockDir, Path moduleDir, Lockfile lock)
            throws IOException {
        // Found by closure and module: whether the row is still the answer is the lock's freshness
        // to judge before a build starts, not the build's to recompute under its variant.
        ToolEntry row =
                ToolEntry.resolvedIn(lock.tools(), closure.resolvedBy(), LockClosureInputs.module(lockDir, moduleDir));
        if (row == null) {
            throw new IOException(
                    "jk-lock.toml has no " + closure.resolvedBy() + " entries for this module; run jk lock");
        }
        return row;
    }

    /**
     * Every digest {@code lock} and {@code previous} already pin, by coordinate: the {@code
     * artifact} rows' checksums, the tools' single-artifact rows and the files of every resolved
     * row. A closure file one of them names keeps that digest and is not downloaded to learn it.
     */
    private static Map<Coordinate, String> knownDigests(Lockfile lock, @Nullable Lockfile previous) {
        Map<Coordinate, String> out = new LinkedHashMap<>();
        for (Lockfile source : previous == null ? List.of(lock) : List.of(lock, previous)) {
            for (Lockfile.Artifact a : source.artifacts()) {
                String checksum = a.checksum();
                if (checksum == null || a.pomOnly()) continue;
                out.putIfAbsent(a.coordinate(), hex(checksum));
            }
            for (ToolEntry row : source.tools()) {
                if (row.isResolved()) {
                    row.files().forEach(out::putIfAbsent);
                } else if (row.checksum() != null && row.url() == null && !row.isClosure()) {
                    String hex = row.sha256Hex(row.classifier());
                    if (hex != null) out.putIfAbsent(row.root(), hex);
                }
            }
        }
        return out;
    }

    /**
     * Each answered file to its digest: the one {@code known} pins; else, when the plugin's
     * resolver holds the bytes under {@code held} (its private repository, or the seed), their
     * digest, the bytes taken into the store so neither the sync nor a build downloads them again;
     * else the bytes', fetched all at once from {@code repos} and declared on the run's board.
     */
    static Map<Coordinate, String> digests(
            Map<Coordinate, @Nullable Path> files,
            Map<Coordinate, String> known,
            RepoGroup repos,
            Cas cas,
            List<Path> held)
            throws IOException, InterruptedException {
        Map<Coordinate, String> out = new LinkedHashMap<>();
        List<Coordinate> toFetch = new ArrayList<>();
        for (Map.Entry<Coordinate, @Nullable Path> file : files.entrySet()) {
            Coordinate coord = file.getKey();
            String hex = known.get(coord);
            Path bytes = file.getValue();
            if (hex == null && bytes != null && within(bytes, held)) {
                hex = cas.putFile(bytes).sha256();
                known.put(coord, hex);
            }
            if (hex != null) {
                out.put(coord, hex);
            } else {
                toFetch.add(coord);
            }
        }
        if (toFetch.isEmpty()) return out;
        List<Optional<RepoGroup.RepoFetched>> fetched = ArtifactFanOut.artifacts(repos, toFetch);
        for (int i = 0; i < toFetch.size(); i++) {
            Coordinate file = toFetch.get(i);
            RepoGroup.RepoFetched hit = fetched.get(i)
                    .orElseThrow(() -> new IOException("lock closure file " + file + " not found in any repo"));
            out.put(file, hit.fetched().sha256());
            known.put(file, hit.fetched().sha256());
        }
        return out;
    }

    /**
     * True when {@code file} is a regular file — not a link — whose real path is under the real path
     * of one of {@code roots}: the bytes the plugin's resolver wrote there, and nothing a link or a
     * {@code ..} reaches elsewhere on the machine.
     */
    static boolean within(Path file, List<Path> roots) {
        try {
            if (!Files.isRegularFile(file, LinkOption.NOFOLLOW_LINKS)) return false;
            Path real = file.toRealPath();
            for (Path root : roots) {
                if (Files.isDirectory(root) && real.startsWith(root.toRealPath())) return true;
            }
            return false;
        } catch (IOException e) {
            return false;
        }
    }

    /** One closure about to be asked for, with what asking reads. */
    private record Asking(
            PluginContributions.LockClosureDep closure,
            JkBuild build,
            Path dir,
            Lockfile lock,
            Lockfile view,
            Map<Coordinate, String> known,
            RepoGroup repos) {}

    /**
     * Ask the plugin's worker for {@code closure}'s files: a {@code lock-closure} spec carrying the
     * module as {@code lock} resolves it — its production and test entries, its step tools, its
     * routed repositories and its JDK — over an empty classes directory, since nothing is compiled
     * yet, with what the store already holds of the closure as its {@linkplain #seed repository}.
     * Each {@code pin} reply is one file; answers each with its {@linkplain #digests digest}.
     */
    private static Map<Coordinate, String> ask(
            Asking asking,
            Cas cas,
            Asker asker,
            @Nullable Path javaHome,
            boolean offline,
            LockPipeline.Progress progress) {
        PluginContributions.LockClosureDep closure = asking.closure();
        JkBuild build = asking.build();
        Path dir = asking.dir();
        Lockfile view = asking.view();
        RepoGroup repos = asking.repos();
        String plugin = closure.manifest().id();
        ActivePlugin active = ActivePlugins.of(build, dir).stream()
                .filter(a -> a.manifest().id().equals(plugin))
                .findFirst()
                .orElseThrow(() ->
                        new IllegalStateException(closure.resolvedBy() + ": plugin " + plugin + " is not active"));
        Path scratch = null;
        Path spec = null;
        Path seed = null;
        Path views = null;
        Map<Coordinate, String> known = trusted(asking.known(), asking.lock(), repos);
        try {
            scratch = HostTemp.directory("lock-closure");
            seed = seed(view, known, cas, repos);
            Path classes = Files.createDirectories(scratch.resolve("classes"));
            SpecWriter writer = new SpecWriter()
                    .op(PluginProtocol.OP_LOCK_CLOSURE, closure.name(), plugin)
                    .configValues(active.config().values())
                    .project(PluginBuild.facts(build, build.mainClass()))
                    .layout(classes, dir, scratch)
                    .javaHome(javaHome != null ? javaHome : JavaHomes.resolveJavaHome(dir));
            // Said only when the network is allowed: no line reads back as offline, as before.
            if (!offline) writer.offline(false);
            for (var e : PluginBuild.lockedEntries(cas, view, build, dir, false)) {
                writer.entry(e.fileName(), e.jar(), e.snapshot(), e.container(), e.group(), e.artifact(), e.version());
            }
            for (var e : PluginBuild.lockedEntries(cas, view, build, dir, true)) {
                writer.testEntry(
                        e.fileName(), e.jar(), e.snapshot(), e.container(), e.group(), e.artifact(), e.version());
            }
            for (var tool : PluginBuild.stepTools(build, dir, cas, asking.lock(), view, repos)
                    .entrySet()) {
                writer.extra(tool.getKey(), tool.getValue());
            }
            writer.extra(extraName(closure.name()), seed);
            views = Files.createTempDirectory(ToolClosures.root(cas), ".held-");
            List<Path> mirrors = held(cas, repos, views);
            for (int i = 0; i < mirrors.size(); i++) writer.extra(HELD_EXTRA + "." + i, mirrors.get(i));
            for (var route : PluginRepositories.of(repos, CentralMirror.standard()::route)
                    .routes()) {
                writer.repository(route);
            }
            spec = writer.writeTempSpec();
            Map<Coordinate, @Nullable Path> files = new LinkedHashMap<>();
            String module = build.project().name();
            for (String line : asker.ask(
                    active,
                    spec,
                    progress::label,
                    reply -> forwardDiagnostic(progress, dir, module, plugin, closure.resolvedBy(), reply))) {
                if (PluginProtocol.PIN.equals(Jsonl.str(line, PluginProtocol.T))) {
                    String held = Jsonl.str(line, "path");
                    files.put(
                            Coordinate.parse(Objects.requireNonNull(Jsonl.str(line, "coordinate"), "pin.coordinate")),
                            held == null ? null : Path.of(held));
                }
            }
            // While the worker's scratch is still on disk: the bytes its resolver downloaded there,
            // or read from the seed or the store's mirrors.
            List<Path> read = new ArrayList<>(List.of(scratch, seed));
            read.addAll(mirrors);
            Map<Coordinate, String> out = digests(files, known, repos, cas, read);
            asking.known().putAll(out);
            return out;
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            throw new IllegalStateException(closure.resolvedBy() + ": " + e.getMessage(), e);
        } finally {
            try {
                if (spec != null) Files.deleteIfExists(spec);
                if (scratch != null) PathUtil.deleteRecursively(scratch);
                if (seed != null) PathUtil.deleteRecursively(seed);
                if (views != null) PathUtil.deleteRecursively(views);
            } catch (IOException cleanup) {
                Log.debug("lock closure: scratch cleanup", cleanup);
            }
        }
    }

    /**
     * One {@code diagnostic} reply from the worker asked for the closure {@code resolvedBy} names
     * ({@code <plugin>/<closure>}, {@code plugin} being its plugin's id), said as a step's is: a
     * {@linkplain PlannerPlugin#sayNotice notice} is a run notice naming the module and {@code lock
     * <plugin>}; any other severity is the lock's warning under {@code lock <plugin>/<closure>}. A
     * notice names the plugin, not the closure, because one plugin's closures often say the same
     * thing (an artifact both leave out of the application), and the user hears it once. The closure
     * resolved, so even an {@code error} the plugin reported fails nothing here.
     */
    static void forwardDiagnostic(
            LockPipeline.Progress progress, Path dir, String module, String plugin, String resolvedBy, String line) {
        if (PlannerPlugin.sayNotice(dir, module, "lock " + plugin, line)) return;
        progress.warn("lock " + resolvedBy, PlannerPlugin.diagnosticText(line));
    }

    /** {@code lock} as the module at {@code dir} reads it: a member's partition, the root's own. */
    private static Lockfile view(Lockfile lock, Path lockDir, Path dir) {
        return dir.equals(lockDir)
                ? lock
                : lock.forMember(lockDir.relativize(dir).toString().replace('\\', '/'));
    }
}
