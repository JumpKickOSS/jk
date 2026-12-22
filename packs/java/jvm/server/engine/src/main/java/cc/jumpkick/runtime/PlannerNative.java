// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static cc.jumpkick.runtime.BuildPlanner.*;
import static cc.jumpkick.runtime.PackagedClasses.assemblyDependencyJars;
import static cc.jumpkick.runtime.PackagingCache.restorePackaged;
import static cc.jumpkick.runtime.PackagingCache.storePackaged;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.engine.plugin.HeapNotes;
import cc.jumpkick.engine.plugin.HeapScope;
import cc.jumpkick.engine.plugin.JvmOptions;
import cc.jumpkick.engine.plugin.LearnedHeaps;
import cc.jumpkick.engine.plugin.NativeHeap;
import cc.jumpkick.engine.plugin.WorkerExit;
import cc.jumpkick.engine.plugin.WorkerFate;
import cc.jumpkick.engine.plugin.WorkerLeases;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.run.BuildStage;
import cc.jumpkick.run.StepForecast;
import cc.jumpkick.run.Task;
import cc.jumpkick.run.TaskContext;
import cc.jumpkick.run.TaskForecast;
import cc.jumpkick.run.TaskKind;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.runtime.base.Perf;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import cc.jumpkick.runtime.base.RunMeasures;
import cc.jumpkick.surface.TrainLayout;
import cc.jumpkick.task.ActionKey;
import cc.jumpkick.task.ClasspathFingerprint;
import cc.jumpkick.task.InputGuard;
import cc.jumpkick.task.JdkToolchain;
import cc.jumpkick.task.KeyContract;
import cc.jumpkick.task.KeyOwner;
import cc.jumpkick.task.RecordToolchain;
import cc.jumpkick.tool.GraalHomeLookup;
import cc.jumpkick.tool.NativeImageDriver;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicLong;
import org.jspecify.annotations.Nullable;

/**
 * native-image tail and Graal home resolution.
 */
public final class PlannerNative {

    private PlannerNative() {}

    public static Task nativeStep(
            Path dir,
            Path cache,
            Path lockFile,
            @Nullable Path jdksDir,
            @Nullable Path graalHome,
            @Nullable String mainOverride,
            List<String> extraArgs) {
        return nativeStep(dir, cache, lockFile, jdksDir, graalHome, mainOverride, extraArgs, true);
    }

    /**
     * @param allowShared when {@code false} ({@code jk native}), missing / several mains fail
     *     instead of emitting a {@code --shared} library
     */
    public static Task nativeStep(
            Path dir,
            Path cache,
            Path lockFile,
            @Nullable Path jdksDir,
            @Nullable Path graalHome,
            @Nullable String mainOverride,
            List<String> extraArgs,
            boolean allowShared) {
        // Install / native plans never run under verify's ephemeral scratch — persist.
        final boolean persist = true;
        List<String> extra = extraArgs == null ? List.of() : extraArgs;
        return Task.builder(TaskNames.NATIVE_IMAGE)
                .forecast(StepForecast.priced(
                        s -> forecast(ForecastScope.of(s), jdksDir, graalHome, mainOverride, extra, allowShared)))
                .stage(BuildStage.NATIVE)
                .label("Native")
                .kind(TaskKind.IO)
                .requires(TaskNames.PACKAGE_JAR)
                .weight(() -> EffortWeights.nativeWeight(dir))
                // Ease the weight slice over expected wall while Graal stages tick sparsely —
                // without this the bar sits near 100% for most of a multi-minute native-image.
                .interpolated()
                .ticks(10) // preamble(1) + 8 native-image stages + done(1)
                .execute(ctx -> runNativeImage(
                        ctx, dir, cache, lockFile, jdksDir, graalHome, mainOverride, extra, allowShared, persist))
                .build();
    }

    /** The step body: preflight, main class, output, args, classpath, metadata, cache, run, store. */
    private static void runNativeImage(
            TaskContext ctx,
            Path dir,
            Path cache,
            Path lockFile,
            @Nullable Path jdksDir,
            @Nullable Path graalHome,
            @Nullable String mainOverride,
            List<String> extra,
            boolean allowShared,
            boolean persist)
            throws Exception {
        JkBuild project = ctx.require(MODULE).project();
        BuildLayout layout = ctx.require(MODULE).layout();
        Path mainJar = layout.mainJar();
        if (!Files.exists(mainJar)) {
            ctx.error("native", "jar not found at " + mainJar);
            throw new RuntimeException("missing main jar for native-image");
        }
        // The same resolution the forecast makes (forecast below), so both key one image alike.
        KeyInputs in = keyInputs(
                KeyEnv.of(ctx),
                project,
                dir,
                layout,
                cache,
                lockFile,
                jdksDir,
                graalHome,
                mainOverride,
                extra,
                allowShared);
        Path javaHome = in.javaHome();
        String mainClass = in.mainClass();
        boolean shared = in.shared();
        Path out = in.out();
        Files.createDirectories(out.getParent());
        Path frameworkSources = in.frameworkSources();
        List<String> allArgs = in.args();
        List<Path> classpath = in.classpath();
        ReachabilityArgs reach = new ReachabilityArgs(allArgs, in.metadataDirs());
        InputGuard guard = InputGuard.of(classpath);
        ImageKey key = imageKey(in, ClasspathFingerprint.ON_DISK);
        Perf.note("live-native " + out, "key", key.key());
        if (!shared && restorePackaged(cache, key.key(), out.getParent())) {
            // Shrink only: cache restore is a token touch. Never reweight *up* mid-run
            // (bar must not jump; accurate native weight is reserved up front).
            ctx.reweight(EffortWeights.RESTORE);
            PackagingCache.recordBundled(layout, TaskNames.NATIVE_IMAGE, classpath);
            ctx.label(out.getFileName() + " up-to-date");
            ctx.cached();
            ctx.progress(1);
            return;
        }
        reserveNativeWeight(ctx, dir, classpath, out);
        runDriver(
                ctx,
                project,
                dir,
                layout,
                javaHome,
                frameworkSources,
                allArgs,
                classpath,
                reach.metadataDirs(),
                mainClass,
                out,
                shared);
        // Final tick: completes the last native-image step (or the only tick
        // when no progress headers were emitted).
        ctx.progress(1);
        if (!shared) {
            if (!Files.isRegularFile(out)) {
                throw new IOException("native-image reported success but produced no binary at " + out);
            }
            storePackaged(
                    ctx,
                    guard,
                    cache,
                    key.task(),
                    key.key(),
                    key.tokens(),
                    out.getParent(),
                    List.of(out),
                    persist,
                    List.of());
        }
        // A shared library is linked on every run of the step, but only a scheduled module runs it:
        // the record is what schedules it once a sibling jar it linked has moved.
        PackagingCache.recordBundled(layout, TaskNames.NATIVE_IMAGE, classpath);
    }

