// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.Settled;
import cc.jumpkick.host.StatIdentity;
import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DenyPolicy;
import cc.jumpkick.model.DevReady;
import cc.jumpkick.model.EnvConfig;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Jlink;
import cc.jumpkick.model.NodeTable;
import cc.jumpkick.model.NullnessConfig;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.Profiles;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ProjectInherit;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Sidecar;
import cc.jumpkick.model.Variants;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.plugin.manifest.EnvRead;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptorStore;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.release.ReleaseTable;
import cc.jumpkick.release.ReleaseTag;
import cc.jumpkick.run.SourceLocation;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.atomic.AtomicLong;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseError;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlPosition;
import org.tomlj.TomlTable;

/**
 * Loads {@code jk.toml} into a {@link JkBuild}. Table parsers live in {@code Manifest*}
 * collaborators; this type is the disk/string facade and parse memo.
 */
public final class JkBuildParser {

    private JkBuildParser() {}

    /**
     * Manifests either memo holds before it starts over. A parsed manifest is a tomlj tree of tens
     * of kilobytes, and the engine runs on a 256 MB heap: unbounded, an engine that had built every
     * corpus workspace held two thousand of them. The bound is above any one workspace, so a build
     * never evicts its own manifests mid-walk; {@link #dropMemos} is what returns the memory once
     * the engine has sat idle.
     */
    private static final int MANIFEST_MEMO_ENTRIES = 4_096;

    /**
     * Process-lifetime memo of {@link #parseLocal(Path)}, keyed by absolute path and stamped by
     * {@link ManifestStamp}. One entry per file, replaced in place so a long {@code jk watch} cannot
     * grow without bound. Stores the <em>local</em> manifest only; workspace inheritance is applied
     * by {@link #parse(Path)} on top so it always sees a fresh root.
     *
     * <p>The stamp is the {@link StatIdentity} of the manifest and of its catalog files, except inside
     * the settle window, so a hit does not re-read the file. {@code parse} fans out over every
     * sibling; without that, a read-only {@code jk status} would re-read the same handful of
     * manifests thousands of times.
     */
    private static final StampedMemo<Path, ManifestStamp, JkBuild> PARSE_CACHE =
            StampedMemo.bounded(MANIFEST_MEMO_ENTRIES);

    /**
     * Memo of {@link #document(Path)}, keyed by absolute path and stamped by {@link ManifestStamp} —
     * the same staleness rule as {@link #PARSE_CACHE}, for the same reason. Holds the TOML document
     * rather than the {@link JkBuild}, so the single-table entry points below ({@code [java.deny]},
     * {@code [java.train]}, {@code [java.image]}, {@code [test]} tags, {@code [java.jvm]}) share one disk read and
     * one {@link Interpolation#guard} with the full parse instead of each doing their own.
     */
    private static final StampedMemo<Path, ManifestStamp, TomlParseResult> DOC_CACHE =
            StampedMemo.bounded(MANIFEST_MEMO_ENTRIES);

    /** Memo of {@link #parseShared}, stamped as {@link #PARSE_CACHE} is. */
    private static final StampedMemo<Path, ManifestStamp, JkBuild> SHARED_CACHE =
            StampedMemo.bounded(MANIFEST_MEMO_ENTRIES);

    /**
     * Staleness stamp for a manifest: the {@link StatIdentity} of {@code jk.toml}, plus its bytes while
     * its mtime is too fresh to trust, plus the stamp of every catalog file its short names resolve
     * through.
     *
     * <p>A same-length edit landing inside one filesystem mtime tick is invisible to
     * {@code (size, mtime)}, and on Windows the tick is coarse enough that an editor save followed
     * immediately by a build hits it. Bytes are included only while the mtime is fresh, so the extra
     * read happens for one file. Once the file is {@link Settled} the stamp is one {@code readAttributes}
     * and the read is skipped entirely.
     *
     * <p>Crossing the window changes the stamp shape for the same file, so the first lookup after a
     * manifest settles recomputes once. That is one extra parse, in the safe direction: the rule can
     * only ever be too suspicious, never too trusting.
     *
     * <p>The memoized {@link JkBuild} bakes in the {@code group:artifact} each short name resolved
     * to, so the stamp carries {@link LibraryCatalog#stamp} for the module too: a rewrite of the
     * project's {@code jk-libs.toml} or of the global layer, or one appearing or going, misses the
     * memo even though {@code jk.toml} is untouched.
     *
     * <p>Same reasoning, same constant, as {@code FileHashMemo}'s settle gate on the engine side.
     *
     * @param body the file's contents while its mtime is inside the settle window, else {@code null}
     * @param catalog the catalog files {@link LibraryCatalog#forProject} reads for the module, each
     *     with its own {@code (size, mtime)} or {@code null} when absent
     * @param alone whether the manifest is read alone ({@link ProjectAlone}), which gives a workspace
     *     root another model
     */
    private record ManifestStamp(
            StatIdentity identity, @Nullable String body, Map<Path, @Nullable FileStamp> catalog, boolean alone) {

        static ManifestStamp of(Path file, ByteSource read) throws IOException {
            BasicFileAttributes attrs;
            try {
                attrs = Files.readAttributes(file, BasicFileAttributes.class);
            } catch (NoSuchFileException e) {
                throw new JkBuildParseException("jk.toml not found: " + file);
            }
            StatIdentity identity = StatIdentity.of(file, attrs);
            boolean settled = Settled.is(identity);
            return new ManifestStamp(
                    identity,
                    settled ? null : read.read(file),
                    LibraryCatalog.stamp(moduleDirOf(file)),
                    ProjectAlone.active());
        }
    }

