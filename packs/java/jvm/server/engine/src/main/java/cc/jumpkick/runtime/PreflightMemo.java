// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.BuildLogicToml;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.git.GitFetcher;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.StatIdentity;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.InputTrees;
import cc.jumpkick.layout.ModuleLayoutPlugins;
import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.BuildIdentity;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.runtime.base.CompileSupport;
import cc.jumpkick.runtime.base.Perf;
import cc.jumpkick.task.ActionCache;
import cc.jumpkick.task.EnvKeyText;
import cc.jumpkick.task.FileHashMemo;
import cc.jumpkick.task.KeyAudit;
import cc.jumpkick.task.LockSlice;
import cc.jumpkick.task.ModuleEnvKeys;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.nio.file.attribute.FileTime;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Machine-local preflight memos: dirty-set, graph structure, and plan shape. Written under
 * {@code <entry>/target/.jk/preflight/} and dual-written to {@code ~/.jk/cache/projects/<id>/preflight/}
 * so {@code jk clean} does not erase input fingerprints. Never git-committed; miss or corrupt →
 * full recompute (fail-open); an input that will not read is an {@link Uncertain} fingerprint,
 * which schedules the module and names the file.
 *
 * <p>Module fingerprints cover every file under {@code src}/{@code test}/suite resource dirs
 * (resources included) and every root the manifest declares beyond them; dirty rows are stored
 * with fingerprints captured at preflight time, never post-build.
 */
public final class PreflightMemo {

    static final int SCHEMA = 1;
    private static final String DIRTY_FILE = "dirty-memo.txt";
    private static final String GRAPH_FILE = "graph-memo.txt";

    /**
     * Serialize shape-memo upserts per entry directory. Parallel prepare races
     * read-modify-write on a single file; last writer must not drop peer modules' rows. Striped,
     * not keyed: a clear-on-overflow map could invalidate a monitor a peer was holding —
     * reintroducing exactly the dropped-rows race this exists to stop.
     */
    private static final Object[] SHAPE_LOCKS = new Object[64];

    static {
        for (int i = 0; i < SHAPE_LOCKS.length; i++) SHAPE_LOCKS[i] = new Object();
    }

    private PreflightMemo() {}

    /** A preflight fingerprint: the digest of what was read, or the input that could not be. */
    public sealed interface Fingerprint permits Known, Uncertain {}

    /** The digest of a module's inputs, or of a structure or shape key. */
    public record Known(String hex) implements Fingerprint {}

    /**
     * The preflight could not read {@code input}, so no memo can vouch for what depends on it.
     * The module is scheduled and {@code jk explain} says why — rather than a random digest that
     * forced the same rebuild while looking like an input change.
     */
    public record Uncertain(Path input, String cause) implements Fingerprint {
        public String reason() {
            return "the preflight could not read " + input + " (" + cause + ")";
        }
    }

    /** The one file read the fingerprints depend on; carries the path so an Uncertain can name it. */
    private static final class UnreadableInput extends IOException {
        private final Path input;

        UnreadableInput(Path input, IOException cause) {
            super(cause.getMessage(), cause);
            this.input = input;
        }
    }

    private static Uncertain uncertain(Path fallback, Exception e) {
        if (e instanceof UnreadableInput u) return new Uncertain(u.input, describe(u.getCause()));
        if (e instanceof MemoInputs.DirectoryLink d) return new Uncertain(d.link, MemoInputs.DIRECTORY_LINK);
        return new Uncertain(fallback, describe(e));
    }

    private static String describe(@Nullable Throwable t) {
        if (t == null) return "unknown";
        String msg = t.getMessage();
        return t.getClass().getSimpleName() + (msg == null || msg.isBlank() ? "" : ": " + msg);
    }

    /**
     * What the preflight could fingerprint and what it could not, keyed by normalized module dir.
     * A module in {@link #uncertain} has no entry in {@link #fingerprints}.
     */
    public record Snapshot(Map<Path, String> fingerprints, Map<Path, Uncertain> uncertain) {
        public Snapshot {
            fingerprints = fingerprints == null ? Map.of() : Map.copyOf(fingerprints);
            uncertain = uncertain == null ? Map.of() : Map.copyOf(uncertain);
        }
    }

    public static Path memoFile(Path entryDir) {
        return entryDir.resolve(BuildLayout.TARGET)
                .resolve(".jk")
                .resolve("preflight")
                .resolve(DIRTY_FILE);
    }

    public static Path graphMemoFile(Path entryDir) {
        return entryDir.resolve(BuildLayout.TARGET)
                .resolve(".jk")
                .resolve("preflight")
                .resolve(GRAPH_FILE);
    }

    static Path durablePreflightDir(Path entryDir) {
        String key = workspaceKey(entryDir);
        return CacheTree.PROJECTS.under(JkDirs.cache()).resolve(key).resolve("preflight");
    }

    static String workspaceKey(Path entryDir) {
        Path p = entryDir.toAbsolutePath().normalize();
        try {
            if (Files.exists(p)) p = p.toRealPath();
        } catch (IOException ignored) {
            // keep normalized absolute path
        }
        return Hashing.sha256Hex(p.toString()).substring(0, 16);
    }

    // Dirty set (layer C)

    /**
     * A memo hit: input-dirty modules, validated fingerprints, and modules whose inputs still match
     * but required PACKAGE outputs are missing (restore from action cache — not a full rebuild).
     */
    public record DirtyMemo(Set<Path> dirty, Map<Path, String> fingerprints, Set<Path> restoreNeeded) {
        public DirtyMemo {
            dirty = dirty == null ? Set.of() : Set.copyOf(dirty);
            fingerprints = fingerprints == null ? Map.of() : Map.copyOf(fingerprints);
            restoreNeeded = restoreNeeded == null ? Set.of() : Set.copyOf(restoreNeeded);
        }