    /**
     * Fail-fast: verify native-image is available before compilation has already run and the user
     * has waited for potentially minutes. Resolution: the client-resolved home → the request's
     * $GRAALVM_HOME → the installed Graal the CLI would have picked (spec, lock pin, jk jdk graal
     * pointer, policy) → project JDK → running JVM. jk build, jk install and jk native all ship the
     * first for every module that links a native image; a build submitted over HTTP or MCP ships
     * none, and the third tier is what keeps it from linking against whatever the daemon's shell
     * knew.
     */
    private static Path preflightNativeImageHome(
            KeyEnv ctx, JkBuild project, @Nullable Path graalHome, Path dir, @Nullable Path jdksDir) throws Exception {
        GraalSearch search = searchNativeImageHome(graalHome, dir, jdksDir, project.graal());
        // The request's environment, not this process's. The engine is a daemon: System.getenv
        // here answers from whichever shell started it, possibly days ago, and a $GRAALVM_HOME or
        // a $PATH that the user's shell never had must not decide what a build links with — nor
        // appear in the failure as though it had been consulted.
        if (NativeImageDriver.resolve(search.home(), BuildEnv.forModule(dir)).isEmpty()) {
            ctx.error("native", Errors.text(NativeImageDriver.notFoundError(search.checked())));
            throw new RuntimeException("native-image not found");
        }
        return search.home();
    }

    /**
     * Resolution order: --main CLI flag > [native].main > [application].main. A resolvable main →
     * executable; none → shared library (--shared) on jk build, returned as null. jk native requires
     * a unique main (allowShared=false).
     */
    private static @Nullable String resolveMainClass(
            KeyEnv ctx,
            JkBuild project,
            Path dir,
            BuildLayout layout,
            JkBuild.NativeConfig nativeCfg,
            @Nullable String mainOverride,
            boolean allowShared)
            throws Exception {
        String mainClass = (mainOverride != null && !mainOverride.isBlank())
                ? mainOverride
                : (nativeCfg.mainClass() != null ? nativeCfg.mainClass() : project.mainClass());
        if (mainClass == null || mainClass.isBlank()) {
            boolean scan = !allowShared
                    || PluginBuild.shape(project, dir).map(sh -> sh.mainScan()).orElse(false);
            if (scan) {
                try {
                    mainClass = cc.jumpkick.layout.MainClassScanner.scanUnique(layout.classesDir());
                } catch (cc.jumpkick.layout.MainClassScanner.AmbiguousMainException e) {
                    ctx.error("native", cc.jumpkick.layout.NativePreflight.MANY_MAINS);
                    throw new RuntimeException(cc.jumpkick.layout.NativePreflight.MANY_MAINS);
                } catch (cc.jumpkick.layout.MainClassScanner.NoMainFoundException e) {
                    if (!allowShared) {
                        ctx.error("native", cc.jumpkick.layout.NativePreflight.NO_MAIN);
                        throw new RuntimeException(cc.jumpkick.layout.NativePreflight.NO_MAIN);
                    }
                    mainClass = null;
                }
            }
        }
        if (mainClass == null || mainClass.isBlank()) {
            if (!allowShared) {
                ctx.error("native", cc.jumpkick.layout.NativePreflight.NO_MAIN);
                throw new RuntimeException(cc.jumpkick.layout.NativePreflight.NO_MAIN);
            }
            return null;
        }
        return mainClass;
    }

    /**
     * Output path: [native].name overrides the artifact-derived name. Executable →
     * target/<name>[.exe]; library → target/lib<name> (native-image appends the platform
     * extension.so/.dylib/.dll and emits C headers).
     */
    private static Path outputPath(BuildLayout layout, JkBuild.NativeConfig nativeCfg, boolean shared) {
        if (shared) {
            if (nativeCfg.name() != null) {
                String nm = nativeCfg.name();
                return layout.moduleTargetDir().resolve(nm.startsWith("lib") ? nm : "lib" + nm);
            }
            return layout.nativeLibrary();
        }
        // Includes [native].name and the Windows .exe suffix — the file
        // native-image writes, which the action cache stores.
        return layout.nativeBinary();
    }

    /**
     * The native-image sources a framework computed for its own invocation, or null when jk builds
     * the image from the classpath. A framework that computed its own invocation gets none of jk's
     * automatic additions. Its list is complete by construction — Quarkus even passes
     * --exclude-config to suppress library metadata it does not want, and layering the community
     * metadata repository on top of that reintroduces exactly what it excluded. `[native] args` and
     * CLI extras still apply: those are the user speaking, not jk guessing.
     */
    private static @Nullable Path frameworkSources(
            KeyEnv ctx, JkBuild project, Path dir, Path cache, BuildLayout layout) throws Exception {
        Path frameworkSources = nativeImageSourcesDir(project, dir, cache, layout);
        if (frameworkSources == null && packagerDeclaresNativeSources(project, dir)) {
            // The packager owns the native invocation but its augment ran in
            // JVM mode — without a [native] table the build never asked for native
            // sources. Falling through to the generic classpath build is exactly the
            // "main entry point not found" failure  fixed; fail with the cure
            // instead.
            String msg =
                    "no native-image sources produced; add an empty [native] table to jk.toml and" + " rerun jk native";
            ctx.error("native-sources-missing", msg);
            throw new RuntimeException(msg);
        }
        return frameworkSources;
    }