    /** Reads a manifest's text; separate so {@link ManifestStamp} can stay IO-policy-free. */
    private interface ByteSource {
        String read(Path file) throws IOException;
    }

    /**
     * Test seams: how often a manifest was asked for, and how often that cost a read.
     *
     * <p>The ratio is the property is about, and it is not observable any other way — a
     * memo that returns the right answer while re-reading the file every time passes every
     * correctness test there is. {@code FileHashMemo} exports the same pair for the same reason.
     */
    private static final AtomicLong PARSE_REQUESTS = new AtomicLong();

    private static final AtomicLong MANIFEST_READS = new AtomicLong();

    private static final AtomicLong RESOLVES = new AtomicLong();

    /** Resolves {@link #parse(Path)} computed rather than answered from the request, since process start or the last reset. */
    public static long resolves() {
        return RESOLVES.get();
    }

    /** Manifest parses requested since process start (or the last {@link #resetStats()}). */
    public static long parseRequests() {
        return PARSE_REQUESTS.get();
    }

    /** Requests that had to read the file's bytes. */
    public static long manifestReads() {
        return MANIFEST_READS.get();
    }

    /** Test seam. */
    public static void resetStats() {
        PARSE_REQUESTS.set(0);
        MANIFEST_READS.set(0);
        RESOLVES.set(0);
    }

    /** {@code Files.readString}, with the absent-file message every entry point shares. */
    private static String readManifest(Path file) throws IOException {
        MANIFEST_READS.incrementAndGet();
        try {
            return Files.readString(file);
        } catch (NoSuchFileException e) {
            throw new JkBuildParseException("jk.toml not found: " + file);
        }
    }

    /** The module {@code manifest} defines ({@link ManifestPaths#moduleOf}). A manifest at a filesystem root has none. */
    private static Path moduleDirOf(Path manifest) {
        Path dir = ManifestPaths.moduleOf(manifest);
        if (dir == null) throw new JkBuildParseException("jk.toml must live in a directory: " + manifest);
        return dir;
    }

    /**
     * Parse {@code jk.toml} and resolve workspace inheritance / sibling placeholders for the module
     * directory that owns the file. Prefer this for build, publish, status, etc.
     *
     * @throws UserConfigParseException when {@code ~/.jk/config.toml} does not parse: the parse folds
     *     its {@code [java.plugins]} pins in
     */
    public static JkBuild parse(Path file) throws IOException {
        Path moduleDir = moduleDirOf(file.toAbsolutePath().normalize());
        try {
            return ResolvedOnce.of(moduleDir, parseLocal(file), JkBuildParser::parseLocal, JkBuildParser::resolved);
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        }
    }

    /**
     * {@code toml}, the text about to be written as {@code file}, read as {@link #parse(Path)} will
     * read the file once written: a check made before the write judges what the build then reads.
     */
    public static JkBuild parse(String toml, Path file) {
        try {
            return resolved(moduleDirOf(file.toAbsolutePath().normalize()), parseLocal(toml, file));
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        }
    }

    /** {@code toml}, the text about to be written as {@code file}, read as {@link #parseLocal(Path)} will read it. */
    public static JkBuild parseLocal(String toml, Path file) {
        PluginTableRegistry.syncUserPins();
        Path moduleDir = moduleDirOf(file.toAbsolutePath().normalize());
        try {
            return build(document(toml), catalogOf(moduleDir), moduleDir);
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        }
    }

