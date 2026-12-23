// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.JkInstallConfig;
import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.config.WorkspaceResolve;
import cc.jumpkick.git.GitFetcher;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HeldOpen;
import cc.jumpkick.host.Log;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.lock.ModuleEntry;
import cc.jumpkick.model.BuildIdentity;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.publish.PublishablePom;
import cc.jumpkick.repo.ArtifactMemo;
import cc.jumpkick.repo.M2CompatWriter;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.M2InstallMemo;
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.repo.PomRuntimeClasspath;
import cc.jumpkick.repo.RepoArtifactResolver;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.resolver.LockGraph;
import cc.jumpkick.run.BuildPlan;
import cc.jumpkick.run.BuildPlanKey;
import cc.jumpkick.run.BuildStage;
import cc.jumpkick.run.StepForecast;
import cc.jumpkick.run.Task;
import cc.jumpkick.run.TaskContext;
import cc.jumpkick.run.TaskKind;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.task.ModuleIdentity;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk install} heavy halves: the {@link #tail} that installs a built module's thin jar and POM
 * into the Maven local repository (or, for a {@link InstallDestination#JK} destination, {@code repos/jk-local/}),
 * and {@link #gitFetchBuildPlan}. User-home launcher shims stay client-side.
 */
public final class InstallPlans {

    private InstallPlans() {}

    // Cross-step keys.
    public static final BuildPlanKey<Coordinate> PRIMARY = BuildPlanKey.scalar("primary-coord", Coordinate.class);
    /** What {@code cache-install} left in the local repository: the module's coordinate, destination and the shas it published. */
    public static final BuildPlanKey<ModuleOutcome.Installed> INSTALLED =
            BuildPlanKey.scalar("installed", ModuleOutcome.Installed.class);

    public static final BuildPlanKey<Path> CHECKOUT = BuildPlanKey.scalar("checkout-dir", Path.class);
    public static final BuildPlanKey<String> FETCHED_SHA = BuildPlanKey.scalar("fetched-sha", String.class);

    /**
     * {@code jk install}'s tail: {@link #appendCacheInstall} after the build; a module with no jar, or
     * one {@code [publish] skip} keeps out, has nothing to install. {@code override} is the {@code
     * --destination} flag, null when none was given.
     */
    public static Tail tail(JkBuild proj, Path cache, @Nullable Path m2Dir, @Nullable InstallDestination override) {
        return (plan, in) -> {
            String packaging = ModuleJar.shippedStep(proj, in.dir());
            if (packaging != null) appendCacheInstall(plan, proj, cache, m2Dir, override, packaging);
        };
    }

    /**
     * ALWAYS mode ships the binary — native is part of the standard build. SUPPORTED deploys the
     * jar even when an explicit {@code jk native} (or a mode change) left a binary in
     * {@code target/}: that binary is not this install's output.
     */
    public static boolean installsNativeBinary(JkBuild project, BuildLayout layout) {
        return project.nativeMode() == JkBuild.NativeMode.ALWAYS && Files.isRegularFile(layout.nativeBinary());
    }

    /**
     * The fat-jar rung for an install: the minified jar when declared, else the assembly jar when
     * declared ({@code minified} implies the fat jar, so a declared-minified module whose R8 jar
     * is absent still gets its next-best declared rung), else empty. Declared-only: a
     * {@code target/} leftover from an undeclared artifact never outranks the thin jar.
     */
    public static Optional<Path> declaredFatJar(JkBuild project, BuildLayout layout) {
        Path minified = layout.minifiedJar();
        if (project.minified() && Files.isRegularFile(minified)) return Optional.of(minified);
        Path assembly = layout.assemblyJar();
        if ((project.assembly() || project.minified()) && Files.isRegularFile(assembly)) {
            return Optional.of(assembly);
        }
        return Optional.empty();
    }

    /**
     * Thin-jar {@code cache-install}, extending the plan so the deliveries and the test suite it
     * displaces stay in it. Fat and minified jars are not written to the local repo — only the thin
     * jar is.
     */
    public static void appendCacheInstall(
            BuildPlan.Builder builder,
            JkBuild proj,
            Path cache,
            @Nullable Path m2Dir,
            @Nullable InstallDestination override,
            String packaging) {
        List<String> requires = new ArrayList<>(List.of(packaging));
        if (proj.nativeMode() == JkBuild.NativeMode.ALWAYS) requires.add(TaskNames.NATIVE_IMAGE);
        builder.stateKeys(PRIMARY, INSTALLED)
                .extend(Task.builder(TaskNames.CACHE_INSTALL)
                        .forecast(StepForecast.priced(s -> ForecastPackagingTails.cacheInstall(
                                proj,
                                BuildLayout.of(ForecastScope.of(s).dir, proj),
                                cache,
                                m2Dir,
                                override,
                                ForecastScope.of(s).runs(packaging))))
                        .stage(BuildStage.PUBLISH)
                        .requires(requires.toArray(new String[0]))
                        .ticks(1)
                        .execute(ctx -> executeCacheInstall(ctx, cache, m2Dir, override))
                        .build());
    }

    /**
     * Re-shelve only: parse the module and {@code cache-install} jars already on disk. Used after
     * an install materializes a new engine so shelf packager memos name that engine without
     * re-packaging or re-testing.
     */
    public static BuildPlan reshelveBuildPlan(
            Path projectDir, Path cache, @Nullable Path m2Dir, @Nullable InstallDestination override) {
        Path jkBuildPath = ManifestPaths.manifestIn(projectDir);
        Task parseBuild = Task.builder(TaskNames.PARSE_BUILD)
                .forecast(StepForecast.RIDES)
                .stage(BuildStage.RESOLVE)
                .ticks(1)
                .execute(ctx -> {
                    ctx.label("parse jk.toml");
                    // The effective manifest the first pass planned from: parse() resolves the
                    // workspace inherits, and the session's assembly override applies as it did there.
                    JkBuild project = EffectiveManifest.of(
                                    JkBuildParser.parse(jkBuildPath), projectDir, EffectiveManifest.Selection.ambient())
                            .build();
                    BuildLayout layout = BuildLayout.of(projectDir, project);
                    Path jar = layout.mainJar();
                    if (!Files.isRegularFile(jar)) {
                        ctx.error("missing-jar", "jar not found at " + jar);
                        throw new RuntimeException("missing jar for re-shelve");
                    }
                    ctx.put(BuildPlanner.MODULE, new ModuleIdentity(project, layout));
                    ctx.progress(1);
                })
                .build();
        Task cacheInstall = Task.builder(TaskNames.CACHE_INSTALL)
                .forecast(StepForecast.always("re-shelve under the live engine"))
                .stage(BuildStage.PUBLISH)
                .requires(TaskNames.PARSE_BUILD)
                .ticks(1)
                .execute(ctx -> executeCacheInstall(ctx, cache, m2Dir, override))
                .build();
        return BuildPlan.builder("reshelve")
                .stateKeys(BuildPlanner.MODULE, PRIMARY, INSTALLED)
                .addTask(parseBuild)
                .addTask(cacheInstall)
                .terminal(TaskNames.CACHE_INSTALL)
                .build();
    }

    /**
     * Shared {@code cache-install} body: when the destination already holds this module's bytes, stamp it;
     * else check the install policy and write. Either way {@link #INSTALLED} names the destination and
     * the shas it holds for this module when the step returns.
     */
    private static void executeCacheInstall(
            TaskContext ctx, Path cache, @Nullable Path m2Dir, @Nullable InstallDestination override) {
        JkBuild project = ctx.require(BuildPlanner.MODULE).project();
        BuildLayout layout = ctx.require(BuildPlanner.MODULE).layout();
        var p = project.project();
        Coordinate coord = Coordinate.of(p.group(), p.name(), p.version());
        String hidden = shadowedByRelease(coord, destinationOf(project, layout.moduleRoot(), override), m2Dir);
        if (hidden != null) {
            ctx.error(TaskNames.CACHE_INSTALL, hidden);
            throw new RuntimeException(hidden);
        }
        ModuleOutcome.Installed installed = installedShas(project, layout, cache, m2Dir, override);
        if (installed != null) {
            ctx.label("already in local repo");
            ctx.cached();
            if (installed.destination() == InstallDestination.JK) {
                stampShelfPackager(coord, BuildIdentity.codeSha256());
            } else {
                try {
                    recordOwnership(M2Dirs.repository(m2Dir), coord, installed.jarSha256(), installed.pomSha256());
                } catch (IOException e) {
                    Log.warn("jk: warning: could not record the install of " + coord + ": " + Errors.text(e));
                }
            }
            ctx.put(PRIMARY, coord);
            ctx.put(INSTALLED, installed);
            ctx.progress(1);
            return;
        }
        ctx.label("install " + coord.group() + ":" + coord.artifact() + ":" + coord.version() + " to local repo");
        try {
            installed = cacheInstallArtifact(project, layout, cache, m2Dir, override);
        } catch (Refusal | HeldOpen.Held refused) {
            ctx.error(TaskNames.CACHE_INSTALL, Errors.text(refused));
            throw new RuntimeException(refused);
        } catch (IOException e) {
            // Class name first: Windows FileSystemException messages are often just
            // "a -> b" with no reason, which hides whether it was access-denied or a
            // sharing violation.
            ctx.error(TaskNames.CACHE_INSTALL, e.getClass().getSimpleName() + ": " + Errors.text(e));
            throw new RuntimeException(e);
        }
        ctx.put(PRIMARY, coord);
        ctx.put(INSTALLED, installed);
        ctx.progress(1);
    }

    /**
     * What {@code plan}'s {@code cache-install} step left in the local repository; {@code null} when
     * the plan has no such step or never reached it.
     */
    public static ModuleOutcome.@Nullable Installed installedOf(BuildPlan plan) {
        return plan.get(INSTALLED).orElse(null);
    }

    /**
     * Build the git-fetch plan for {@code jk install <git-url>}: materialize {@code ref} (tried as
     * a tag first, then a branch) of {@code url} under the cache's git store, requiring the
     * checkout to carry a {@code jk.toml}. {@code refresh} forces a re-fetch. Publishes {@link
     * #CHECKOUT} + {@link #FETCHED_SHA}.
     */
    public static BuildPlan gitFetchBuildPlan(
            String url, String canonicalUrl, String ref, Path cacheDir, boolean refresh) {
        return gitFetchBuildPlan(url, canonicalUrl, ref, cacheDir, refresh, /* requireJkToml */ true);
    }

    /** Like {@link #gitFetchBuildPlan(String, String, String, Path, boolean)} with optional jk.toml gate. */
    public static BuildPlan gitFetchBuildPlan(
            @Nullable String url,
            @Nullable String canonicalUrl,
            @Nullable String ref,
            Path cacheDir,
            boolean refresh,
            boolean requireJkToml) {
        Task fetch = Task.builder(TaskNames.FETCH_GIT)
                .forecast(StepForecast.RIDES)
                .kind(TaskKind.IO)
                .ticks(1)
                .execute(ctx -> {
                    ctx.label("git fetch " + url + " @ " + ref);
                    GitFetcher fetcher = new GitFetcher(JkStores.resolve("git"));
                    GitFetcher.Fetched fetched;
                    try {
                        fetched = fetchTagOrBranch(fetcher, url, canonicalUrl, ref, refresh);
                    } catch (IOException e) {
                        ctx.error("fetch", Errors.text(e));
                        throw new RuntimeException(e);
                    }
                    Path checkout = fetched.checkoutPath();
                    if (requireJkToml && !Files.exists(checkout.resolve(ManifestPaths.MANIFEST))) {
                        ctx.error("no-jk-toml", url + " has no jk.toml at " + ref);
                        throw new RuntimeException("no jk.toml in checkout");
                    }
                    ctx.put(CHECKOUT, checkout);
                    ctx.put(FETCHED_SHA, fetched.sha());
                    ctx.progress(1);
                })
                .build();
        return BuildPlan.builder("install-git-fetch")
                .stateKeys(CHECKOUT, FETCHED_SHA)
                .addTask(fetch)
                .build();
    }

    /** Try the user's ref as a tag first, then a branch. */
    private static GitFetcher.Fetched fetchTagOrBranch(
            GitFetcher fetcher,
            @Nullable String expanded,
            @Nullable String canonical,
            @Nullable String refStr,
            boolean refresh)
            throws IOException {
        String url = Objects.requireNonNull(canonical, "canonical git url");
        String origin = Objects.requireNonNull(expanded, "git url");
        String wanted = Objects.requireNonNull(refStr, "git ref");
        IOException tagFailure;
        try {
            GitSource asTag = new GitSource(url, origin, new GitRefSpec.Tag(wanted), null, true, false);
            return fetcher.fetch(asTag, refresh);
        } catch (IOException e) {
            tagFailure = e;
        }
        try {
            GitSource asBranch = new GitSource(url, origin, new GitRefSpec.Branch(wanted), null, true, false);
            return fetcher.fetch(asBranch, refresh);
        } catch (IOException branchFailure) {
            IOException wrapped = new IOException("ref `" + refStr + "` not found as tag or branch in " + expanded
                    + " (tag: " + tagFailure.getMessage() + "; branch: " + branchFailure.getMessage() + ")");
            wrapped.addSuppressed(tagFailure);
            wrapped.addSuppressed(branchFailure);
            throw wrapped;
        }
    }

    /** An install the policy refuses; the message says what to do. */
    private static final class Refusal extends IOException {
        Refusal(String message) {
            super(message);
        }
    }

    /** True for a Maven snapshot version, the one kind a repository slot may be replaced in. */
    static boolean isSnapshot(String version) {
        return version.endsWith("-SNAPSHOT");
    }

    /**
     * Where {@code project}'s install goes. A plugin worker always goes to {@code repos/jk-local}:
     * the launcher reads it there. Otherwise the {@code --destination} flag, then the project's {@code
     * [java.install] destination}, then {@code JK_INSTALL_DESTINATION}, then the machine's {@code
     * config.toml}, then {@code repos/jk-local}, or the Maven local repository on a machine whose
     * {@code [m2] integration} is {@code "share"}.
     */
    static InstallDestination destinationOf(JkBuild project, Path moduleRoot, @Nullable InstallDestination override) {
        if (PluginModule.isWorker(moduleRoot)) return InstallDestination.JK;
        if (override != null) return override;
        InstallDestination declared = project.project().installDestination();
        return declared != null ? declared : JkInstallConfig.resolve().destination();
    }

    public static boolean installsToM2(JkBuild project, Path dir, @Nullable InstallDestination override) {
        return destinationOf(project, dir, override) == InstallDestination.M2;
    }

    /**
     * Install the built thin jar and POM into one place: the Maven local repository (Maven's checksum
     * sidecars beside each file, for Maven and Gradle builds next to jk), or {@code repos/jk-local/}
     * for {@link InstallDestination#JK}. A Maven-local slot is written only when {@link #checkSlot}
     * allows it.
     *
     * @return the coordinate, destination and shas of the jar and POM bytes the destination holds after this call
     */
    static ModuleOutcome.Installed cacheInstallArtifact(
            JkBuild project,
            BuildLayout layout,
            Path cacheDir,
            @Nullable Path m2Dir,
            @Nullable InstallDestination override)
            throws IOException {
        var p = project.project();
        Coordinate coord = Coordinate.of(p.group(), p.name(), p.version());
        Path jar = layout.mainJar();
        String jarRelPath = MavenLayout.artifactPath(coord);
        String pomRelPath = MavenLayout.pomPath(coord);
        byte[] pomBytes = renderedPom(project, layout);
        InstallDestination destination = destinationOf(project, layout.moduleRoot(), override);

        if (destination == InstallDestination.JK) {
            ModuleOutcome.Installed.Change change =
                    checkShelfSlot(coord, Hashing.sha256Hex(jar), Hashing.sha256Hex(pomBytes));
            String jarSha = writeToLocalStore(cacheDir, jarRelPath, jar);
            String pomSha = writeBytesToLocalStore(cacheDir, pomRelPath, pomBytes);
            if (PluginModule.isWorker(layout.moduleRoot())) stageWorkerClosure(coord, cacheDir, jarRelPath);
            return new ModuleOutcome.Installed(coord.toGav(), jarSha, pomSha, destination, change);
        }

        String reason = ModuleJar.mavenRefusal(project, layout.moduleRoot());
        if (reason != null) throw new Refusal(reason);
        return installToM2(coord, jar, pomBytes, m2Attachments(layout), M2Dirs.repository(m2Dir));
    }

    /**
     * Installs {@code jar}, its POM and {@code attachments} (the {@code -sources} and {@code
     * -javadoc} jars, named as they go into the slot) into the Maven repository at {@code m2Root},
     * under jk's slot policy ({@link #checkSlot}): a slot another tool wrote, or a release with
     * other bytes, is refused. Public for the pack host, whose install action holds these files as
     * action outputs rather than under jk's {@link BuildLayout}.
     */
    public static ModuleOutcome.Installed installToM2(
            Coordinate coord, Path jar, byte[] pomBytes, List<Path> attachments, Path m2Root) throws IOException {
        String jarRelPath = MavenLayout.artifactPath(coord);
        String pomRelPath = MavenLayout.pomPath(coord);
        InstallDestination destination = InstallDestination.M2;
        Path m2Jar = m2Root.resolve(jarRelPath);
        Path m2Pom = m2Root.resolve(pomRelPath);
        String jarSha = Hashing.sha256Hex(jar);
        String pomSha = Hashing.sha256Hex(pomBytes);
        ModuleOutcome.Installed.Change change = checkSlot(coord, m2Root, jarSha, pomSha);
        for (Path source : attachments) {
            Path dest = m2Jar.resolveSibling(source.getFileName());
            if (!Files.exists(dest) || Files.mismatch(dest, source) == -1) continue;
            Path slot = Objects.requireNonNull(m2Jar.getParent());
            if (!M2InstallMemo.installedByJk(dest)) throw new Refusal(foreignSlot(coord, slot));
            if (!isSnapshot(coord.version())) throw new Refusal(releaseSlot(coord, slot));
        }
        if (change != ModuleOutcome.Installed.Change.UNCHANGED) {
            M2CompatWriter.MavenHashes jarH =
                    HeldOpen.replace(m2Jar, () -> M2CompatWriter.copyToM2AndHash(jar, m2Jar, m2Root));
            M2CompatWriter.writeMavenSidecars(m2Jar, jarH.sha1(), jarH.md5());
            M2CompatWriter.MavenHashes pomH =
                    HeldOpen.replace(m2Pom, () -> M2CompatWriter.writeBytesToM2(pomBytes, m2Pom, m2Root));
            M2CompatWriter.writeMavenSidecars(m2Pom, pomH.sha1(), pomH.md5());
            // Maven marks what its own install wrote with an empty repository id; any other id makes
            // a build without that repository refuse the file as one it cannot re-verify.
            Path slot = Objects.requireNonNull(m2Jar.getParent());
            M2CompatWriter.writeRemoteRepositories(slot, "", m2Jar.getFileName().toString());
            M2CompatWriter.writeRemoteRepositories(slot, "", m2Pom.getFileName().toString());
        }
        for (Path source : attachments) {
            Path dest = m2Jar.resolveSibling(source.getFileName());
            if (Files.exists(dest) && Files.mismatch(dest, source) == -1 && M2InstallMemo.installedByJk(dest)) {
                continue;
            }
            M2CompatWriter.MavenHashes hashes =
                    HeldOpen.replace(dest, () -> M2CompatWriter.copyToM2AndHash(source, dest, m2Root));
            M2CompatWriter.writeMavenSidecars(dest, hashes.sha1(), hashes.md5());
            M2CompatWriter.writeRemoteRepositories(
                    Objects.requireNonNull(dest.getParent()),
                    "",
                    dest.getFileName().toString());
        }
        recordOwnership(m2Root, coord, jarSha, pomSha);
        return new ModuleOutcome.Installed(coord.toGav(), jarSha, pomSha, destination, change);
    }

    /**
     * The install policy for a Maven-local slot, given the bytes about to be written. A slot with
     * other bytes than ours is refused unless the version is a snapshot and jk's own memo says the
     * slot still holds what jk wrote; a slot jk did not write is never replaced. With no memo (the
     * store that keeps it was wiped, or another jk home did the install) the slot's files speak for
     * themselves: each still bears the sidecar and {@code _remote.repositories} line jk install writes
     * ({@link M2InstallMemo#installedByJk}).
     *
     * @return {@code NEW} to write, {@code UNCHANGED} when both files already hold these bytes,
     *     {@code REPLACED} to overwrite a snapshot slot jk owns
     */
    private static ModuleOutcome.Installed.Change checkSlot(Coordinate coord, Path m2Root, String jarSha, String pomSha)
            throws IOException {
        Path m2Jar = m2Root.resolve(MavenLayout.artifactPath(coord));
        Path m2Pom = m2Root.resolve(MavenLayout.pomPath(coord));
        String jarOnDisk = Files.isRegularFile(m2Jar) ? Hashing.sha256Hex(m2Jar) : null;
        String pomOnDisk = Files.isRegularFile(m2Pom) ? Hashing.sha256Hex(m2Pom) : null;
        boolean differs = (jarOnDisk != null && !jarOnDisk.equalsIgnoreCase(jarSha))
                || (pomOnDisk != null && !pomOnDisk.equalsIgnoreCase(pomSha));
        if (differs) {
            M2InstallMemo memo = M2InstallMemo.read(M2InstallMemo.file(JkStores.store(), m2Root, coord))
                    .orElse(null);
            boolean owned = memo != null
                    ? memo.owns(jarOnDisk, pomOnDisk)
                    : (jarOnDisk == null || M2InstallMemo.installedByJk(m2Jar))
                            && (pomOnDisk == null || M2InstallMemo.installedByJk(m2Pom));
            Path dir = Objects.requireNonNull(m2Jar.getParent());
            if (!owned) throw new Refusal(foreignSlot(coord, dir));
            if (!isSnapshot(coord.version())) throw new Refusal(releaseSlot(coord, dir));
            return ModuleOutcome.Installed.Change.REPLACED;
        }
        return jarOnDisk != null && pomOnDisk != null
                ? ModuleOutcome.Installed.Change.UNCHANGED
                : ModuleOutcome.Installed.Change.NEW;
    }

    /** The files of one {@code repos/jk-local} slot, as they are on disk now. */
    private record ShelfSlot(
            @Nullable Path jar,
            @Nullable Path pom,
            @Nullable String jarSha,
            @Nullable String pomSha,
            boolean owned) {

        boolean empty() {
            return jar == null && pom == null;
        }

        Path dir() {
            return Objects.requireNonNull((jar != null ? jar : Objects.requireNonNull(pom)).getParent());
        }
    }

    /** {@code coord}'s slot in {@code repos/jk-local}; owned when every file still holds the bytes its memo recorded. */
    private static ShelfSlot shelfSlot(Coordinate coord) throws IOException {
        Path root = shelfRoot();
        String jarRel = MavenLayout.artifactPath(coord);
        String pomRel = MavenLayout.pomPath(coord);
        Path jar = Files.isRegularFile(root.resolve(jarRel)) ? root.resolve(jarRel) : null;
        Path pom = Files.isRegularFile(root.resolve(pomRel)) ? root.resolve(pomRel) : null;
        String jarSha = jar == null ? null : Hashing.sha256Hex(jar);
        String pomSha = pom == null ? null : Hashing.sha256Hex(pom);
        boolean owned = recorded(root, jarRel, jarSha) && recorded(root, pomRel, pomSha);
        return new ShelfSlot(jar, pom, jarSha, pomSha, owned);
    }

    /** True when {@code sha} is absent (nothing to disown) or the memo beside the file names exactly it. */
    private static boolean recorded(Path root, String rel, @Nullable String sha) {
        if (sha == null) return true;
        return ArtifactMemo.read(ArtifactMemo.jkPath(root, rel))
                .map(memo -> memo.sha256().equalsIgnoreCase(sha))
                .orElse(false);
    }

    /**
     * The install policy for a {@code repos/jk-local} slot, the same as for the Maven local
     * repository: other bytes in a slot jk wrote are replaced only for a snapshot, a release is
     * installed once, and a slot jk did not write is never replaced.
     */
    private static ModuleOutcome.Installed.Change checkShelfSlot(Coordinate coord, String jarSha, String pomSha)
            throws IOException {
        ShelfSlot slot = shelfSlot(coord);
        boolean differs = (slot.jarSha() != null && !slot.jarSha().equalsIgnoreCase(jarSha))
                || (slot.pomSha() != null && !slot.pomSha().equalsIgnoreCase(pomSha));
        if (differs) {
            if (!slot.owned()) throw new Refusal(foreignSlot(coord, slot.dir()));
            if (!isSnapshot(coord.version())) throw new Refusal(releaseSlot(coord, slot.dir()));
            return ModuleOutcome.Installed.Change.REPLACED;
        }
        return slot.jar() != null && slot.pom() != null
                ? ModuleOutcome.Installed.Change.UNCHANGED
                : ModuleOutcome.Installed.Change.NEW;
    }

    /** Remember that jk wrote {@code coord}'s files in {@code m2Root} with these bytes. */
    private static void recordOwnership(Path m2Root, Coordinate coord, String jarSha, String pomSha)
            throws IOException {
        new M2InstallMemo(coord.toGav(), jarSha, pomSha).write(M2InstallMemo.file(JkStores.store(), m2Root, coord));
    }

    private static String releaseSlot(Coordinate coord, Path dir) {
        return coord.toGav() + " is already installed in " + dir + " with other contents;"
                + " raise the version in jk.toml, or use jk install while you iterate";
    }

    private static String foreignSlot(Coordinate coord, Path dir) {
        return coord.toGav() + " is already in " + dir + ", but JumpKick did not install it;"
                + " delete that directory to let jk install replace it";
    }

    /**
     * Why a snapshot of {@code manifest} would be invisible, decided before anything is built: the
     * release it is a snapshot of is already installed where this install goes. A snapshot sorts
     * below its release, so any resolution that sees both takes the release and the snapshot jar is
     * never used. Null for a release, or when no such release is installed.
     */
    public static @Nullable String shadowedByRelease(
            JkBuild manifest, Path moduleDir, @Nullable Path m2Dir, @Nullable InstallDestination override) {
        var p = manifest.project();
        return shadowedByRelease(
                Coordinate.of(p.group(), p.name(), p.version()), destinationOf(manifest, moduleDir, override), m2Dir);
    }

    private static @Nullable String shadowedByRelease(
            Coordinate snapshot, InstallDestination destination, @Nullable Path m2Dir) {
        String version = snapshot.version();
        if (!isSnapshot(version)) return null;
        String base = version.substring(0, version.length() - SnapshotQualifier.SUFFIX.length());
        if (base.isBlank()) return null;
        Coordinate release = Coordinate.of(snapshot.group(), snapshot.artifact(), base);
        String jarRel = MavenLayout.artifactPath(release);
        String pomRel = MavenLayout.pomPath(release);
        boolean installed;
        if (destination == InstallDestination.JK) {
            Path shelf = shelfRoot();
            installed = Files.exists(shelf.resolve(jarRel)) || Files.exists(shelf.resolve(pomRel));
        } else {
            Path m2Root = M2Dirs.repository(m2Dir);
            installed = Files.exists(m2Root.resolve(jarRel)) || Files.exists(m2Root.resolve(pomRel));
        }
        if (!installed) return null;
        return snapshot.toGav() + " would be hidden by the release " + release.toGav()
                + " already installed; raise the version in jk.toml, or, at the release tag never pushed,"
                + " take the release back with `jk release --undo`";
    }

    /**
     * True when this module's thin jar and POM are already at the same SHA-256 in the place its
     * install goes. {@code m2Dir} is the {@code --m2-dir} root, the same one the install
     * writes to; null means {@link M2Dirs#localRepository()}.
     */
    public static boolean alreadyInstalled(
            JkBuild project,
            BuildLayout layout,
            Path cacheDir,
            @Nullable Path m2Dir,
            @Nullable InstallDestination override) {
        return installedShas(project, layout, cacheDir, m2Dir, override) != null;
    }

    /**
     * The shas the install destination already holds for this module's thin jar and rendered POM, as an
     * unchanged install; {@code null} when either is missing or differs from the tree's bytes.
     */
    static ModuleOutcome.@Nullable Installed installedShas(
            JkBuild project,
            BuildLayout layout,
            Path cacheDir,
            @Nullable Path m2Dir,
            @Nullable InstallDestination override) {
        if (project == null || layout == null) return null;
        Path jar = layout.mainJar();
        if (!Files.isRegularFile(jar)) return null;
        var p = project.project();
        Coordinate coord = Coordinate.of(p.group(), p.name(), p.version());
        String jarRel = MavenLayout.artifactPath(coord);
        String pomRel = MavenLayout.pomPath(coord);
        InstallDestination destination = destinationOf(project, layout.moduleRoot(), override);
        try {
            String jarHex = Hashing.sha256Hex(jar);
            String pomHex = Hashing.sha256Hex(renderedPom(project, layout));
            boolean held;
            if (destination == InstallDestination.JK) {
                RepoArtifactStore local = localStore(cacheDir);
                held = local.locate(jarRel, jarHex).isPresent()
                        && local.locate(pomRel, pomHex).isPresent();
            } else {
                Path m2 = M2Dirs.repository(m2Dir);
                held = sameBytes(m2.resolve(jarRel), jarHex)
                        && sameBytes(m2.resolve(pomRel), pomHex)
                        && m2AttachmentsInstalled(layout, m2.resolve(jarRel));
            }
            return held
                    ? new ModuleOutcome.Installed(
                            coord.toGav(), jarHex, pomHex, destination, ModuleOutcome.Installed.Change.UNCHANGED)
                    : null;
        } catch (RuntimeException | IOException e) {
            return null;
        }
    }

    private static List<Path> m2Attachments(BuildLayout layout) {
        return List.of(layout.sourcesJar(), layout.javadocJar()).stream()
                .filter(Files::isRegularFile)
                .toList();
    }

    private static boolean m2AttachmentsInstalled(BuildLayout layout, Path mainJar) throws IOException {
        for (Path source : m2Attachments(layout)) {
            Path installed = mainJar.resolveSibling(source.getFileName());
            if (!Files.isRegularFile(installed) || Files.mismatch(installed, source) != -1) return false;
        }
        return true;
    }

    private static boolean sameBytes(Path file, String sha256Hex) throws IOException {
        return Files.isRegularFile(file) && Hashing.sha256Hex(file).equalsIgnoreCase(sha256Hex);
    }

    /**
     * The sidecar POM jk writes beside a module's jar ({@link PackageSteps}), which a sibling's
     * worker launch reads its runtime classpath from; public for the pack host, which writes it
     * beside the jar it builds.
     */
    public static byte[] renderedPomBytes(JkBuild project, BuildLayout layout) {
        return renderedPom(project, layout);
    }

    /**
     * As {@link #renderedPomBytes(JkBuild, BuildLayout)} for a module whose lock is in hand rather
     * than on disk under jk's layout (the pack host's members outside a jk workspace): the lock's
     * pins and runtime closure, with {@code siblings} ({@code group:artifact}) as the workspace's.
     */
    public static byte[] renderedPomBytes(JkBuild project, @Nullable Lockfile lock, Set<String> siblings) {
        return PublishablePom.render(project, null, siblings, lockPins(lock), lockClosure(project, lock))
                .xml()
                .getBytes(StandardCharsets.UTF_8);
    }

    private static byte[] renderedPom(JkBuild project, BuildLayout layout) {
        Path moduleRoot = layout.moduleRoot();
        // Worker jars vendor workspace MAIN siblings (plugin-sdk / host). Those edges must not
        // appear on the sidecar / install POM — otherwise PomRuntimeClasspath looks for a
        // coordinate whose classes are already inside the jar.
        JkBuild forPom = omitVendoredWorkerSiblings(project, moduleRoot);
        Lockfile lock = lockOf(moduleRoot);
        String pomXml = PublishablePom.render(
                        forPom,
                        null,
                        WorkspaceResolve.siblingCoordinates(moduleRoot),
                        lockPins(lock),
                        lockClosure(forPom, lock))
                .xml();
        return pomXml.getBytes(StandardCharsets.UTF_8);
    }

    /**
     * The runtime closure the lock resolved for {@code forPom}: every artifact reachable from its
     * MAIN / RUNTIME / EXPORT declarations along the lock's dependency edges, at the locked
     * version. The installed POM manages these versions so a classpath rebuilt from it — a worker
     * launch — is the closure the module was compiled and tested against, not whatever each
     * transitive POM asks for. Empty when the module is unlocked or declares nothing the lock
     * carries.
     */
    static List<Coordinate> lockClosure(JkBuild forPom, @Nullable Lockfile lock) {
        if (lock == null) return List.of();
        LockGraph graph = LockGraph.forLock(lock);
        Map<String, Coordinate> out = new LinkedHashMap<>();
        Deque<Lockfile.Artifact> queue = new ArrayDeque<>();
        for (Scope scope : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)) {
            for (Dependency d : forPom.dependencies().of(scope)) {
                if (d.isWorkspace()) continue;
                Lockfile.Artifact root = graph.artifact(d.packageKey());
                if (root == null) root = graph.artifact(d.module());
                if (root != null && !out.containsKey(root.name())) {
                    out.put(root.name(), root.coordinate());
                    queue.add(root);
                }
            }
        }
        while (!queue.isEmpty()) {
            Lockfile.Artifact current = queue.poll();
            for (String child : graph.forward(current.name())) {
                Lockfile.Artifact next = graph.artifact(child);
                if (next == null || out.containsKey(next.name())) continue;
                out.put(next.name(), next.coordinate());
                queue.add(next);
            }
        }
        return List.copyOf(out.values());
    }

    /**
     * The module's view of its lock, or null when it has none or it does not read. A workspace
     * lock holds a row per member graph wherever the graphs differ; the module's POM reads its own.
     */
    static @Nullable Lockfile lockOf(Path moduleDir) {
        try {
            Path lockFile = LockPaths.lockFile(moduleDir);
            if (lockFile == null || !Files.isRegularFile(lockFile)) return null;
            return MemberRows.view(LockfileReader.read(lockFile), lockFile, moduleDir);
        } catch (Exception e) {
            return null;
        }
    }

    /**
     * Replace MAIN / RUNTIME / EXPORT edges to workspace siblings, in a worker's POM view, with
     * what those siblings need from <em>outside</em> the workspace. Libraries are untouched — they
     * keep sibling deps so consumers can resolve them.
     *
     * <p>A worker jar vendors its workspace siblings' classes, so naming the sibling in the POM
     * would send a consumer looking for a coordinate that is already inside the jar. Dropping the
     * edge outright is not the answer either: the vendored
     * classes still have third-party dependencies of their own, and nothing else declares them.
     * That is how {@code jk-auditor} came to ship {@code LockfileReader} — vendored from
     * {@code jk-core} — with no mention of tomlj anywhere, and die on the first lockfile it read.
     *
     * <p>So each sibling edge is replaced by that sibling's own non-sibling edges, transitively:
     * what the jar carries is elided, what it still needs is declared.
     */
    static JkBuild omitVendoredWorkerSiblings(JkBuild project, Path moduleRoot) {
        if (project == null || moduleRoot == null || !PluginModule.isWorker(moduleRoot)) {
            return project;
        }
        Set<String> siblings = WorkspaceResolve.siblingCoordinates(moduleRoot);
        if (siblings.isEmpty()) return project;
        Map<String, JkBuild> manifests = WorkspaceResolve.siblingManifests(moduleRoot);
        Map<Scope, List<Dependency>> by = new LinkedHashMap<>();
        boolean changed = false;
        for (Scope scope : Scope.values()) {
            List<Dependency> deps = project.dependencies().of(scope);
            if (deps.isEmpty()) continue;
            boolean strip = scope == Scope.MAIN || scope == Scope.RUNTIME || scope == Scope.EXPORT;
            if (!strip) {
                by.put(scope, deps);
                continue;
            }
            Map<String, Dependency> kept = new LinkedHashMap<>();
            for (Dependency d : deps) {
                JkBuild vendored = siblingOf(d, siblings, manifests);
                if (vendored != null || isSibling(d, siblings)) {
                    changed = true;
                    hoistVendored(vendored, siblings, manifests, new LinkedHashSet<>(), kept);
                    continue;
                }
                kept.putIfAbsent(d.module(), d);
            }
            if (!kept.isEmpty()) by.put(scope, List.copyOf(kept.values()));
            else changed = true;
        }
        return changed ? project.withDependencyScopes(by) : project;
    }

    /**
     * Collect {@code coord}'s non-sibling MAIN / RUNTIME / EXPORT edges into {@code out}, following
     * sibling edges through. {@code seen} makes a workspace cycle terminate rather than recurse;
     * a sibling whose manifest could not be loaded contributes nothing, which is the same
     * best-effort posture {@link WorkspaceResolve#siblingCoordinates} takes.
     */
    private static void hoistVendored(
            @Nullable JkBuild sibling,
            Set<String> siblings,
            Map<String, JkBuild> manifests,
            Set<String> seen,
            Map<String, Dependency> out) {
        if (sibling == null) return;
        if (!seen.add(sibling.project().group() + ":" + sibling.project().name())) return;
        for (Scope scope : List.of(Scope.MAIN, Scope.RUNTIME, Scope.EXPORT)) {
            for (Dependency d : sibling.dependencies().of(scope)) {
                JkBuild next = siblingOf(d, siblings, manifests);
                if (next != null) hoistVendored(next, siblings, manifests, seen, out);
                // A sibling edge whose manifest would not load contributes nothing — never the
                // raw `workspace:<name>` placeholder, which no consumer could resolve.
                else if (!isSibling(d, siblings)) out.putIfAbsent(d.module(), d);
            }
        }
    }

    /** True when {@code d} names a workspace member, in either spelling. */
    private static boolean isSibling(Dependency d, Set<String> siblings) {
        return d.isWorkspace() || siblings.contains(d.module());
    }

    /** The member {@code d} names, resolved through either spelling; {@code null} when it names none. */
    private static @Nullable JkBuild siblingOf(Dependency d, Set<String> siblings, Map<String, JkBuild> manifests) {
        if (!isSibling(d, siblings)) return null;
        JkBuild byCoord = manifests.get(d.module());
        return byCoord != null ? byCoord : manifests.get(d.library());
    }

    /** Exact versions from the module's lock, keyed by {@code group:artifact}. Empty when unlocked. */
    static Map<String, String> lockPins(Path moduleDir) {
        return lockPins(lockOf(moduleDir));
    }

    static Map<String, String> lockPins(@Nullable Lockfile lock) {
        if (lock == null) return Map.of();
        Map<String, String> out = new LinkedHashMap<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (a.name() != null
                    && !a.name().isBlank()
                    && a.version() != null
                    && !a.version().isBlank()) {
                out.put(a.name(), a.version());
            }
        }
        for (ModuleEntry m : lock.modules()) {
            out.put(m.group() + ":" + m.name(), SnapshotQualifier.version(m.version()));
        }
        return out;
    }

    /**
     * Record {@code engineSha256} as the packager of {@code coord}'s shelved jar and POM whose
     * bytes this install found already on the shelf. The packager a memo names is the engine that
     * produced those bytes or last verified them, so a shelf that an install under the home's
     * engine has been over stops reading as another engine's — the row {@code jk doctor} draws
     * from it is then a standing symptom only for a shelf no such install has touched. No-op for
     * an engine without an identity (a classes directory) or a memo that is not there.
     */
    static void stampShelfPackager(Coordinate coord, String engineSha256) {
        if (engineSha256 == null || engineSha256.isEmpty()) return;
        Path root = JkStores.store().resolve("repos").resolve(RepoArtifactResolver.JK_LOCAL);
        for (String rel : List.of(MavenLayout.artifactPath(coord), MavenLayout.pomPath(coord))) {
            Path memoFile = ArtifactMemo.jkPath(root, rel);
            ArtifactMemo memo = ArtifactMemo.read(memoFile).orElse(null);
            if (memo == null || engineSha256.equalsIgnoreCase(memo.packagedBy())) continue;
            try {
                memo.withPackagedBy(engineSha256).write(memoFile);
            } catch (IOException e) {
                Log.warn("jk: warning: could not record the packaging engine in " + memoFile + ": " + e.getMessage());
            }
        }
    }

    /**
     * Walk the shelved worker's POM graph now, while the remotes are reachable, so every POM and
     * jar its launch needs is in the store before the first fork — a fork resolves from disk and
     * never over the network. A closure that does not resolve fails the install here, naming the
     * gap, rather than the worker later.
     */
    static void stageWorkerClosure(Coordinate coord, Path cacheDir, String jarRelPath) throws IOException {
        Path shelved = localStore(cacheDir)
                .locate(jarRelPath)
                .orElseThrow(() -> new IOException("worker " + coord + " was not shelved under repos/jk-local"));
        try {
            PomRuntimeClasspath.stage(shelved);
        } catch (IllegalStateException e) {
            throw new IOException(
                    "worker " + coord + " installed, but its launch classpath does not resolve: " + e.getMessage(), e);
        }
    }

    /**
     * See {@link RepoArtifactStore#writeToLocalStore} — the one shared local-install write, routed
     * to the store root.
     *
     * @return the sha256 of the published bytes
     */
    public static String writeToLocalStore(Path cacheDir, String relativePath, Path source) throws IOException {
        // The shelf records which engine packaged it: this one.
        String engine = BuildIdentity.codeSha256();
        return RepoArtifactStore.writeToLocalStore(
                JkStores.store(), relativePath, source, engine.isEmpty() ? null : engine);
    }

    private static RepoArtifactStore localStore(Path cacheDir) {
        return localShelf();
    }

    /** The directory of {@code repos/jk-local}, whatever its memos say about the files in it. */
    private static Path shelfRoot() {
        return JkStores.store().resolve("repos").resolve(RepoArtifactResolver.JK_LOCAL);
    }

    private static RepoArtifactStore localShelf() {
        return RepoArtifactStore.forStoreId(JkStores.store(), RepoArtifactResolver.JK_LOCAL);
    }

    /**
     * Write byte content into {@code repos/jk-local/} as a full-store entry with a {@code .jk} memo.
     *
     * @return the sha256 of the published bytes
     */
    private static String writeBytesToLocalStore(Path cacheDir, String relativePath, byte[] content)
            throws IOException {
        Path tmp = Files.createTempFile("jk-install-", ".bin");
        try {
            Files.write(tmp, content);
            return writeToLocalStore(cacheDir, relativePath, tmp);
        } finally {
            Files.deleteIfExists(tmp);
        }
    }
}