        /** Input-dirty only ({@code restoreNeeded} empty). */
        public DirtyMemo(Set<Path> dirty, Map<Path, String> fingerprints) {
            this(dirty, fingerprints, Set.of());
        }
    }

    /** The memo of a build with no {@code --profile}. */
    public static Optional<DirtyMemo> tryLoadDirty(Path entryDir, BuildGraph.Result graph, boolean skipTests) {
        return tryLoadDirty(entryDir, graph, skipTests, null);
    }

    /**
     * The memo stored under {@code profile}, or empty. A profile's javac args key every compile
     * step, so a memo certified clean under one profile says nothing about a build under another:
     * the header names the profile and a different one is a miss.
     */
    public static Optional<DirtyMemo> tryLoadDirty(
            Path entryDir, BuildGraph.Result graph, boolean skipTests, @Nullable String profile) {
        return tryLoadDirty(entryDir, graph, skipTests, profile, null);
    }

    /**
     * As above with the action cache the build restores from, so a module's classes tree is held
     * against the compile record it came from and not judged present by any one class file.
     */
    public static Optional<DirtyMemo> tryLoadDirty(
            Path entryDir,
            BuildGraph.Result graph,
            boolean skipTests,
            @Nullable String profile,
            @Nullable ActionCache actionCache) {
        return load(entryDir, graph, skipTests, profile, actionCache, false)
                .filter(p -> p.changed().isEmpty())
                .map(p -> new DirtyMemo(p.dirty(), p.fingerprints(), p.restoreNeeded()));
    }

    /**
     * The memo with the modules whose own inputs moved set aside ({@link PreflightPartial#changed})
     * rather than missed; empty for any other kind of miss.
     */
    public static Optional<PreflightPartial> tryLoadPartial(
            Path entryDir,
            BuildGraph.Result graph,
            boolean skipTests,
            @Nullable String profile,
            @Nullable ActionCache actionCache) {
        return load(entryDir, graph, skipTests, profile, actionCache, true);
    }