    /** The module at {@code moduleDir}, read as written, with what {@link #parse(Path)} adds: inheritance and user pins. */
    private static JkBuild resolved(Path moduleDir, JkBuild local) {
        RESOLVES.incrementAndGet();
        JkBuild resolved = WorkspaceResolve.applyWorkspace(moduleDir, local);
        NodeShape.check(resolved, moduleDir);
        PluginJavaFloor.check(resolved, moduleDir);
        List<PluginDeclaration> user = UserPlugins.fromConfig();
        if (user.isEmpty()) return resolved;
        return resolved.withPlugins(UserPlugins.merge(user, resolved.plugins()));
    }

    private static LibraryCatalog catalogOf(Path moduleDir) {
        try {
            return LibraryCatalog.forProject(moduleDir);
        } catch (IllegalStateException e) {
            throw new JkBuildParseException(e.getMessage(), e);
        }
    }

    /**
     * Parse {@code jk.toml} as written — no workspace inheritance or sibling-coordinate rewrite.
     * Used by {@link WorkspaceLoader} / {@link WorkspaceResolve} to avoid recursive resolve while
     * assembling the workspace.
     *
     * @throws UserConfigParseException when {@code ~/.jk/config.toml} does not parse: a resident engine
     *     syncs its {@code [java.plugins]} pins first
     */
    public static JkBuild parseLocal(Path file) throws IOException {
        Objects.requireNonNull(file, "file");
        try {
            return parseLocalUnlocated(file);
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        }
    }