    /**
     * Args, least specific first so the more specific wins on conflict: what the active plugins'
     * frameworks require (class-initialization policy, which no amount of reachability metadata
     * expresses), then [native].args, then the CLI's trailing args.
     */
    private static List<String> imageArgs(
            KeyEnv ctx,
            JkBuild project,
            Path dir,
            JkBuild.NativeConfig nativeCfg,
            List<String> extra,
            @Nullable Path frameworkSources)
            throws Exception {
        List<String> pluginNativeArgs = frameworkSources != null
                ? List.of()
                : cc.jumpkick.plugin.manifest.PluginContributions.nativeArgs(project, dir);
        if (!pluginNativeArgs.isEmpty()) {
            ctx.label(pluginNativeArgs.size() + " native-image " + (pluginNativeArgs.size() == 1 ? "arg" : "args")
                    + " from plugins");
        }
        List<String> allArgs = new ArrayList<>(pluginNativeArgs);
        allArgs.addAll(PackagingKeys.nativeCommitArgs(project, dir));
        allArgs.addAll(nativeCfg.args());
        allArgs.addAll(extra);
        return allArgs;
    }

    /** The image classpath: the jar (or a classes-run packager's exploded output) plus the runtime closure. */
    private static List<Path> imageClasspath(
            JkBuild project, Path dir, Path cache, Path lockFile, BuildLayout layout, Path mainJar) throws Exception {
        List<Path> classpath = new ArrayList<>();
        if (PluginBuild.shape(project, dir).map(sh -> sh.classesRun()).orElse(false)) {
            // A classes-run packager's jar is not classpath-able (e.g. Boot's
            // BOOT-INF nesting) — native-image gets the exploded classes plus
            // whatever the plugin's steps contributed (generated classes +
            // META-INF/native-image hints), produced just before this step.
            classpath.add(layout.classesDir());
            var plugins = ActivePlugins.declared(project, dir, cache, layout.moduleTargetDir());
            if (plugins != null) {
                for (Path contributed : PluginBuild.contributedDirs(plugins.decls(), layout)) {
                    if (Files.isDirectory(contributed)) classpath.add(contributed);
                }
            }
        } else {
            classpath.add(mainJar);
        }
        // Module-scoped runtime closure + workspace sibling jars.
        for (Path p : assemblyDependencyJars(dir, project, lockFile, cache)) {
            if (!classpath.contains(p)) classpath.add(p);
        }
        return classpath;
    }

    /**
     * Reachability metadata (general, not Boot-specific): third-party libs publish native-image
     * config to the GraalVM metadata repository rather than their own jars. Matched dirs ride
     * -H:ConfigurationFileDirectories; unavailable (offline) degrades to building without it.
     * Trained reachability from `jk train` (target/train/merged/reachability) goes first. Returns
     * the args with the metadata flags prepended, or unchanged when there is none, beside the
     * repository dirs the flag names.
     */
    private static ReachabilityArgs withReachabilityMetadata(
            KeyEnv ctx,
            Path dir,
            JkBuild project,
            BuildLayout layout,
            Path lockFile,
            Path javaHome,
            @Nullable Path frameworkSources,
            List<String> allArgs)
            throws Exception {
        List<Path> metadataDirs = List.of();
        if (Files.exists(lockFile)) {
            Lockfile metaLock = LockfileReader.read(lockFile);
            // Local only for the forecast: an unextracted repository is an input it cannot see, never
            // "build without metadata" (the build would fetch it, and key the image with it).
            Lockfile.NativeMetadata pin = metaLock.nativeMetadata();
            if (!ctx.mayFetch() && pin != null && !ReachabilityMetadata.extracted(JkStores.store(), pin)) {
                throw new NotLocal("reachability metadata " + pin.version() + " is not extracted yet");
            }
            cc.jumpkick.repo.RepoGroup metaRepos = RepoGroupBuilder.buildFor(project, null, JkStores.storeCas());
            metadataDirs = ReachabilityMetadata.dirs(ReachabilityMetadata.configs(
                    JkStores.store(),
                    metaRepos,
                    metaLock.nativeMetadata(),
                    metadataArtifacts(metaLock),
                    msg -> ctx.label(msg)));
        }
        if (frameworkSources != null) {
            metadataDirs = List.of();
        }
        List<Path> repositoryDirs = List.copyOf(metadataDirs);
        Path trainReach = trainReachabilityDir(layout);
        if (trainReach != null) {
            ArrayList<Path> withTrain = new ArrayList<>(metadataDirs);
            withTrain.add(0, trainReach);
            metadataDirs = withTrain;
            // Refuse to native-build on stale train outputs when configured.
            try {
                var trainCfg = cc.jumpkick.config.JkBuildParser.trainConfig(ManifestPaths.manifestIn(dir));
                String stale = TrainRunner.staleReason(dir, project, layout, lockFile, javaHome, trainCfg);
                if (stale != null) {
                    ctx.error("train-stale", stale);
                    throw new RuntimeException(stale);
                }
            } catch (IOException e) {
                throw new RuntimeException(e);
            }
        }
        if (metadataDirs.isEmpty()) return new ReachabilityArgs(allArgs, repositoryDirs);
        StringBuilder dirsArg = new StringBuilder();
        for (Path d : metadataDirs) {
            if (dirsArg.length() > 0) dirsArg.append(',');
            dirsArg.append(d.toAbsolutePath());
        }
        // Prepended (before [native].args + CLI extras) so user flags win;
        // the unlock pair scopes the experimental option to just this flag.
        List<String> withMeta = new ArrayList<>();
        withMeta.add("-H:+UnlockExperimentalVMOptions");
        withMeta.add("-H:ConfigurationFileDirectories=" + dirsArg);
        withMeta.add("-H:-UnlockExperimentalVMOptions");
        withMeta.addAll(allArgs);
        return new ReachabilityArgs(withMeta, repositoryDirs);
    }