    private static Optional<PreflightPartial> load(
            Path entryDir,
            BuildGraph.Result graph,
            boolean skipTests,
            @Nullable String profile,
            @Nullable ActionCache actionCache,
            boolean allowChanged) {
        Path file = DirtyMemoVariants.resolve(entryDir, graph, skipTests, profile);
        if (file == null || !Files.isRegularFile(file)) return Optional.empty();
        try {
            List<String> lines = Files.readAllLines(file, StandardCharsets.UTF_8);
            if (lines.isEmpty() || !lines.getFirst().startsWith("schema=" + SCHEMA)) return Optional.empty();
            Optional<MemoFile> parsed = MemoFile.parse(lines);
            if (parsed.isEmpty()) return Optional.empty();
            MemoFile memo = parsed.get();
            String wantJdk = MemoInputs.jdkReleaseToken(entryDir, graph);
            if (headerMisses(memo, skipTests, profile, wantJdk)) return Optional.empty();
            Map<String, MemoRow> rows = memo.rows();

            Path root = entryDir.toAbsolutePath().normalize();
            List<BuildGraph.BuildUnit> units = graph.topoOrder();
            if (units.size() != rows.size()) return miss("row-count", "units", units.size(), "rows", rows.size());

            Set<Path> dirty = new LinkedHashSet<>();
            Set<Path> restoreNeeded = new LinkedHashSet<>();
            Set<Path> changed = new LinkedHashSet<>();
            Map<Path, String> fps = new LinkedHashMap<>();
            Set<String> seen = new LinkedHashSet<>();
            Map<Path, String> saltByRoot = new LinkedHashMap<>();
            Map<Path, Fingerprint> current = ModuleFingerprints.all(units, skipTests, saltByRoot);
            Map<Path, String> currentHex = new LinkedHashMap<>();
            for (var e : current.entrySet()) {
                if (e.getValue() instanceof Known k) currentHex.put(e.getKey(), k.hex());
            }
            for (BuildGraph.BuildUnit u : units) {
                Path dir = u.dir().toAbsolutePath().normalize();
                String rel = relKey(root, dir);
                MemoRow row = rows.get(rel);
                if (row == null) return miss("no-row", "module", rel);
                // The same salt the stored rows carry: a guarded workspace's rows never matched a
                // bare recomputation, so its memo missed on every build.
                Fingerprint now = Objects.requireNonNull(current.get(dir));
                if (!(now instanceof Known known)) {
                    return miss("unreadable-input", "module", rel, "cause", now);
                }
                if (!row.fp().equals(known.hex())) {
                    // A source, manifest, or root-guard change can move a downstream classpath:
                    // either the whole memo misses, or the module is set aside for the caller to
                    // forecast with everything downstream of it.
                    if (!allowChanged)
                        return miss("fingerprint", "module", rel, "stored", row.fp(), "now", known.hex());
                    changed.add(dir);
                    fps.put(dir, known.hex());
                    seen.add(rel);
                    continue;
                }
                String logic = MemoInputs.logicToken(dir, root, u.manifest(), currentHex);
                if (logic == null) return miss("unreadable-logic", "module", rel);
                seen.add(rel);
                fps.put(dir, row.fp());
                if (!logic.equals(row.logic()) || row.dirty() || BuildLogicScripts.anyAlways(dir)) {
                    // Scripts, member rules, and a root anchor's checkout scope schedule this
                    // module alone. A build-logic step is bookkeeping, so the dirty bit is what
                    // puts the anchor on the plan.
                    dirty.add(dir);
                } else if (ModuleOutputs.packageOutputsMissing(root, dir, u.manifest(), actionCache)
                        || (!skipTests
                                && ModuleOutputs.testViewMissing(
                                        BuildLayout.of(root, dir, u.manifest()),
                                        u.manifest(),
                                        dir,
                                        () -> ModuleOutputs.hasSelectedTestSources(u.manifest(), dir)))) {
                    // Inputs still match — missing jars, classes or the test view a tests-enabled
                    // build leaves need an action-cache restore, not a memo miss that forces a
                    // full TaskForecaster rebuild wall.
                    restoreNeeded.add(dir);
                }
            }
            if (!seen.equals(rows.keySet())) return miss("row-set");
            return Optional.of(new PreflightPartial(changed, dirty, fps, restoreNeeded));
        } catch (IOException e) {
            // The memo itself would not read: not a miss to hide. Every module takes the walk.
            Log.warn(
                    "jk: preflight memo unreadable — every module is checked against the action cache instead",
                    "memo",
                    file,
                    "cause",
                    describe(e));
            return Optional.empty();
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (RuntimeException e) {
            Log.debug("tryLoadDirty: memo miss", e);
            return Optional.empty();
        }
    }

    /**
     * Per-module fingerprints captured now. Callers snapshot BEFORE forecasting or building and
     * hand {@link Snapshot#fingerprints} to {@link #storeDirty}: a store must never fingerprint
     * post-build, or a mid-build edit is recorded as clean and never rebuilt. A module whose
     * inputs would not read lands in {@link Snapshot#uncertain} instead.
     */
    public static Snapshot snapshotFingerprints(BuildGraph.Result graph, boolean skipTests) {
        return ModuleFingerprints.snapshot(graph, skipTests);
    }

    /**
     * The guard salt for the workspace root owning {@code dir}, computed once per root and
     * remembered in {@code saltByRoot}. Store and load must call this the same way, or a
     * module's stored row can never match its recomputation.
     */
    /** Store the memo of a build with no {@code --profile}. */
    public static void storeDirty(
            Path entryDir,
            BuildGraph.Result graph,
            boolean skipTests,
            Set<Path> dirty,
            Map<Path, String> fingerprints) {
        storeDirty(entryDir, graph, skipTests, null, dirty, fingerprints);
    }

    /** Store the memo under {@code profile}; {@link #tryLoadDirty} hands it back only to that profile. */
    public static void storeDirty(
            Path entryDir,
            BuildGraph.Result graph,
            boolean skipTests,
            @Nullable String profile,
            Set<Path> dirty,
            Map<Path, String> fingerprints) {
        try {
            Path root = entryDir.toAbsolutePath().normalize();
            StringBuilder sb = new StringBuilder();
            sb.append("schema=").append(SCHEMA).append('\n');
            sb.append("cacheKeyVersion=")
                    .append(BuildIdentity.cacheKeyVersion())
                    .append('\n');
            sb.append("producer=").append(BuildIdentity.keyId()).append('\n');
            sb.append("skipTests=").append(skipTests ? "1" : "0").append('\n');
            sb.append("fpMode=").append(fingerprintMode()).append('\n');
            sb.append("profile=").append(profileHeader(profile)).append('\n');
            sb.append("snapshot=").append(snapshotHeader()).append('\n');
            String jdk = MemoInputs.jdkReleaseToken(entryDir, graph);
            if (jdk == null) {
                Log.debug("storeDirty: not stored, the resolved JDK could not be read");
                return;
            }
            sb.append("selection=").append(MemoInputs.selectionHeader()).append('\n');
            sb.append("jdkRelease=").append(jdk).append('\n');
            Set<Path> dirtyNorm = new LinkedHashSet<>();
            for (Path d : dirty) dirtyNorm.add(d.toAbsolutePath().normalize());
            for (BuildGraph.BuildUnit u : graph.topoOrder()) {
                Path dir = u.dir().toAbsolutePath().normalize();
                String fp = fingerprints.get(dir);
                if (fp == null) {
                    // The graph drifted from the snapshot, or an input the preflight could not
                    // read left this module without a fingerprint: a memo cannot vouch for it.
                    Log.debug("storeDirty: not stored, no fingerprint for a unit", "unit", dir);
                    return;
                }
                String logic = MemoInputs.logicToken(dir, root, u.manifest(), fingerprints);
                if (logic == null) {
                    Log.debug("storeDirty: not stored, logic inputs unreadable", "unit", dir);
                    return;
                }
                sb.append(relKey(root, dir))
                        .append('\t')
                        .append(fp)
                        .append('\t')
                        .append(dirtyNorm.contains(dir) ? "1" : "0")
                        .append('\t')
                        .append(logic)
                        .append('\n');
            }
            String body = sb.toString();
            // Dual-write: durable cache survives jk clean; in-tree copy stays for local inspection.
            Path durable = DirtyMemoVariants.file(entryDir, graph, skipTests, profile);
            Files.createDirectories(durable.getParent());
            if (!AtomicWrites.replaceIfChanged(durable, body))
                Files.setLastModifiedTime(durable, FileTime.fromMillis(Clock.SYSTEM.millis()));
            DirtyMemoVariants.prune(entryDir);
            writeInTree(memoFile(entryDir), entryDir, body);
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (Exception e) {
            // fail-open
            Log.debug("storeDirty: fail-open", e);
        }
    }

    /** As {@link DirtyMemoVariants#markDirty}: every memo of {@code entryDir} schedules {@code dirs}. */
    public static void markDirty(Path entryDir, Set<Path> dirs) {
        DirtyMemoVariants.markDirty(entryDir, dirs);
    }

    /**
     * The header's spelling of whether the session is a snapshot: {@code 0} under {@code jk release}
     * and {@code jk publish}, else {@code 1}. A release packages plain-version jars, so a clean claim
     * a snapshot makes says nothing of a release, nor the reverse.
     */
    static String snapshotHeader() {
        return SnapshotQualifier.active() ? "1" : "0";
    }

    /** The header's spelling of a request profile: its name, or empty for the default build. */
    static String profileHeader(@Nullable String profile) {
        return profile == null ? "" : profile.strip();
    }

    /**
     * In-tree copy, written only while {@code target/} is alive. Memo stores run after the
     * plan's terminal event reaches the client, so a fast follow-up {@code jk clean [-F]}
     * can wipe target in the gap — recreating {@code target/.jk} here resurrected the dir the
     * clean just removed AND left a memo claiming outputs that no longer exist. The
     * durable copy is authoritative; the in-tree copy is inspection-only.
     */
    private static void writeInTree(Path file, Path entryDir, String body) throws IOException {
        if (!Files.isDirectory(entryDir.resolve(BuildLayout.TARGET))) return;
        Files.createDirectories(file.getParent());
        AtomicWrites.replaceIfChanged(file, body);
    }

    // Graph structure (layer A) + rebuild without WorkspaceLoader

    /**
     * Store graph snapshot: ordered units (rel, coord, origin) + prereq edges ({@code edge}) and
     * test edges ({@code test}). Structure key is membership + per-unit toml/lock digests (not
     * edges — edges are implied by manifests).
     */
    public static void storeGraph(Path entryDir, BuildGraph.Result graph) {
        if (graph == null || graph.hasErrors() || graph.topoOrder().isEmpty()) return;
        try {
            Path root = entryDir.toAbsolutePath().normalize();
            Path file = graphMemoFile(entryDir);
            // Same clean-race guard as the dirty memo: never resurrect target/.
            if (!Files.isDirectory(entryDir.resolve(BuildLayout.TARGET))) return;
            Files.createDirectories(file.getParent());
            List<Path> unitDirs = new ArrayList<>();
            for (BuildGraph.BuildUnit u : graph.topoOrder()) {
                unitDirs.add(u.dir().toAbsolutePath().normalize());
            }
            StringBuilder sb = new StringBuilder();
            sb.append("schema=").append(SCHEMA).append('\n');
            sb.append("cacheKeyVersion=")
                    .append(BuildIdentity.cacheKeyVersion())
                    .append('\n');
            if (!(structureFingerprint(entryDir, unitDirs) instanceof Known structure)) return;
            sb.append("structure=").append(structure.hex()).append('\n');
            for (BuildGraph.BuildUnit u : graph.topoOrder()) {
                Path dir = u.dir().toAbsolutePath().normalize();
                sb.append("unit\t")
                        .append(relKey(root, dir))
                        .append('\t')
                        .append(u.coord())
                        .append('\t')
                        .append(u.origin().name())
                        .append('\n');
            }
            GraphMemoEdges.append(sb, "edge", root, graph.edges());
            GraphMemoEdges.append(sb, "test", root, graph.testEdges());
            AtomicWrites.replaceIfChanged(file, sb.toString());
        } catch (Exception e) {
            // fail-open
            Log.debug("storeGraph: fail-open", e);
        }
    }

    /**
     * Rebuild {@link BuildGraph.Result} from the graph memo without {@code WorkspaceLoader}.
     * Validates structure fingerprint against current toml/lock files, then re-parses each unit's
     * manifest. Miss → empty.
     */
    public static Optional<BuildGraph.Result> tryLoadGraph(Path entryDir) {
        Path file = graphMemoFile(entryDir);
        if (!Files.isRegularFile(file)) return Optional.empty();
        try {
            List<String> lines = Files.readAllLines(file, StandardCharsets.UTF_8);
            if (lines.isEmpty() || !lines.getFirst().startsWith("schema=" + SCHEMA)) return Optional.empty();
            String gotVersion = null;
            String gotStruct = null;
            List<UnitLine> units = new ArrayList<>();
            Map<String, Set<String>> edgeRels = new LinkedHashMap<>();
            Map<String, Set<String>> testRels = new LinkedHashMap<>();
            for (String line : lines) {
                if (line.isBlank() || line.startsWith("#") || line.startsWith("schema=")) continue;
                if (line.startsWith("cacheKeyVersion=")) {
                    gotVersion = line.substring("cacheKeyVersion=".length());
                    continue;
                }
                if (line.startsWith("structure=")) {
                    gotStruct = line.substring("structure=".length());
                    continue;
                }
                if (line.startsWith("unit\t")) {
                    String[] p = line.split("\t", 4);
                    if (p.length < 3) return Optional.empty();
                    String origin = p.length >= 4 ? p[3] : BuildGraph.Origin.MODULE.name();
                    units.add(new UnitLine(p[1], p[2], origin));
                    edgeRels.putIfAbsent(p[1], new LinkedHashSet<>());
                    continue;
                }
                if (line.startsWith("edge\t") || line.startsWith("test\t")) {
                    String[] p = line.split("\t", 3);
                    if (p.length != 3) return Optional.empty();
                    (p[0].equals("edge") ? edgeRels : testRels)
                            .computeIfAbsent(p[1], k -> new LinkedHashSet<>())
                            .add(p[2]);
                }
            }
            if (!BuildIdentity.cacheKeyVersion().equals(gotVersion) || gotStruct == null || units.isEmpty()) {
                return Optional.empty();
            }

            Path root = entryDir.toAbsolutePath().normalize();
            List<Path> unitDirs = new ArrayList<>();
            for (UnitLine u : units) {
                Path dir = absFromRel(root, u.rel());
                if (!Files.isRegularFile(ManifestPaths.manifestIn(dir))) return Optional.empty();
                unitDirs.add(dir);
            }
            if (!(structureFingerprint(entryDir, unitDirs) instanceof Known structure)
                    || !gotStruct.equals(structure.hex())) return Optional.empty();

            // Rebuild units by re-parsing manifests (no WorkspaceLoader membership walk).
            List<BuildGraph.BuildUnit> topo = new ArrayList<>();
            Map<Path, Set<Path>> edges = new LinkedHashMap<>();
            Map<String, Path> dirByRel = new LinkedHashMap<>();
            for (int i = 0; i < units.size(); i++) {
                UnitLine ul = units.get(i);
                Path dir = unitDirs.get(i);
                dirByRel.put(ul.rel(), dir);
                JkBuild manifest = JkBuildParser.parse(ManifestPaths.manifestIn(dir));
                String coord =
                        manifest.project().group() + ":" + manifest.project().name();
                if (!coord.equals(ul.coord())) return Optional.empty(); // identity drift
                BuildGraph.Origin origin;
                try {
                    origin = BuildGraph.Origin.valueOf(ul.origin());
                } catch (IllegalArgumentException e) {
                    origin = BuildGraph.Origin.MODULE;
                }
                topo.add(new BuildGraph.BuildUnit(dir, manifest, coord, origin));
                edges.put(dir, new LinkedHashSet<>());
            }
            Map<Path, Set<Path>> testEdges = new LinkedHashMap<>();
            if (!GraphMemoEdges.resolve(edgeRels, dirByRel, edges)
                    || !GraphMemoEdges.resolve(testRels, dirByRel, testEdges)) {
                return Optional.empty();
            }
            return Optional.of(new BuildGraph.Result(
                    List.copyOf(topo), Map.copyOf(edges), Map.copyOf(testEdges), List.of(), true));
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (Exception e) {
            return Optional.empty();
        }
    }

    /**
     * Structure key: entry {@code jk.toml}/{@code jk-lock.toml} and the expanded module list
     * (workspace membership) + ordered unit
     * dirs with each module's toml/lock digests. Entry root is always included so dropping a module
     * from {@code [workspace].members} invalidates even when the unit folder still exists. Edges are
     * not hashed (derived from manifests when tomls are unchanged).
     */
    static Fingerprint structureFingerprint(Path entryDir, List<Path> unitDirs) {
        try {
            MessageDigest md = Hashing.newSha256();
            Path root = entryDir.toAbsolutePath().normalize();
            // Always pin the entry manifest (workspace module list lives here). Whether the root
            // itself is a buildable unit depends on it having sources, not on any toml — pin that
            // too, or a root that grows src/ keeps hitting a graph memo without a root unit.
            feed(md, "entry");
            feed(md, "rootSources=" + (CompileSupport.hasSources(root) ? "1" : "0"));
            feed(md, "logic=" + (BuildLogicToml.resolve(root).isPresent() ? "1" : "0"));
            feedFile(md, GuardsPresence.rulesFile(root));
            // A root guard script and guards switched on by a member's src/guard suite both give the
            // root its after-every-member edges; neither edits a manifest.
            feed(md, "guardScript=" + (BuildLogicToml.hasStem(root, "guard") ? "1" : "0"));
            feed(md, "guards=" + (PlannerGuards.enabledAt(root) ? "1" : "0"));
            feedFile(md, ManifestPaths.manifestIn(root));
            // The manifest's bytes pin a literal module list; a glob's members are what it expands
            // to now, so a new member directory under `libs/*` moves the key without any edit.
            for (Path member : WorkspaceModules.memberDirs(root)) feed(md, "member=" + relKey(root, member));
            Path rootLock = LockPaths.lockFile(root).toAbsolutePath().normalize();
            feedFile(md, rootLock);
            for (Path dir : unitDirs) {
                Path d = dir.toAbsolutePath().normalize();
                feed(md, relKey(root, d));
                feedFile(md, ManifestPaths.manifestIn(d));
                // Every workspace member resolves to the single root lock — already digested
                // above; re-reading a monorepo-sized lock once per module scaled the key cost by
                // modules × lock size. A marker keeps the structural position; a module
                // with a genuinely distinct lock (standalone unit) still digests its own.
                Path lock = LockPaths.lockFile(d).toAbsolutePath().normalize();
                if (lock.equals(rootLock)) {
                    feed(md, "lock=root");
                } else {
                    feedFile(md, lock);
                }
            }
            return new Known(Hashing.hex(md.digest()));
        } catch (Exception e) {
            return uncertain(entryDir, e);
        }
    }

    /** Convenience: structure fingerprint from a resolved graph. */
    static Fingerprint structureFingerprint(Path entryDir, BuildGraph.Result graph) {
        List<Path> unitDirs = new ArrayList<>();
        for (BuildGraph.BuildUnit u : graph.topoOrder()) {
            unitDirs.add(u.dir().toAbsolutePath().normalize());
        }
        return structureFingerprint(entryDir, unitDirs);
    }

    // Module dirty fingerprint (sources)

    /**
     * Every regular file under the roots the build consumes feeds the digest
     * ({@link ModuleLayoutPlugins#fingerprintRoots}): main sources, main resources, default + named
     * test suites and suite resources, plus the roots the manifest declares outside them —
     * {@code [java.build] extra-src}, {@code [java.test] extra-src}, {@code [java.test] fixtures},
     * plugin-contributed roots.
     */
    static Fingerprint fingerprintModule(Path moduleDir, boolean skipTests) {
        try {
            Path manifest = ManifestPaths.manifestIn(moduleDir);
            JkBuild project = Files.isRegularFile(manifest) ? JkBuildParser.parse(manifest) : null;
            return fingerprintModule(moduleDir, project, skipTests, "");
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (Exception e) {
            return uncertain(moduleDir, e);
        }
    }

    /**
     * Every input the module's steps read, as one digest: its manifest, lock and source trees by
     * content, and, when tests run, every input of its run-tests stamp that is not a file of the
     * tree ({@link TestStampInputs#extras}: environment values, tool identities, the
     * request's JVM flags, worker jars). A memo that vouched for files alone would leave a module
     * whose suite sees a new environment unscheduled, and its stamp never consulted.
     */
    static Fingerprint fingerprintModule(
            Path moduleDir, @Nullable JkBuild project, boolean skipTests, String guardSalt) {
        if (!KeyAudit.on()) return digestModule(moduleDir, project, skipTests, guardSalt);
        Fingerprint[] taken = new Fingerprint[1];
        KeyAudit.Keyed keyed = tokens(moduleDir, project, skipTests, guardSalt, taken);
        // An audited build names what each fingerprint hashed, for the one its memo certifies.
        if (keyed != null) KeyAudit.remember(keyed.key(), keyed.tokens());
        return taken[0];
    }

    /**
     * The module's fingerprint with the lines it hashed as tokens, {@code taken[0]} set to the
     * fingerprint itself: what the key audit holds a certified memo row to. Null when the inputs
     * would not read.
     */
    static KeyAudit.@Nullable Keyed tokens(
            Path moduleDir, @Nullable JkBuild project, boolean skipTests, String guardSalt, Fingerprint[] taken) {
        try {
            KeyAudit.Keyed keyed = KeyAudit.tapped(() -> {
                taken[0] = digestModule(moduleDir, project, skipTests, guardSalt);
                return taken[0] instanceof Known k ? k.hex() : null;
            });
            if (keyed == null) return null;
            // The reads part is a digest of its own: named as one token.
            Map<String, String> tokens = new LinkedHashMap<>(keyed.tokens());
            int at = keyed.key().lastIndexOf(SettledReads.READS);
            if (at >= 0) tokens.put("suite reads", keyed.key().substring(at + SettledReads.READS.length()));
            return new KeyAudit.Keyed(keyed.key(), tokens);
        } catch (Exception e) {
            taken[0] = uncertain(moduleDir, e);
            return null;
        }
    }

    private static Fingerprint digestModule(
            Path moduleDir, @Nullable JkBuild project, boolean skipTests, String guardSalt) {
        try {
            InputTrees.coverModule(moduleDir);
            MessageDigest md = Hashing.newSha256();
            // What the module's outputs are a function of: md less the test run's own inputs (the
            // skip, the selection, the suite's JVM, environment and reads), with the test sources
            // always in. Every verb compiles the same trees from the same sources, so the record
            // of what its outputs were built from (ModuleInputProvenance) names this part, and a
            // jk build accepts the outputs jk install -g left, and the other way round.
            MessageDigest out = Hashing.newSha256();
            feed(md, "skip=" + (skipTests ? "1" : "0"));
            both(md, out, "mode=" + fingerprintMode());
            if (!guardSalt.isEmpty()) both(md, out, guardSalt);
            feedFile(md, out, ManifestPaths.manifestIn(moduleDir));
            Path lockFile = LockPaths.lockFile(moduleDir);
            feedFile(md, lockFile);
            // The outputs part reads the rows this module builds from, not the workspace's whole
            // lock: one member's bump left every other module's outputs "from other inputs".
            raw(out, LockSlice.outputsDigest(moduleDir, project, lockFile));
            // Plugin workers keep jk-plugin.toml at the module root (copied onto the jar root).
            if (PluginModule.isWorker(moduleDir)) {
                feedFile(md, out, moduleDir.resolve(ManifestPaths.PLUGIN_MANIFEST));
            }
            boolean mtimeMode = useMtimeMode();
            // The run's roots into both digests; a run that skips tests reads no test root, so the
            // outputs digest walks every root again, as a run with tests would.
            feedRoots(
                    md,
                    skipTests ? null : out,
                    moduleDir,
                    ModuleLayoutPlugins.fingerprintRoots(moduleDir, skipTests),
                    mtimeMode);
            if (skipTests)
                feedRoots(null, out, moduleDir, ModuleLayoutPlugins.fingerprintRoots(moduleDir, false), mtimeMode);
            feedNodeBuild(md, out, moduleDir);
            if (project != null) feedBuildInfo(md, out, moduleDir, project);
            // What the workers and plugins read of the environment keys a -S build's steps too.
            if (project != null) {
                for (String token : ModuleEnvKeys.module(project, moduleDir)) both(md, out, token);
            }
            List<String> found = new ArrayList<>();
            if (!skipTests && project != null) {
                for (String token : MemoInputs.testInputs(moduleDir, project, found)) feed(md, "test:" + token);
            }
            return new Known(Hashing.hex(md.digest())
                    + OUTPUTS
                    + Hashing.hex(out.digest())
                    + SettledReads.READS
                    + MemoInputs.readsDigest(moduleDir, found));
        } catch (Exception e) {
            return uncertain(moduleDir, e);
        }
    }

    /** Every regular file under {@code roots} into each digest given, by name and content (or stat). */
    private static void feedRoots(
            @Nullable MessageDigest md,
            @Nullable MessageDigest out,
            Path moduleDir,
            List<Path> roots,
            boolean mtimeMode)
            throws IOException {
        for (Path r : roots) {
            if (Files.isRegularFile(r)) {
                Path abs = r.toAbsolutePath().normalize();
                feedFingerprint(md, out, moduleDir, abs, StatIdentity.of(abs), mtimeMode);
                continue;
            }
            if (!Files.isDirectory(r)) continue;
            var snap = InputTrees.of(r);
            if (snap.overflow()) {
                // A file that vanished mid-walk is skipped by the helper; a directory that
                // cannot be opened surfaces as an uncertain fingerprint, which is the honest
                // answer — a fingerprint over a tree with a hole in it would look stable.
                PathUtil.forEachRegularFile(r, new PathUtil.FileVisit() {
                    @Override
                    public void accept(Path file, BasicFileAttributes attrs) throws IOException {
                        Path abs = file.toAbsolutePath().normalize();
                        feedFingerprint(md, out, moduleDir, abs, StatIdentity.of(abs, attrs), mtimeMode);
                    }

                    @Override
                    public void directoryLink(Path link) {
                        throw new MemoInputs.DirectoryLink(link);
                    }
                });
                continue;
            }
            if (!snap.directoryLinks().isEmpty())
                throw new MemoInputs.DirectoryLink(snap.directoryLinks().getFirst());
            for (var ref : snap.files()) {
                feedFingerprint(md, out, moduleDir, ref.path(), ref.identity(), mtimeMode);
            }
        }
    }

    /**
     * Between a module fingerprint's first part and its outputs part, the digest of what its outputs
     * are built from ({@link #outputsPart}); the reads part follows it.
     */
    static final String OUTPUTS = "+out=";

    /**
     * The part of a module fingerprint its outputs are a function of, the same under every verb and
     * test selection; the whole fingerprint when it has no such part.
     */
    public static String outputsPart(String fingerprint) {
        int at = fingerprint.indexOf(OUTPUTS);
        if (at < 0) return fingerprint;
        int end = fingerprint.indexOf(SettledReads.READS, at);
        return fingerprint.substring(at + OUTPUTS.length(), end < 0 ? fingerprint.length() : end);
    }

    /** {@code s} into both digests, named to the key audit once. */
    private static void both(MessageDigest md, MessageDigest out, String s) {
        feed(md, s);
        raw(out, s);
    }

    /**
     * A node build's inputs, when the module has one: its tree as {@code node-build} keys it, the
     * request's framework variables, and whether this run skips it — a skipped run must not leave
     * the module recorded as built from inputs no node step read.
     */
    private static void feedNodeBuild(MessageDigest md, MessageDigest out, Path moduleDir) throws IOException {
        Path nodeDir = NodeShape.scannedNodeDir(moduleDir);
        if (nodeDir == null) return;
        Path outDir = NodeShape.scannedOutputDir(moduleDir);
        List<String> outputs =
                outDir == null ? List.of() : List.of(nodeDir.relativize(outDir).toString());
        // Less the files a node step wrote outside its outputs, as every node key leaves them out: the
        // memo the first build certifies was taken before they existed.
        Map<String, String> tree =
                NodeKeys.withoutWritten(NodeKeys.tree(nodeDir, outputs), NodeKeys.written(moduleDir));
        for (Map.Entry<String, String> e : tree.entrySet()) {
            feed(md, "node:" + e.getKey(), e.getValue());
            raw(out, "node:" + e.getKey());
            raw(out, e.getValue());
        }
        // Sealed as the node keys seal them: the memo sits in the project, readable by anyone who
        // can read the checkout, and holds no digest a guessed value could be checked against.
        EnvKeyText.Sealer sealer = EnvKeyText.sealer();
        for (Map.Entry<String, String> e :
                BuildEnv.nodeFromRequest(BuildEnv.NODE_PREFIXES).entrySet()) {
            both(md, out, "env:" + e.getKey() + "=" + sealer.seal(e.getValue(), EnvKeyText.credential(e.getKey())));
        }
        both(md, out, "skip-node=" + SessionContext.current().skipNode());
    }

    /**
     * What {@code [java.build-info]} writes into the classes tree, when the module declares it: the files
     * as the checkout renders them now (its commit, branch, dirty state, the time they carry). A new
     * commit changes no source, yet the jar must carry it, so a memo that vouched for the files alone
     * would leave the module unscheduled and the old commit in its jar.
     */
    private static void feedBuildInfo(MessageDigest md, MessageDigest out, Path moduleDir, JkBuild project)
            throws IOException {
        BuildBlock.BuildInfo info = project.build().buildInfo();
        if (info == null) return;
        Optional<GitFetcher.Worktree> worktree = PlannerBuildInfo.worktree(moduleDir);
        if (worktree.isEmpty()) {
            both(md, out, "build-info=none");
            return;
        }
        for (Map.Entry<String, byte[]> e : PlannerBuildInfo.render(project, info, worktree.get(), Clock.SYSTEM)
                .entrySet()) {
            String hash = Hashing.sha256Hex(e.getValue());
            feed(md, "build-info:" + e.getKey(), hash);
            raw(out, "build-info:" + e.getKey());
            raw(out, hash);
        }
    }

    /**
     * One byte contract for both walk shapes: the digest must not depend on whether the tree came
     * from a snapshot or a live walk, or a module crossing the retain boundary between runs would
     * rebuild for no input change. Content goes through {@link FileHashMemo}, so a file the memo
     * has already hashed under this stat identity costs a map read: the preflight, the test stamp
     * and the compile keys all read the same sources, and each build reads their bytes once. A
     * file that will not read is an {@link UnreadableInput}, never a constant in the digest.
     */
    private static void feedFingerprint(
            @Nullable MessageDigest md,
            @Nullable MessageDigest out,
            Path moduleDir,
            Path file,
            StatIdentity identity,
            boolean mtimeMode)
            throws IOException {
        String name = moduleDir.relativize(file).toString().replace('\\', '/');
        String value;
        if (mtimeMode) {
            value = identity.encode();
        } else {
            try {
                value = FileHashMemo.contentHash(file, identity);
            } catch (IOException e) {
                throw new UnreadableInput(file, e);
            }
        }
        if (md != null) feed(md, name, value);
        if (out != null) {
            raw(out, name);
            raw(out, value);
        }
    }

    static String fingerprintMode() {
        return useMtimeMode() ? "mtime" : "content";
    }

    static boolean useMtimeMode() {
        return EnvValues.bool(ProcessEnv::get, "JK_PREFLIGHT_MEMO_MTIME").orElse(false);
    }

    private static Path absFromRel(Path root, String rel) {
        if (".".equals(rel) || rel.isEmpty()) return root;
        return root.resolve(rel).normalize();
    }

    static String relKey(Path root, Path dir) {
        String rel = root.relativize(dir).toString().replace('\\', '/');
        return rel.isEmpty() ? "." : rel;
    }

    /**
     * A manifest, lock or rule file as a digest input, through the memo: every module of a
     * workspace feeds the one root lock, and reading a monorepo-sized lock once per module scaled
     * the preflight by modules × lock size.
     */
    /** {@code file} into both digests, named to the key audit once. */
    private static void feedFile(MessageDigest md, MessageDigest out, Path file) throws IOException {
        feedFile(md, file);
        raw(out, Files.isRegularFile(file) ? FileHashMemo.contentHash(file) : "missing");
    }

    static void feedFile(MessageDigest md, Path file) throws IOException {
        if (!Files.isRegularFile(file)) {
            KeyAudit.tap(file + " missing");
            raw(md, "missing");
            return;
        }
        try {
            String hash = FileHashMemo.contentHash(file);
            KeyAudit.tap(file + ":" + hash);
            raw(md, hash);
        } catch (IOException e) {
            throw new UnreadableInput(file, e);
        }
    }

    static void feed(MessageDigest md, String s) {
        KeyAudit.tap(s);
        raw(md, s);
    }

    /** A name and its value as two digest inputs, named to the key audit as one token. */
    static void feed(MessageDigest md, String name, String value) {
        KeyAudit.tap(name + ":" + value);
        raw(md, name);
        raw(md, value);
    }

    private static void raw(MessageDigest md, String s) {
        md.update(s.getBytes(StandardCharsets.UTF_8));
        md.update((byte) 0);
    }

    /** Log why the dirty memo did not hand back a verdict, then miss. */
    private static <T> Optional<T> miss(String reason, @Nullable Object... detail) {
        if (Perf.enabled()) {
            Object[] all = new Object[detail.length + 2];
            all[0] = "reason";
            all[1] = reason;
            System.arraycopy(detail, 0, all, 2, detail.length);
            Perf.note("preflight-memo miss", all);
        }
        return Optional.empty();
    }

    /** A dirty memo as read from disk: its header fields and one row per module. */
    private record MemoFile(Map<String, String> header, Map<String, MemoRow> rows) {

        private static final List<String> HEADER_KEYS = List.of(
                "cacheKeyVersion", "producer", "skipTests", "fpMode", "profile", "snapshot", "selection", "jdkRelease");

        /** Empty when a row is malformed; the caller has already checked the schema line. */
        static Optional<MemoFile> parse(List<String> lines) {
            Map<String, String> header = new LinkedHashMap<>();
            Map<String, MemoRow> rows = new LinkedHashMap<>();
            for (String line : lines) {
                if (line.isBlank() || line.startsWith("#") || line.startsWith("schema=")) continue;
                String key = headerKey(line);
                if (key != null) {
                    header.put(key, line.substring(key.length() + 1));
                    continue;
                }
                String[] parts = line.split("\t", 4);
                if (parts.length < 3) return Optional.empty();
                String logic = parts.length >= 4 ? parts[3] : "";
                rows.put(parts[0], new MemoRow(parts[1], "1".equals(parts[2]), logic));
            }
            return Optional.of(new MemoFile(header, rows));
        }

        private static @Nullable String headerKey(String line) {
            for (String key : HEADER_KEYS) {
                if (line.startsWith(key + "=")) return key;
            }
            return null;
        }

        @Nullable
        String got(String key) {
            return header.get(key);
        }
    }

    /**
     * True when the memo's header says it was certified for another build than this one — another
     * cache-key version, producing engine, skip-tests setting, fingerprint mode, profile or module
     * selection — and notes the miss. The memo vouches that no action key of the build moved, and
     * any engine code may spell a key differently, so a memo certified under another engine must
     * not skip the walk that re-keys them; the walk is cheap next to the actions it replays.
     */
    private static boolean headerMisses(
            MemoFile memo, boolean skipTests, @Nullable String profile, @Nullable String wantJdk) {
        String wantVersion = BuildIdentity.cacheKeyVersion();
        String wantProducer = BuildIdentity.keyId();
        String wantSkip = skipTests ? "1" : "0";
        String gotVersion = memo.got("cacheKeyVersion");
        String gotProducer = memo.header().getOrDefault("producer", "");
        String gotSkip = memo.got("skipTests");
        if (!wantVersion.equals(gotVersion) || !wantProducer.equals(gotProducer) || !wantSkip.equals(gotSkip)) {
            miss(
                    "header",
                    "wantVersion",
                    wantVersion,
                    "gotVersion",
                    gotVersion,
                    "wantProducer",
                    wantProducer,
                    "gotProducer",
                    gotProducer,
                    "wantSkip",
                    wantSkip,
                    "gotSkip",
                    gotSkip);
            return true;
        }
        String wantMode = fingerprintMode();
        String gotMode = memo.got("fpMode");
        if (gotMode != null && !wantMode.equals(gotMode)) {
            miss("fpMode", "want", wantMode, "got", gotMode);
            return true;
        }
        String wantProfile = profileHeader(profile);
        String gotProfile = memo.got("profile");
        if (!wantProfile.equals(gotProfile)) {
            miss("profile", "want", wantProfile, "got", gotProfile);
            return true;
        }
        // A release's modules carry the declared version and package to other jars than a
        // snapshot's: a tree one certified clean says nothing of the other, and trusted it would
        // ship or install the jars the other left on disk.
        String wantSnapshot = snapshotHeader();
        String gotSnapshot = memo.got("snapshot");
        if (!wantSnapshot.equals(gotSnapshot)) {
            miss("snapshot", "want", wantSnapshot, "got", gotSnapshot);
            return true;
        }
        String wantSelection = MemoInputs.selectionHeader();
        String gotSelection = memo.got("selection");
        if (!wantSelection.equals(gotSelection)) {
            miss("selection", "want", wantSelection, "got", gotSelection);
            return true;
        }
        String gotJdk = memo.got("jdkRelease");
        if (wantJdk == null || gotJdk == null || !wantJdk.equals(gotJdk)) {
            miss("jdk", "want", String.valueOf(wantJdk), "got", String.valueOf(gotJdk));
            return true;
        }
        return false;
    }

    private record MemoRow(String fp, boolean dirty, String logic) {}

    private record UnitLine(String rel, String coord, String origin) {}
}