    private static JkBuild parseLocalUnlocated(Path file) throws IOException {
        Path key = file.toAbsolutePath().normalize();
        PARSE_REQUESTS.incrementAndGet();
        // Before the memo: a user pin that changed drops every memoized parse it validated.
        PluginTableRegistry.syncUserPins();
        ManifestStamp stamp = ManifestStamp.of(key, JkBuildParser::readManifest);
        boolean[] provisional = new boolean[1];
        try {
            JkBuild parsed = PARSE_CACHE.get(key, stamp, () -> {
                try {
                    // The stamp already holds the bytes when the file is unsettled; otherwise this is
                    // the one read, on the miss that needs it.
                    String body = stamp.body() != null ? stamp.body() : readManifest(key);
                    TomlParseResult root = document(key, stamp, body);
                    Path moduleDir = moduleDirOf(key);
                    JkBuild built = build(root, catalogOf(moduleDir), moduleDir);
                    provisional[0] = PluginDescriptorStore.hasUnresolved(moduleDir, built.plugins());
                    return built;
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            });
            // A parse made while a [java.plugins] declaration had no materialized manifest validated
            // that plugin's table softly and applied none of its contributions. The answer is
            // right only until the engine extracts the manifest, which leaves jk.toml's stamp
            // untouched — so it is served once and never memoized, and the next parse re-reads
            // the file and sees the plugin.
            if (provisional[0]) PARSE_CACHE.forget(key);
            return parsed;
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    /**
     * The project {@code file} declares as a member of the workspace whose root gives {@code shared}
     * ({@link #parseShared}): read alone ({@link ProjectAlone}), with {@code fields} it leaves to the
     * workspace taken from there, before anything that depends on them is read.
     */
    public static JkBuild parseMember(Path file, Project shared, Set<ProjectInherit> fields) throws IOException {
        JkBuild local = parseLocal(file);
        Project project = local.project().inheriting(shared, fields);
        if (project.equals(local.project())) return local;
        Path moduleDir = moduleDirOf(file.toAbsolutePath().normalize());
        try {
            TomlParseResult document = document(file);
            ManifestProject.checkJdk(JavaTable.of(document), project.java());
            return build(document, project, catalogOf(moduleDir), moduleDir);
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        }
    }

    /**
     * What the workspace root's manifest {@code file} gives every member, whatever the root is
     * itself: the project settings it writes (the rest pending), the version catalog, the BOMs and
     * managed pins, repositories, profiles, {@code [test]}, {@code [java.resolve]}, {@code [env]},
     * {@code [format]}, {@code [publish]} and {@code [java.image]}. Nothing else of it is read.
     */
    public static JkBuild parseShared(Path file) throws IOException {
        Path key = file.toAbsolutePath().normalize();
        try {
            return SHARED_CACHE.get(key, ManifestStamp.of(key, JkBuildParser::readManifest), () -> {
                try {
                    return shared(document(key), catalogOf(moduleDirOf(key)));
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            });
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static JkBuild shared(TomlParseResult root, LibraryCatalog catalog) {
        JavaTable.checkKeys(root);
        TomlTable java = JavaTable.of(root);
        Workspace declared = ManifestTables.parseWorkspace(root, catalog);
        Workspace workspace = new Workspace(List.of(), declared == null ? Map.of() : declared.dependencies());
        BuildBlock build = ManifestBuild.parseBuild(root);
        EnvConfig env = ManifestEnv.parseEnv(root);
        return JkBuild.builder(ManifestProject.parseShared(root))
                .workspace(workspace)
                .dependencies(ManifestDeps.parseShared(java, workspace, catalog))
                .repositories(ManifestTables.parseRepositories(java))
                .profiles(ManifestTables.parseProfiles(root))
                .build(env.isEmpty() ? build : build.withEnv(env))
                .format(ManifestTables.parseFormat(root))
                .publish(ManifestTables.parsePublish(root).orElse(null))
                .image(ManifestImage.parse(java))
                .build();
    }

    /**
     * <strong>The</strong> read of a {@code jk.toml}: bytes → tomlj → one syntax-error message →
     * one {@link Interpolation#guard}, memoized on {@link ManifestStamp}.
     *
     * <p>Every table in the file comes through here — the full {@link JkBuild} parse and each
     * single-table entry point alike. {@code jk deny} / {@code jk train} / {@code jk image} / the
     * test-tag baseline / the {@code [java.jvm]} overlay therefore reject the same invalid manifests
     * the build would.
     */
    static TomlParseResult document(Path file) throws IOException {
        Objects.requireNonNull(file, "file");
        try {
            return documentUnlocated(file);
        } catch (JkBuildParseException e) {
            throw e.locatedIn(file);
        }
    }

    private static TomlParseResult documentUnlocated(Path file) throws IOException {
        Path key = file.toAbsolutePath().normalize();
        ManifestStamp stamp = ManifestStamp.of(key, JkBuildParser::readManifest);
        try {
            return document(key, stamp, null);
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    /**
     * The memoized document for {@code key} at {@code stamp}. {@code body} is the text when a caller
     * already holds it; {@code null} means read it here, and only on a miss.
     */
    private static TomlParseResult document(Path key, ManifestStamp stamp, @Nullable String body) {
        return DOC_CACHE.get(key, stamp, () -> {
            try {
                String text = body != null ? body : stamp.body() != null ? stamp.body() : readManifest(key);
                return document(text);
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
        });
    }

    /** As {@link #document(Path)} for text with no file behind it (string parses, tests). */
    private static TomlParseResult document(String toml) {
        TomlParseResult result = Toml.parse(toml);
        if (result.hasErrors()) {
            TomlParseError first = result.errors().getFirst();
            TomlPosition at = first.position();
            throw new JkBuildParseException(
                    "failed to parse jk.toml: " + first.getMessage(),
                    at == null ? null : SourceLocation.at(at.line(), at.column()));
        }
        // Reject ${VAR} outside the whitelisted positions before anything else reads the file, so
        // the message names the position rather than surfacing later as a bewildering "no such
        // version".
        Interpolation.guard(result);
        if (JavaTable.of(result).contains("guard-dependencies")) {
            throw new JkBuildParseException(
                    "[java.guard-dependencies] is not a scope; declare guard libraries in [java.test-dependencies]");
        }
        return result;
    }

    /**
     * The document for {@code file}, or {@code null} when there is no such file. Absence is the
     * caller's business (most side tables have an empty value for it); a file that exists and is
     * malformed is never absence, and throws.
     */
    private static @Nullable TomlParseResult documentIfPresent(Path file) {
        if (file == null || !Files.isRegularFile(file)) return null;
        try {
            return document(file);
        } catch (IOException e) {
            throw new JkBuildParseException("could not read " + file + ": " + e.getMessage(), e);
        }
    }

    /** Test seam: how many files the parse memo currently holds. */
    static int parseCacheSizeForTest() {
        return PARSE_CACHE.size();
    }

    /**
     * Drop every memoized manifest — parses and documents — and return how many entries went. The
     * engine calls this once it has been idle a while; the next parse of each file re-reads it.
     */
    public static int dropMemos() {
        return PARSE_CACHE.clear() + DOC_CACHE.clear() + SHARED_CACHE.clear();
    }

    /**
     * As {@link #dropMemos}, keeping every manifest under {@code root}: the idle trim's variant for
     * the workspace built last, whose next build then re-reads nothing.
     */
    public static int dropMemosOutside(Path root) {
        Path keep = root.toAbsolutePath().normalize();
        return PARSE_CACHE.retain(key -> key.startsWith(keep))
                + DOC_CACHE.retain(key -> key.startsWith(keep))
                + SHARED_CACHE.retain(key -> key.startsWith(keep));
    }

    /**
     * Drop the memo for {@code file} and parse it again, as {@link #parse(Path)}.
     *
     * @throws UserConfigParseException when {@code ~/.jk/config.toml} does not parse: the parse folds
     *     its {@code [java.plugins]} pins in
     */
    public static JkBuild reparse(Path file) throws IOException {
        forget(file);
        return parse(file);
    }

    /**
     * Drop memo and re-parse without workspace resolution.
     *
     * @throws UserConfigParseException when {@code ~/.jk/config.toml} does not parse, as {@link
     *     #parseLocal(Path)}
     */
    public static @Nullable JkBuild reparseLocal(Path file) throws IOException {
        forget(file);
        return parseLocal(file);
    }

    /** Evict both memos for {@code file}; the document memo backs the single-table entry points. */
    private static void forget(Path file) {
        Path key = file.toAbsolutePath().normalize();
        PARSE_CACHE.forget(key);
        DOC_CACHE.forget(key);
        SHARED_CACHE.forget(key);
    }

    public static JkBuild parse(String toml) {
        return parse(toml, LibraryCatalog.layered());
    }

    /**
     * Test seam: parse against a synthetic library catalog instead of the default layered one.
     * Project short names come from {@code jk-libs.toml} at the workspace root when parsing from
     * disk; string parses use {@code catalog} as-is.
     */
    public static JkBuild parse(String toml, LibraryCatalog catalog) {
        return parse(toml, catalog, null);
    }

    /**
     * Full parse. {@code moduleDir} may be null (string parses); when set, loads third-party
     * manifests from {@link PluginDescriptorStore}. Short-name resolution uses the catalog the
     * caller supplied (disk parse passes {@link LibraryCatalog#forProject}).
     */
    private static JkBuild parse(String toml, LibraryCatalog catalog, @Nullable Path moduleDir) {
        Objects.requireNonNull(toml, "toml");
        return build(document(toml), catalog, moduleDir);
    }

    private static JkBuild build(TomlParseResult result, LibraryCatalog catalog, @Nullable Path moduleDir) {
        Objects.requireNonNull(catalog, "catalog");
        // A group root has no project in it: every reader of a project is told where one is.
        JkBuildParseException groupRoot = WorkspaceGroup.asProject(result);
        if (groupRoot != null) throw groupRoot;
        TomlTable java = JavaTable.of(result);
        // Before the key check, whose message for a misplaced `main = "…"` would not name its table.
        ManifestTables.rejectFlattenedApplicationKeys(java);
        JavaTable.checkKeys(result);
        // Workspace roots keep concrete project defaults; members may omit fields and inherit.
        return build(result, ManifestProject.parseProject(result, hasWorkspaceMembers(result)), catalog, moduleDir);
    }

    private static JkBuild build(
            TomlParseResult result, Project project, LibraryCatalog catalog, @Nullable Path moduleDir) {
        TomlTable java = JavaTable.of(result);
        LibraryCatalog effective = catalog;
        Workspace workspace = ManifestTables.parseWorkspace(result, effective);
        JkBuild.Dependencies deps = ManifestDeps.parseDependencies(java, workspace, effective);
        List<RepositorySpec> repos = ManifestTables.parseRepositories(java);
        Profiles profiles = ManifestTables.parseProfiles(result);
        Features features = ManifestTables.parseFeatures(java);
        ManifestTables.checkFeatureDeps(java, features, deps);
        Map<String, String> manifest = ManifestTables.parseManifest(java);
        List<PluginDeclaration> plugins = ManifestBuild.parsePlugins(java);
        // Cold-store engines install built-ins lazily: fetch owners of referenced tables before
        // the manifest set below is captured, so this very parse validates their configs.
        Map<String, String> builtInFetchFailures = ManifestBuild.ensureBuiltInTables(java);
        List<PluginDescriptor> installedManifests = PluginTableRegistry.manifestsFor(moduleDir, plugins);
        Map<String, PluginConfig> pluginConfigs = ManifestTables.parsePluginTables(java, installedManifests);
        JkBuild.NativeConfig nativeConfig =
                ManifestBuild.parseNativeConfig(java).orElse(null);
        // Whether the module builds a native image, as JkBuild.nativeImage() answers it once built:
        // every plugin contribution's native-declared condition reads this one flag.
        boolean nativeDeclared = nativeConfig != null && nativeConfig.enabled() != JkBuild.NativeMode.DISABLED
                || ManifestTables.nativeAsked(java);
        // A plugin's table may give the module the lib-dir layout ([contribute.lib-dir]); the
        // [java.application] table's own lib-dir, when written, wins.
        String libDirImpliedBy =
                PluginContributions.libDirImpliedBy(project, nativeDeclared, pluginConfigs, installedManifests);
        JkBuild.Application application =
                ManifestTables.parseApplication(java, libDirImpliedBy != null).orElse(null);
        if (application != null && PluginModule.isWorker(moduleDir)) {
            throw new JkBuildParseException(
                    "[java.application] does not apply to a plugin worker; drop the [java.application] table");
        }
        if (application != null
                && application.nativeImage()
                && nativeConfig != null
                && nativeConfig.enabled() == JkBuild.NativeMode.DISABLED) {
            throw new JkBuildParseException(
                    "[java.application].native = true conflicts with [java.native] enabled = false");
        }
        // minified = true enables the minified packager without requiring an empty [java.minified] table.
        pluginConfigs = ManifestTables.ensureMinifiedPluginConfigured(application, pluginConfigs, installedManifests);
        ManifestBuild.checkUnownedTables(java, moduleDir, plugins, installedManifests, builtInFetchFailures);
        deps = ManifestBuild.withPlatformContributions(
                deps, project, nativeDeclared, pluginConfigs, installedManifests);
        BuildBlock build = PluginTestDefaults.fold(ManifestBuild.parseBuild(result), pluginConfigs, installedManifests);
        List<BuildBlock.KotlinPluginDecl> kotlinPlugins = ManifestBuild.parseKotlinPlugins(java);
        if (!kotlinPlugins.isEmpty()) build = build.withKotlinPlugins(kotlinPlugins);
        // [java.javac] is a compile input: compile-main and compile-test both lower it into javac's argv.
        build = build.withJavac(ManifestBuild.parseJavac(java));
        // [java.nullness] folds into that [java.javac] at compile time, once the group is inherited; its jars
        // are dependencies like any other, so the lock pins them.
        Optional<NullnessConfig> nullness = ManifestNullness.parse(java);
        if (nullness.isPresent()) {
            build = build.withNullness(nullness.get());
            deps = ManifestNullness.withImplied(deps, nullness.get().tests());
        }
        // [test] is its own top-level table (test settings are not build inputs), but it folds into
        // the Build block, which already carries the other test-scoped setting, test-plugin-jars.
        List<EnvDecl> testEnv = ManifestEnv.parseTestEnv(result);
        if (!testEnv.isEmpty()) build = build.withTestEnv(testEnv);
        // [env] is what the module's workers get from the environment; it folds in beside [test] env.
        EnvConfig env = ManifestEnv.parseEnv(result);
        if (!env.isEmpty()) build = build.withEnv(env);
        // [dev] is a live-loop concern, not a build input; it folds into the same block as [test].
        List<Sidecar> devSidecars = ManifestBuild.parseDevSidecars(result);
        if (!devSidecars.isEmpty()) build = build.withDevSidecars(devSidecars);
        Optional<DevReady> devReady = ManifestBuild.parseDevReady(result);
        if (devReady.isPresent()) build = build.withDevReady(devReady.get());
        // [run] log is read by the MCP run tool alone; never a build input.
        String runLog = ManifestRun.parseLog(result);
        if (runLog != null) build = build.withRunLog(runLog);
        // [audit] is a report policy, not a build input; it folds into the same block as [test] and [dev].
        List<BuildBlock.AuditIgnore> auditIgnores = ManifestBuild.parseAuditIgnores(result);
        if (!auditIgnores.isEmpty()) build = build.withAuditIgnores(auditIgnores);
        // [java.build-info] shapes the jar's resources; it folds into the same block as [java.javac].
        ManifestTables.checkConfig(result);
        Optional<BuildBlock.BuildInfo> buildInfo = ManifestTables.parseBuildInfo(java);
        if (buildInfo.isPresent()) build = build.withBuildInfo(buildInfo.get());
        // [java.dokka] shapes the javadoc jar of a Kotlin module; it folds in beside [java.build-info].
        Optional<NodeTable> node = ManifestNode.parse(java);
        if (node.isPresent()) build = build.withNode(node.get());
        BuildBlock.Resources resources = ManifestResources.parse(java);
        if (!resources.isEmpty()) build = build.withResources(resources);
        List<String> jarExclude = ManifestJar.exclude(java);
        if (!jarExclude.isEmpty()) build = build.withJarExclude(jarExclude);
        Optional<BuildBlock.War> war = ManifestTables.parseWar(java);
        if (war.isPresent()) build = build.withWar(war.get());
        Optional<Jlink> jlink = ManifestJlink.parse(java);
        if (jlink.isPresent()) build = build.withJlink(jlink.get());
        Optional<BuildBlock.Dokka> dokka = ManifestTables.parseDokka(java);
        if (dokka.isPresent()) build = build.withDokka(dokka.get());
        // [java.multi-release] adds release source sets to the compile and the jar.
        List<ReleaseSources> multiRelease = ManifestTables.parseMultiRelease(java);
        if (!multiRelease.isEmpty()) build = build.withMultiRelease(multiRelease);
        JkBuild.FormatConfig format = ManifestTables.parseFormat(result);
        PomMetadata publish = ManifestTables.parsePublish(result).orElse(null);
        Variants variants = ManifestTables.parseVariants(java, workspace, effective, installedManifests);
        // Tables only other commands read still fail every parse when they are mistyped.
        ManifestGuards.parse(result);
        ManifestGraph.parse(result);
        ManifestTables.parseRelease(result);
        ManifestDeny.parse(java);
        ManifestTrain.parse(java, ManifestNames.MANIFEST);
        PluginTunings.fromToml(java);
        // *.workspace = true is for members only — the root is the inheritance source.
        if (project.inheritsFromWorkspace() && workspace != null && !workspace.isEmpty()) {
            throw new JkBuildParseException("workspace root cannot use `workspace = true`; set the values");
        }
        JkBuild parsed = new JkBuild(
                project,
                deps,
                repos,
                profiles,
                features,
                workspace,
                manifest,
                plugins,
                application,
                nativeConfig,
                pluginConfigs,
                build,
                format,
                variants,
                publish,
                ManifestImage.parse(java));
        for (EnvRead read : EnvRead.of(parsed)) {
            if (read instanceof EnvRead.PluginValue value) {
                ManifestEnv.refuseWithheld(value.name(), "a plugin table's " + EnvRead.PLUGIN_PREFIX + value.name());
            }
        }
        return parsed;
    }

    /** The {@link Scope} whose toml section is {@code name}, or null. */
    static @Nullable Scope scopeForSection(String name) {
        for (Scope scope : Scope.values()) {
            if (scope.tomlSection().equals(name)) return scope;
        }
        return null;
    }

    static List<String> requireStringList(TomlTable table, String key, String where) {
        if (!(table.get(List.of(key)) instanceof TomlArray arr)) {
            throw JkBuildParseException.at(table, key, where + " must be an array of directory strings");
        }
        List<String> out = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            if (!(arr.get(i) instanceof String s) || s.isBlank()) {
                throw JkBuildParseException.at(table, key, where + " must be an array of directory strings");
            }
            out.add(s);
        }
        return out;
    }

    /** True when {@code [workspace] members} is a non-empty array, a workspace root's, and not left aside ({@link ProjectAlone}). */
    static boolean hasWorkspaceMembers(TomlTable root) {
        return !ProjectAlone.active()
                && root.get(List.of("workspace")) instanceof TomlTable ws
                && ws.get(List.of("members")) instanceof TomlArray members
                && members.size() > 0;
    }

    /** Convert a tomlj value to a plain JDK type so plugin-api stays tomlj-free. */
    static @Nullable Object tomlToJava(@Nullable Object value) {
        if (value instanceof TomlTable t) {
            Map<String, Object> map = new LinkedHashMap<>();
            for (String k : t.keySet()) {
                Object converted = tomlToJava(t.get(List.of(k)));
                if (converted != null) map.put(k, converted);
            }
            return Collections.unmodifiableMap(map);
        }
        if (value instanceof TomlArray arr) {
            List<Object> list = new ArrayList<>(arr.size());
            for (int i = 0; i < arr.size(); i++) {
                Object converted = tomlToJava(arr.get(i));
                if (converted != null) list.add(converted);
            }
            return List.copyOf(list);
        }
        return value; // String, Long, Double, Boolean — already JDK types
    }

    static String requireString(TomlTable table, String key, String displayPath) {
        Object v = table.get(List.of(key));
        if (v == null) {
            throw new JkBuildParseException("jk.toml is missing required key `" + displayPath + "`");
        }
        if (!(v instanceof String s)) throw JkBuildParseException.at(table, key, displayPath + " must be a string");
        return s;
    }

    /** The table's {@code jvm-args} as a list of strings; empty when it is not set. */
    static List<String> jvmArgsList(TomlTable table, String displayPrefix) {
        return optionalStringList(table, "jvm-args", displayPrefix + ".jvm-args");
    }

    static List<String> optionalStringList(TomlTable table, String key, String displayPath) {
        if (!table.contains(key)) return List.of();
        Object value = table.get(key);
        if (!(value instanceof TomlArray arr)) {
            throw new JkBuildParseException("expected `" + displayPath + "` to be a list of strings");
        }
        List<String> result = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            Object element = arr.get(i);
            if (!(element instanceof String s)) {
                throw new JkBuildParseException("expected `" + displayPath + "` to be a list of strings");
            }
            result.add(s);
        }
        return result;
    }

    static Variants parseVariants(
            TomlTable java, Workspace workspace, LibraryCatalog catalog, List<PluginDescriptor> installed) {
        return ManifestTables.parseVariants(java, workspace, catalog, installed);
    }

    static boolean isVersionSpecOrKeyword(String value) {
        return ManifestDeps.isVersionSpecOrKeyword(value);
    }

    record EmbeddedUrlParts(
            String baseUrl,
            @Nullable String subdir,
            @Nullable String refSpec) {}

    static EmbeddedUrlParts splitEmbeddedUrl(String urlRaw) {
        return ManifestDeps.splitEmbeddedUrl(urlRaw);
    }

    /**
     * {@code [release]} — the tag template and the version-carrying files; defaults when the file or
     * table is absent. A workspace a group root lists, with no {@code [release] tag} of its own,
     * tags {@code <name>-v<version>} ({@link ReleaseTag#defaultTemplate}).
     */
    public static ReleaseTable releaseTable(Path file) {
        TomlParseResult root = documentIfPresent(file);
        ReleaseTable table = root == null ? ReleaseTable.DEFAULT : ManifestTables.parseRelease(root);
        if (root == null || root.isString(List.of("release", "tag"))) return table;
        Path dir = file.toAbsolutePath().normalize().getParent();
        if (dir == null || WorkspaceGroup.listing(dir) == null) return table;
        String name = root.isString(List.of("name")) ? root.getString(List.of("name")) : null;
        return new ReleaseTable(ReleaseTag.defaultTemplate(name), table.files(), table.publish());
    }

    /** {@code [java.deny]} — the dependency policy block. Permissive when the file/table is absent. */
    public static DenyPolicy denyPolicy(Path file) {
        TomlParseResult root = documentIfPresent(file);
        return root == null ? DenyPolicy.permissive() : ManifestDeny.parse(JavaTable.of(root));
    }

    /** {@code [guards]} — the guard-lane knobs. {@link GuardsConfig#ABSENT} when the file/table is absent. */
    public static GuardsConfig guardsConfig(Path file) {
        TomlParseResult root = documentIfPresent(file);
        return root == null ? GuardsConfig.ABSENT : ManifestGuards.parse(root);
    }

    /** {@code [java.train]} — the dynamic-surface training config. {@link TrainConfig#EMPTY} when the table is absent. */
    public static TrainConfig trainConfig(Path file) {
        TomlParseResult root = documentIfPresent(file);
        return root == null ? TrainConfig.EMPTY : ManifestTrain.parse(JavaTable.of(root), String.valueOf(file));
    }

    /** {@code [graph]} — the code graph's settings. {@link GraphConfig#EMPTY} when the table is absent. */
    public static GraphConfig graphConfig(Path file) {
        TomlParseResult root = documentIfPresent(file);
        return root == null ? GraphConfig.EMPTY : ManifestGraph.parse(root);
    }

    /** {@code [java.jvm]} — worker-fork JVM tuning. {@link PluginTuning#NONE} when the table is absent. */
    public static PluginTuning jvmTuning(Path file) {
        TomlParseResult root = documentIfPresent(file);
        return root == null ? PluginTuning.NONE : PluginTunings.fromToml(JavaTable.of(root));
    }

    public static JkBuild withArtifactOverride(JkBuild build, ArtifactOverride override) {
        return ManifestTables.withArtifactOverride(build, override);
    }

    public record ArtifactOverride(boolean assembly, boolean minified) {
        public ArtifactOverride {
            if (minified) assembly = true;
        }
    }

    public static @Nullable ArtifactOverride parseArtifactOverride(String raw) {
        return ManifestTables.parseArtifactOverride(raw);
    }

    static JkBuild reapplyPlatformContributions(@Nullable Path moduleDir, JkBuild module) {
        return ManifestBuild.reapplyPlatformContributions(moduleDir, module);
    }
}