    /**
     * The lock entries the metadata repository is matched against: every runtime artifact the lock
     * pins a checksum for, in lock order, which is the order the image key lists their dirs in.
     */
    static List<Lockfile.Artifact> metadataArtifacts(Lockfile lock) {
        List<Lockfile.Artifact> runtimeArtifacts = new ArrayList<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (a.inAnyScope(ClasspathResolver.RUNTIME) && a.checksum() != null) runtimeArtifacts.add(a);
        }
        return runtimeArtifacts;
    }

    /** The image args with the metadata flag in front, and the metadata-repository dirs it names. */
    private record ReachabilityArgs(List<String> args, List<Path> metadataDirs) {}

    /**
     * The trained reachability metadata {@code jk train} merged under the module target, when it
     * is complete enough to feed native-image; {@code null} otherwise. One predicate for both the
     * args that name the dir and the key that must follow its content.
     */
    static @Nullable Path trainReachabilityDir(BuildLayout layout) {
        Path trainReach = layout.moduleTargetDir()
                .resolve(TrainLayout.ROOT)
                .resolve("merged")
                .resolve(TrainLayout.REACHABILITY);
        boolean present =
                Files.isDirectory(trainReach) && Files.isRegularFile(trainReach.resolve("reachability-metadata.json"));
        return present ? trainReach : null;
    }

    /** An executable image's packaging-cache identity: task id, action key and the tokens behind it. */
    record ImageKey(String task, String key, List<String> tokens) {}

    /**
     * Packaging cache (executable only): the binary is a pure function of the runtime classpath,
     * the build args, the main class, the GraalVM toolchain and the content of every reachability
     * metadata dir the args name — the trained one and each metadata-repository dir. Shared
     * libraries (+ generated C headers) aren't cached yet.
     */
    /** The image's key from its resolved inputs, the classpath read through {@code identity}. */
    @KeyOwner(step = TaskNames.NATIVE_IMAGE)
    static ImageKey imageKey(KeyInputs in, ClasspathFingerprint.EntryIdentity identity) throws Exception {
        return imageKey(
                in.javaHome(),
                in.classpath(),
                in.args(),
                in.mainClass(),
                in.shared(),
                in.out(),
                in.frameworkSources(),
                in.trainReach(),
                in.metadataDirs(),
                identity);
    }

    /**
     * The key, with each classpath entry read through {@code identity}: the step reads what is on
     * disk; the forecast reads a wiped jar as the one the build restores before it keys on it.
     */
    @KeyOwner(step = TaskNames.NATIVE_IMAGE)
    static ImageKey imageKey(
            Path javaHome,
            List<Path> classpath,
            List<String> allArgs,
            @Nullable String mainClass,
            boolean shared,
            Path out,
            @Nullable Path frameworkSources,
            @Nullable Path trainReach,
            List<Path> metadataDirs,
            ClasspathFingerprint.EntryIdentity identity)
            throws Exception {
        // The toolchain and the platform the image is for: a native binary runs on one OS and
        // architecture. A home with no release file keys its content, never the machine's path.
        String graalTok = JdkToolchain.token(javaHome);
        List<String> nativeTokens = new ArrayList<>(ClasspathFingerprint.orderedLines("cp", classpath, identity));
        nativeTokens.addAll(List.of(
                "args:" + ActionKey.optionsToken(allArgs),
                "main:" + (mainClass == null ? "" : mainClass),
                "shared:" + shared,
                "out:" + out.getFileName(),
                "graal:" + graalTok,
                RecordToolchain.TARGET_TOKEN + JdkToolchain.target(javaHome),
                // Framework mode consumes the whole native-sources tree (computed args,
                // runner jar) — a plugin-only change to it must miss the cache.
                "framework:" + (frameworkSources == null ? "" : ClasspathFingerprint.entry(frameworkSources)),
                // The args name the train dir by path; its content is what shapes the image, so a
                // `jk train` with another workload must miss the cache rather than restore the
                // binary the previous workload produced.
                "train:" + (trainReach == null ? "" : ClasspathFingerprint.entry(trainReach))));
        // The args spell a metadata-repository dir without its repository release; the content is
        // what shapes the image, so a lock that bumps the release behind the same artifact version
        // must miss the cache.
        for (Path dir : metadataDirs) nativeTokens.add("metadata:" + ClasspathFingerprint.entry(dir));
        String nTask = ActionKey.qualifiedTaskId(TaskNames.NATIVE_IMAGE, out);
        // The engine code in the key is the code that runs native-image, not the whole engine: a
        // reinstall links under the previous engine, and the next build under the new one
        // restores that image.
        String nKey = ActionKey.forArtifact(nTask, KeyContract.NATIVE.keyVersion(), nativeTokens);
        return new ImageKey(nTask, nKey, nativeTokens);
    }

    /** Effective size (app full + discounted deps) for ETA learning / reweight, and the human label. */
    private static void reserveNativeWeight(TaskContext ctx, Path dir, List<Path> classpath, Path out)
            throws Exception {
        long effectiveBytes = NativeEffort.estimateInputBytes(dir);
        if (effectiveBytes < 1024) effectiveBytes = NativeEffort.sumExistingBytes(classpath);
        RunMeasures measures = RunMeasures.current();
        if (measures != null) measures.nativeInputBytes(dir.toString(), effectiveBytes);
        // Size-aware reservation; reweight may shrink only (never grow the bar).
        int sized = NativeEffort.weight(dir);
        try {
            ctx.reweight(sized);
        } catch (RuntimeException e) {
            Log.debug("imageKey: RuntimeException ignored", e);
        }
        // Human label: output binary basename + full classpath byte sum.
        // CLI colors filename with Theme.path (periwinkle) and the size as bold white.
        // Effective/discounted bytes stay internal for ETA learning.
        long classpathBytes = NativeEffort.sumExistingBytes(classpath);
        long labelBytes = classpathBytes > 0 ? classpathBytes : effectiveBytes;
        String binName = nativeOutputDisplayName(out);
        ctx.label(
                labelBytes > 0
                        ? binName + " · classpath input size: ~" + formatNativeInputMib(labelBytes) + " MiB"
                        : binName);
    }

    /**
     * Run native-image with the stage-progress listener, keep its output as a report, fail on a
     * non-zero exit, and move a framework's own binary to {@code out}. The builder's heap is the
     * module's {@link NativeHeap} unless the args pin one; a build that ends for memory gets its one
     * {@link NativeHeap#retry}, and a successful build records what it was built from.
     */
    private static void runDriver(
            TaskContext ctx,
            JkBuild project,
            Path dir,
            BuildLayout layout,
            Path javaHome,
            @Nullable Path frameworkSources,
            List<String> allArgs,
            List<Path> classpath,
            List<Path> metadataDirs,
            @Nullable String mainClass,
            Path out,
            boolean shared)
            throws Exception {
        HeapScope.Key key = new HeapScope.Key(
                dir,
                project.project().group() + ":" + project.project().name(),
                HeapScope.NATIVE_IMAGE,
                JvmOptions.hostFeature(javaHome));
        NativeHeap.Inputs inputs =
                NativeHeap.Inputs.of(classpath, metadataDirs, project.project().version());
        long generous = NativeHeap.generous(WorkerLeases.engine().capacityBytes());
        NativeHeap.Choice heap = JvmOptions.userPinnedHeap(allArgs)
                ? null
                : NativeHeap.choose(LearnedHeaps.engine(), key, inputs, generous);
        if (heap != null) {
            ctx.output("native-image heap " + WorkerLeases.format(heap.xmxBytes()) + " (" + heap.why() + ")");
        }
        Attempt run = attempt(
                ctx,
                project,
                dir,
                javaHome,
                frameworkSources,
                withHeap(allArgs, heap),
                classpath,
                mainClass,
                out,
                shared,
                key,
                true);
        NativeHeap.Retry retry = NativeHeap.retry(
                heap,
                run.cause(),
                NativeHeap.generous(WorkerLeases.engine().capacityBytes()),
                Runtime.getRuntime().availableProcessors(),
                allArgs.stream().anyMatch(a -> a.startsWith("--parallelism")));
        if (retry != null) {
            HeapNotes.note(retry.note());
            HeapNotes.flush(ctx);
            List<String> args = withHeap(allArgs, new NativeHeap.Choice(retry.xmxBytes(), false, "retry"));
            if (retry.parallelism() > 0) {
                args = new ArrayList<>(args);
                args.add("--parallelism=" + retry.parallelism());
            }
            List<String> rerunArgs = args;
            run = HeapScope.fullLeaseCall(() -> attempt(
                    ctx,
                    project,
                    dir,
                    javaHome,
                    frameworkSources,
                    rerunArgs,
                    classpath,
                    mainClass,
                    out,
                    shared,
                    key,
                    false));
        }
        Path niReport = layout.reportsDir().resolve("native-image.out");
        try {
            Files.createDirectories(niReport.getParent());
            String body = run.log().isEmpty() ? "" : String.join("\n", run.log()) + "\n";
            Files.writeString(niReport, body);
        } catch (IOException ioe) {
            // Best-effort report; never fail the image over log write.
        }
        if (run.exit() != 0) {
            String how = WorkerFate.phrase(run.cause(), "exited " + run.exit());
            ctx.error(
                    "native",
                    "native-image " + how + (Files.isRegularFile(niReport) ? " (full log: " + niReport + ")" : ""));
            throw new RuntimeException("native-image "
                    + (run.cause() == WorkerFate.Cause.OTHER ? "failed (exit " + run.exit() + ")" : how));
        }
        if (heap != null) LearnedHeaps.engine().inputs(key, inputs.encode());
        // The framework's args name their own output, inside its sources dir.
        if (frameworkSources != null) {
            Path produced = frameworkBinary(frameworkSources);
            if (produced == null) {
                throw new IOException("native-image reported success but produced no binary in " + frameworkSources);
            }
            Files.createDirectories(out.getParent());
            Files.move(produced, out, java.nio.file.StandardCopyOption.REPLACE_EXISTING);
            out.toFile().setExecutable(true);
        }
    }

    /** One native-image run: its exit, how it ended, and its output. */
    private record Attempt(int exit, WorkerFate.Cause cause, List<String> log) {}

    /**
     * Run native-image once under {@code key}. Its {@code [N/M]} stage headers label the step, and
     * tick it when {@code ticks}: a retry repeats stages the first run already counted.
     */
    private static Attempt attempt(
            TaskContext ctx,
            JkBuild project,
            Path dir,
            Path javaHome,
            @Nullable Path frameworkSources,
            List<String> args,
            List<Path> classpath,
            @Nullable String mainClass,
            Path out,
            boolean shared,
            HeapScope.Key key,
            boolean ticks)
            throws Exception {
        // Ticks: 1 preamble (when step 1 first appears) + 8 steps ([1/8]…[8/8]) + 1 final
        // (ctx.progress after run returns) = 10. Without [N/M] headers (older GraalVM, --quiet)
        // the final tick is the only one.
        AtomicBoolean preambleDone = new AtomicBoolean(false);
        AtomicLong pid = new AtomicLong(WorkerExit.NO_PID);
        NativeImageDriver.ProgressListener listener = new NativeImageDriver.ProgressListener() {
            @Override
            public void onStep(int current, int total, String label) {
                if (ticks && preambleDone.compareAndSet(false, true)) ctx.progress(1);
                ctx.label("[" + current + "/" + total + "] " + label);
                if (ticks) ctx.progress(1);
            }

            @Override
            public void onStarted(long started) {
                pid.set(started);
            }
        };
        // The launcher the preflight found, in the request's environment.
        Path launcher = NativeImageDriver.resolve(javaHome, BuildEnv.forModule(dir))
                .orElseThrow(() -> NativeImageDriver.notFoundError(
                        List.of(new NativeImageDriver.Candidate("the home this build chose", javaHome))));
        // Run the framework's list; jk's classpath and [application] main describe a
        // different image entirely (Quarkus enters through a generated --features
        // class, not a main method).
        var request = frameworkSources != null
                ? NativeImageDriver.Request.verbatim(
                        launcher, frameworkSources, frameworkNativeArgs(frameworkSources, args), out)
                : new NativeImageDriver.Request(launcher, classpath, mainClass, out, args, shared);
        if (frameworkSources != null) {
            ctx.label("native-image from "
                    + ActivePlugins.packager(project, dir)
                            .map(a -> a.manifest().id())
                            .orElse("plugin")
                    + " sources");
        }
        // Graal's output feeds progress parsing, the durable report and the plan output channel,
        // which the CLI buffers for Ctrl-O peek and --verbose streams live.
        List<String> log = Collections.synchronizedList(new ArrayList<>());
        int exit = HeapScope.fork(
                key,
                () -> NativeImageDriver.run(request, listener, line -> {
                    log.add(line);
                    ctx.output(line);
                }));
        WorkerFate.Cause cause =
                exit == 0 ? WorkerFate.Cause.OTHER : WorkerFate.classify(pid.get(), exit, String.join("\n", log));
        return new Attempt(exit, cause, List.copyOf(log));
    }

    /** {@code args} with the builder heap {@code heap} chose, marked as jk's; {@code args} as they are without one. */
    private static List<String> withHeap(List<String> args, NativeHeap.@Nullable Choice heap) {
        if (heap == null) return args;
        String flag = "-J-Xmx" + Math.max(1, heap.xmxBytes() >> 20) + "m";
        JvmOptions.notePlannedHeap(flag);
        List<String> out = new ArrayList<>(args.size() + 1);
        out.add(flag);
        out.addAll(args);
        return out;
    }

    // ---- helpers --------------------------------------------------------

    /** Whether the module's packager declares a {@code native-image-sources} output at all. */
    static boolean packagerDeclaresNativeSources(JkBuild project, Path dir) {
        try {
            return nativeSourcesRel(ActivePlugins.packager(project, dir).orElse(null)) != null;
        } catch (RuntimeException e) {
            return false;
        }
    }

    /**
     * The packager's {@code native-image-sources} step output, or null when the module's native
     * image is jk's generic one. Present only once the plugin has actually written it — a
     * declared directory with no {@code native-image.args} means the framework did not run a
     * native build.
     */
    static @Nullable Path nativeImageSourcesDir(JkBuild project, Path dir, Path cache, BuildLayout layout)
            throws IOException, InterruptedException {
        ActivePlugin packager = ActivePlugins.packager(project, dir).orElse(null);
        String rel = nativeSourcesRel(packager);
        if (packager == null || rel == null) return null;
        Path sources = PluginBuild.taskScratch(layout, stepNameOf(packager, project, dir, cache))
                .resolve(rel);
        return Files.isRegularFile(sources.resolve(NATIVE_IMAGE_ARGS)) ? sources : null;
    }

    /** The packager's declared {@code native-image-sources} dir, or null when it declares none. */
    private static @Nullable String nativeSourcesRel(@Nullable ActivePlugin packager) {
        if (packager == null) return null;
        var packaging = packager.manifest().packaging();
        if (packaging == null) return null;
        String rel = packaging.resolve(packager.config()).nativeImageSources();
        return rel == null || rel.isBlank() ? null : rel;
    }

    /** The plugin's build step name — the scratch dir its declared outputs live under. */
    static String stepNameOf(ActivePlugin active, JkBuild project, Path dir, Path cache)
            throws IOException, InterruptedException {
        var decls = PluginBuild.declarations(active, project, dir, cache, dir.resolve(BuildLayout.TARGET));
        for (var task : decls.steps()) {
            for (String outDir : task.outputs()) {
                if (!outDir.isBlank()) return task.name();
            }
        }
        return active.manifest().id();
    }

    static final String NATIVE_IMAGE_ARGS = "native-image.args";

    /** Human MiB for native-image step labels (one decimal under 10 MiB so ~1.4 does not become 1). */
    static String formatNativeInputMib(long bytes) {
        if (bytes <= 0) return "0";
        double mib = bytes / (1024.0 * 1024.0);
        if (mib < 10.0) {
            return String.format(java.util.Locale.ROOT, "%.1f", Math.max(0.1, mib));
        }
        return Long.toString(Math.max(1L, Math.round(mib)));
    }

    /**
     * Basename shown in the native-image step label — the on-disk file ({@code .exe} on Windows
     * for executables), matching {@link cc.jumpkick.layout.BuildLayout#nativeBinary()}.
     */
    static String nativeOutputDisplayName(Path out) {
        if (out == null || out.getFileName() == null) return "native";
        return out.getFileName().toString();
    }

    /**
     * The framework's argument list, plus jk's own extras last so {@code [native] args} and CLI
     * trailing args still win. The file is one whitespace-separated line as native-image's
     * {@code @argfile} format expects.
     */
    static List<String> frameworkNativeArgs(Path sources, List<String> extras) throws IOException {
        List<String> args = new ArrayList<>();
        for (String token :
                Files.readString(sources.resolve(NATIVE_IMAGE_ARGS)).trim().split("\\s+")) {
            if (!token.isBlank()) args.add(token);
        }
        args.addAll(extras);
        return args;
    }

    /** The executable native-image left in {@code sources} (the args name it, jk does not). */
    static @Nullable Path frameworkBinary(Path sources) throws IOException {
        // Cheapest rejection first, most expensive last. The listing says which entries are files
        // and the name tests are free; isExecutable is the worst operation in the tree at 64x Linux,
        // because Windows answers it with a security-descriptor read plus an AccessCheck. Ordering
        // it last means a directory listing of jars and .args files never pays for it.
        return PathUtil.childFiles(sources).stream()
                .filter(p -> !p.getFileName().toString().endsWith(".jar"))
                .filter(p -> !p.getFileName().toString().endsWith(".args"))
                .filter(p -> !p.getFileName().toString().endsWith(".json"))
                .filter(PathUtil::isRunnable)
                .findFirst()
                .orElse(null);
    }

    /**
     * GraalVM / JDK home that {@code NativeImageDriver.resolve} recognises — i.e. one where
     * {@code GraalLauncher} finds a native-image launcher; that owner defines which directories
     * and spellings count. Order: client-resolved home first, then {@code $GRAALVM_HOME}, then
     * the project JDK, then the running JVM.
     */
    static Path resolveNativeImageHome(
            @Nullable Path graalHome, Path projectDir, @Nullable Path jdksDir, @Nullable String moduleGraalSpec) {
        return searchNativeImageHome(graalHome, projectDir, jdksDir, moduleGraalSpec)
                .home();
    }

    /**
     * The home a native build links with, and every home the search looked in on the way there.
     *
     * <p>{@code home} is the last tier's answer even when no tier found a launcher, because the
     * caller has to name a home to fail against. {@code checked} is what the failure prints: each
     * tier records the home it produced BEFORE testing it, so a home that was resolved and rejected
     * is in the message. Without that, a client-resolved GraalVM holding no launcher was dropped
     * silently and the error named the project's JDK — which nobody had asked for GraalVM from, so
     * the one line that would have explained the failure was the one line missing.
     */
    record GraalSearch(Path home, List<NativeImageDriver.Candidate> checked) {}

    static GraalSearch searchNativeImageHome(
            @Nullable Path graalHome, Path projectDir, @Nullable Path jdksDir, @Nullable String moduleGraalSpec) {
        List<NativeImageDriver.Candidate> checked = new ArrayList<>();
        var buildEnv = BuildEnv.forModule(projectDir);
        if (graalHome != null) {
            checked.add(new NativeImageDriver.Candidate("the GraalVM the client resolved for this module", graalHome));
            if (NativeImageDriver.resolve(graalHome, buildEnv).isPresent()) {
                return new GraalSearch(graalHome, checked);
            }
        }
        // The request's GRAALVM_HOME, carried as a typed field rather than sampled from this
        // process's environment — the engine is a daemon.
        Path fromRequest = SessionContext.current().graalHome();
        if (fromRequest != null) {
            checked.add(new NativeImageDriver.Candidate("$GRAALVM_HOME as the request carried it", fromRequest));
            if (NativeImageDriver.resolve(fromRequest, buildEnv).isPresent()) {
                return new GraalSearch(fromRequest, checked);
            }
        }
        // No client answer (HTTP / MCP): the installed Graal the CLI's resolver would have named,
        // short of installing one — the request's --graal spec, the module's [native].graal, the
        // lock's [graal] pin, the jk jdk graal pointer, then policy.
        Optional<Path> installed = GraalHomeLookup.installed(
                projectDir, jdksDir, SessionContext.current().graalSpec(), moduleGraalSpec);
        if (installed.isPresent()) {
            // This tier answers or stays silent — GraalHomeLookup applies its own launcher filter —
            // so it records what it answered rather than a home it rejected.
            checked.add(new NativeImageDriver.Candidate("an installed GraalVM", installed.get()));
            return new GraalSearch(installed.get(), checked);
        }
        Path fallback = projectJdkOrRunningJvm(projectDir, jdksDir);
        checked.add(
                new NativeImageDriver.Candidate("the JDK this project builds with, for want of a GraalVM", fallback));
        return new GraalSearch(fallback, checked);
    }

    private static Path projectJdkOrRunningJvm(Path projectDir, @Nullable Path jdksDir) {
        try {
            return cc.jumpkick.jdk.JdkResolver.forProject(projectDir, jdksDir)
                    .map(cc.jumpkick.jdk.InstalledJdk::home)
                    .orElseGet(JavaHomes::runningJavaHome);
        } catch (IOException e) {
            return JavaHomes.runningJavaHome();
        }
    }

    /**
     * native-image's price: runs when the jar or the compile it packages does — a binary is never
     * cached under a rebuilt jar — else cached when the producer-keyed record the live step
     * restores from still hits. A cached binary absent on disk makes the module restore it.
     */
    static TaskForecast.@Nullable Task forecast(
            ForecastScope s,
            @Nullable Path jdksDir,
            @Nullable Path graalHome,
            @Nullable String mainOverride,
            List<String> extra,
            boolean allowShared)
            throws Exception {
        // A workspace root links no image. A member with no sources of its own still links its
        // siblings' jars when it declares one: a distribution, priced like any other.
        if (s.project.isWorkspaceRoot()) return null;
        BuildLayout layout = s.prepared().parsed().layout();
        TaskForecast.Task step = forecastImage(s, layout, jdksDir, graalHome, mainOverride, extra, allowShared);
        s.nativeBinaryToRestore = step.cached() && !ForecastPackagingTails.nativeBinaryPresent(layout);
        return step;
    }

    /**
     * The verdict, from the key the step itself would make: {@link #keyInputs} resolves every input
     * exactly as the step does, quietly and without the network, and {@link #imageKey} spells it,
     * a wiped jar read as the one the build restores. A jar or compile this build rewrites leaves
     * the key unknowable until it has (provisional: it runs, priced so); an input the key needs
     * that is not on this machine (no GraalVM, unextracted metadata, a packager's own image) runs
     * too, and says why.
     */
    private static TaskForecast.Task forecastImage(
            ForecastScope s,
            BuildLayout layout,
            @Nullable Path jdksDir,
            @Nullable Path graalHome,
            @Nullable String mainOverride,
            List<String> extra,
            boolean allowShared) {
        if (s.runs(TaskNames.PACKAGE_JAR) || s.compileDirty) {
            return run("rebuild · compile changed");
        }
        // The image links the runtime siblings' jars by their bytes: one rebuilt this build moves
        // the key even when this module's own classes and jar stay as they are.
        if (s.runtimeDepDirty) return run("rebuild · runtime dependency changed");
        if (PluginBuild.shape(s.project, s.dir)
                .map(PluginDescriptor.Packaging::classesRun)
                .orElse(false)) return run("native-image · classes-run packager");
        if (packagerDeclaresNativeSources(s.project, s.dir)) return run("native-image · packager builds its own image");
        boolean binaryPresent = ForecastPackagingTails.nativeBinaryPresent(layout);
        try {
            KeyInputs in = keyInputs(
                    KeyEnv.LOCAL,
                    s.project,
                    s.dir,
                    layout,
                    s.cache,
                    s.lockFile,
                    jdksDir,
                    graalHome,
                    mainOverride,
                    extra,
                    allowShared);
            // A shared library is never restored from the cache: the step always links it.
            if (in.shared()) return run("native-image · shared library");
            ImageKey key =
                    imageKey(in, jar -> PackagingKeys.fingerprintJarOrCached(jar, s.actionCache, s.restored.jarShas()));
            Perf.note("forecast-native " + in.out(), "key", key.key());
            if (s.actionCache.restorable(key.key()).isPresent()) {
                return new TaskForecast.Task(
                        TaskNames.NATIVE_IMAGE,
                        TaskForecast.Status.CACHED,
                        binaryPresent ? "" : "binary missing · restores from cache",
                        null);
            }
            String why = binaryPresent ? "native-image · action cache miss" : "native-image · binary missing";
            String notCached = PackagingCache.heavyNotCached(s.cache, s.project);
            return run(notCached == null ? why : why + " · " + notCached);
        } catch (NotLocal e) {
            return run("native-image · provisional: " + e.getMessage());
        } catch (Exception | LinkageError e) {
            Log.debug("native-image forecast: an input could not be resolved read-only", e);
            return run("native-image · provisional: " + Errors.text(e));
        }
    }

    private static TaskForecast.Task run(String why) {
        return new TaskForecast.Task(TaskNames.NATIVE_IMAGE, TaskForecast.Status.RUN, why, null);
    }

    /**
     * Where resolving the image's key reports, and whether it may reach the network. The step
     * passes its task context; the forecast passes {@link #LOCAL}, which prints nothing and fetches
     * nothing, so {@code jk explain} stays read-only while both resolve every input through the
     * same code.
     */
    interface KeyEnv {
        void label(String message);

        void error(String code, String message);

        boolean mayFetch();

        static KeyEnv of(TaskContext ctx) {
            return new KeyEnv() {
                @Override
                public void label(String message) {
                    ctx.label(message);
                }

                @Override
                public void error(String code, String message) {
                    ctx.error(code, message);
                }

                @Override
                public boolean mayFetch() {
                    return true;
                }
            };
        }

        /** The forecast's: nothing printed, nothing fetched. */
        KeyEnv LOCAL = new KeyEnv() {
            @Override
            public void label(String message) {}

            @Override
            public void error(String code, String message) {}

            @Override
            public boolean mayFetch() {
                return false;
            }
        };
    }

    /** An input the key needs is not on this machine without the network or this build. */
    static final class NotLocal extends Exception {
        NotLocal(String why) {
            super(why, null, false, false);
        }
    }

    /** Every input the image's key is made of, as {@link #keyInputs} resolves them. */
    record KeyInputs(
            Path javaHome,
            @Nullable String mainClass,
            boolean shared,
            Path out,
            @Nullable Path frameworkSources,
            List<String> args,
            List<Path> classpath,
            List<Path> metadataDirs,
            @Nullable Path trainReach) {}

    /**
     * Resolve the image's key inputs: the GraalVM home, the main class, the output, a packager's
     * framework sources, the args (plugins', {@code [native]}'s, the CLI's, then the metadata
     * repository's), the classpath and the trained reachability tree. The step and the forecast
     * both call this; only {@code env} differs.
     */
    static KeyInputs keyInputs(
            KeyEnv env,
            JkBuild project,
            Path dir,
            BuildLayout layout,
            Path cache,
            Path lockFile,
            @Nullable Path jdksDir,
            @Nullable Path graalHome,
            @Nullable String mainOverride,
            List<String> extra,
            boolean allowShared)
            throws Exception {
        Path javaHome = preflightNativeImageHome(env, project, graalHome, dir, jdksDir);
        JkBuild.NativeConfig nativeCfg = project.nativeConfigOpt()
                .orElseGet(() ->
                        new JkBuild.NativeConfig(null, null, List.of(), null, JkBuild.NativeMode.SUPPORTED, null));
        String mainClass = resolveMainClass(env, project, dir, layout, nativeCfg, mainOverride, allowShared);
        boolean shared = mainClass == null;
        Path out = outputPath(layout, nativeCfg, shared);
        Path frameworkSources = frameworkSources(env, project, dir, cache, layout);
        List<String> args = imageArgs(env, project, dir, nativeCfg, extra, frameworkSources);
        List<Path> classpath = imageClasspath(project, dir, cache, lockFile, layout, layout.mainJar());
        ReachabilityArgs reach =
                withReachabilityMetadata(env, dir, project, layout, lockFile, javaHome, frameworkSources, args);
        return new KeyInputs(
                javaHome,
                mainClass,
                shared,
                out,
                frameworkSources,
                reach.args(),
                classpath,
                reach.metadataDirs(),
                trainReachabilityDir(layout));
    }
}
