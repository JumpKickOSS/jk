// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.kotlin.compiler;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.protocol.CompilerProtocol;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.PluginSpec;
import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.TimeUnit;
import java.util.stream.Collectors;
import org.jetbrains.kotlin.buildtools.api.CompilationResult;
import org.jetbrains.kotlin.buildtools.api.ExecutionPolicy;
import org.jetbrains.kotlin.buildtools.api.KotlinToolchains;
import org.jetbrains.kotlin.buildtools.api.SourcesChanges;
import org.jetbrains.kotlin.buildtools.api.jvm.JvmPlatformToolchain;
import org.jetbrains.kotlin.buildtools.api.jvm.JvmSnapshotBasedIncrementalCompilationConfiguration.Builder;
import org.jetbrains.kotlin.buildtools.api.jvm.operations.JvmClasspathSnapshottingOperation;
import org.jetbrains.kotlin.buildtools.api.jvm.operations.JvmCompilationOperation;

/**
 * Child-JVM entry point that drives the Kotlin Build Tools API.
 *
 * <p>jk runs this on a served worker ({@code java -cp <worker.jar>:<kotlin-bta-closure>
 * cc.jumpkick.plugin.process.PluginMain --serve}), one spec per compile. The plugin reads the {@link
 * CompileSpec}, runs an in-process JVM compile (incremental when the spec carries a {@code
 * WORKDIR}), streams diagnostics back as JSONL, and exits {@link Exit#SUCCESS},
 * {@link Exit#FAILURE} on a compilation error, {@link CompilerProtocol#COMPILER_FAULT} on an
 * OOM/internal compiler error, or {@link Exit#SOFTWARE} for a bad spec / unexpected failure.
 *
 * <p>It uses the {@link KotlinToolchains} entry point (the post-2.4 BTA surface; the older {@code
 * CompilationService} flow is deprecated). It depends on nothing but the Build Tools API at compile
 * time — the implementation and the Kotlin compiler arrive on the classpath at runtime,
 * version-matched by jk, so the plugin never leaks compiler deps into jk.
 *
 * <p>Its second op, {@code snapshot}, writes the classpath-entry ABI snapshots the incremental
 * compile consumes and reports their digests, so the engine can key a compile on a dependency's
 * ABI rather than its bytes without loading the Kotlin compiler itself.
 */
public final class KotlinCompiler implements Plugin {

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-kotlin-compiler", "##JKKC:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) {
        return CompilerProtocol.compileFromSpec(
                manifest().id(),
                args,
                out,
                (spec, proto) -> PluginProtocol.OP_SNAPSHOT.equals(spec.op())
                        ? snapshot(spec, proto)
                        : compile(CompileSpec.from(spec), proto));
    }

    /**
     * The {@code snapshot} op: write the classpath-entry ABI snapshot of every {@code cp} entry
     * into the spec's {@code snapshotDir} — the same files, under the same names, the incremental
     * compile reads — and report each one's digest. The engine keys a Kotlin compile on those
     * digests, so a dependency whose bytes moved but whose ABI did not leaves the key alone. An
     * entry that is absent or fails to snapshot is left unreported; the engine falls back to that
     * entry's full-content identity.
     */
    static int snapshot(PluginSpec spec, CompilerProtocol proto) throws Exception {
        Path snapshotDir = Objects.requireNonNull(spec.snapshotDir(), "spec missing layout.snapshotDir");
        List<File> entries = spec.compileClasspath().stream().map(Path::toFile).toList();
        KotlinToolchains toolchains = KotlinToolchains.loadImplementation(KotlinCompiler.class.getClassLoader());
        try (KotlinToolchains.BuildSession session = toolchains.createBuildSession()) {
            ExecutionPolicy policy = toolchains.createInProcessExecutionPolicy();
            KcLogger logger = new KcLogger(proto);
            snapshotEntries(entries, snapshotDir, btaSnapshotter(toolchains, session, policy, logger), proto);
        }
        proto.result(SNAPSHOT_SUCCESS);
        return Exit.SUCCESS;
    }

    /** The {@code result} status of a completed {@code snapshot} op. */
    static final String SNAPSHOT_SUCCESS = "SNAPSHOT_SUCCESS";

    /**
     * Snapshot each entry on its own and report the digest of the snapshot's bytes. One entry per
     * {@link #snapshotClasspath} call so one failure costs that entry alone: the others are still
     * reported and only the failed one falls back to a full-content key on the engine side.
     */
    static void snapshotEntries(List<File> entries, Path dir, Snapshotter snapshotter, CompilerProtocol proto)
            throws IOException {
        for (File entry : entries) {
            for (Path snapshot : snapshotClasspath(List.of(entry), dir, snapshotter)) {
                proto.classpathSnapshot(entry.getAbsolutePath(), Hashing.sha256Hex(snapshot));
            }
        }
    }

    /** The Build Tools API's classpath snapshotting, against one open session. */
    private static Snapshotter btaSnapshotter(
            KotlinToolchains toolchains,
            KotlinToolchains.BuildSession session,
            ExecutionPolicy policy,
            KcLogger logger) {
        JvmPlatformToolchain jvm = JvmPlatformToolchain.from(toolchains);
        return new Snapshotter() {
            @Override
            public String version() {
                return toolchains.getCompilerVersion();
            }

            @Override
            public void snapshot(Path entry, Path out) throws Exception {
                JvmClasspathSnapshottingOperation snapOp =
                        jvm.classpathSnapshottingOperationBuilder(entry).build();
                session.executeOperation(snapOp, policy, logger).saveSnapshot(out);
            }
        };
    }

    /**
     * The Build Tools API on the class path is the project's Kotlin's, 2.4.10 or later, and
     * {@code applyCommandLineArguments}, which replaces this call, is only in 2.5.0's. Kotlin 2.7.0
     * takes this one away: from then on the floor must be 2.5.0 or later.
     */
    @SuppressWarnings("deprecation")
    private static void applyArguments(JvmCompilationOperation.Builder op, List<String> args) {
        op.getCompilerArguments().applyArgumentStrings(args);
    }

    static int compile(CompileSpec spec, CompilerProtocol proto) throws Exception {
        spec.outputDir.mkdirs();

        KotlinToolchains toolchains = KotlinToolchains.loadImplementation(KotlinCompiler.class.getClassLoader());
        JvmPlatformToolchain jvm = JvmPlatformToolchain.from(toolchains);
        List<Path> sources = spec.sources.stream().map(File::toPath).toList();

        CompilationResult result;
        // The compiler's plugin loader skips a classpath entry not named .jar, so an extensionless
        // plugin jar is aliased here; a served worker compiles again, so the aliases go after it.
        Path aliasDir = spec.plugins.isEmpty() ? null : Files.createTempDirectory("jk-kotlin-plugin-");
        try (KotlinToolchains.BuildSession session = toolchains.createBuildSession()) {
            ExecutionPolicy policy = toolchains.createInProcessExecutionPolicy();
            KcLogger logger = new KcLogger(proto, sources);

            JvmCompilationOperation.Builder op = jvm.jvmCompilationOperationBuilder(sources, spec.outputDir.toPath());
            // Destination is a first-class builder param above; everything else jk
            // controls as raw kotlinc arguments parsed into the typed argument model.
            applyArguments(op, buildArgs(spec, toolchains.getCompilerVersion()));
            if (!spec.plugins.isEmpty()) {
                // Compiler plugins must go through the typed COMPILER_PLUGINS argument —
                // raw -Xplugin/-P strings are silently ignored by the BTA execution path.
                List<Path> jars = ToolJars.jarSuffixed(
                        Objects.requireNonNull(aliasDir),
                        spec.plugins.stream().map(p -> p.jar().toPath()).toList());
                List<org.jetbrains.kotlin.buildtools.api.arguments.CompilerPlugin> plugins = new ArrayList<>();
                for (int i = 0; i < spec.plugins.size(); i++) {
                    CompileSpec.Plugin plugin = spec.plugins.get(i);
                    List<org.jetbrains.kotlin.buildtools.api.arguments.CompilerPluginOption> options =
                            new ArrayList<>();
                    for (String opt : plugin.options()) {
                        int eq = opt.indexOf('=');
                        options.add(new org.jetbrains.kotlin.buildtools.api.arguments.CompilerPluginOption(
                                eq < 0 ? opt : opt.substring(0, eq), eq < 0 ? "" : opt.substring(eq + 1)));
                    }
                    plugins.add(new org.jetbrains.kotlin.buildtools.api.arguments.CompilerPlugin(
                            plugin.id(), List.of(jars.get(i)), options, Set.of()));
                }
                op.getCompilerArguments()
                        .set(
                                org.jetbrains.kotlin.buildtools.api.arguments.CommonCompilerArguments.COMPILER_PLUGINS,
                                plugins);
            }

            File workingDir = spec.workingDir; // present ⇒ incremental
            if (workingDir != null) {
                workingDir.mkdirs();
                // Classpath ABI snapshots let BTA recompile precisely when a
                // dependency changes (without them it would fall back to a full
                // rebuild on any classpath change). Source edits are tracked by
                // the working dir under SourcesChanges.ToBeCalculated regardless.
                File snapshotDir = spec.snapshotDir;
                List<Path> depSnapshots = snapshotDir != null
                        ? snapshotClasspath(
                                spec.classpath,
                                snapshotDir.toPath(),
                                btaSnapshotter(toolchains, session, policy, logger))
                        : List.of();
                Builder ic = op.snapshotBasedIcConfigurationBuilder(
                        workingDir.toPath(), SourcesChanges.ToBeCalculated.INSTANCE, depSnapshots);
                op.set(JvmCompilationOperation.INCREMENTAL_COMPILATION, ic.build());
            }

            result = session.executeOperation(op.build(), policy, logger);
            List<String> compiled = logger.compiled();
            if (workingDir != null && compiled != null) proto.compiled(compiled);
        } finally {
            PathUtil.deleteRecursively(aliasDir);
        }

        proto.result(result.name());
        return switch (result) {
            case COMPILATION_SUCCESS -> Exit.SUCCESS;
            case COMPILATION_ERROR -> Exit.FAILURE;
            default -> CompilerProtocol.COMPILER_FAULT; // COMPILATION_OOM_ERROR, COMPILER_INTERNAL_ERROR
        };
    }

    /** Writes one classpath entry's ABI snapshot to {@code out}; the BTA operation in production. */
    interface Snapshotter {
        /** The Kotlin version that writes the snapshots: another's does not read them. */
        String version();

        void snapshot(Path entry, Path out) throws Exception;
    }

    private static final String SNAPSHOT_SUFFIX = ".snapshot";

    /**
     * Compute (and cache) a classpath ABI snapshot file per compile-classpath entry, returning the
     * snapshot file list for the IC config. A snapshot is named by the Kotlin version that wrote
     * it (the format is that version's own, and compiles of two versions share the cache), the
     * entry's path and its current shape: a jar's size and mtime, a directory's listing (relative path, size, mtime of
     * every file). A store jar never changes, so its snapshot is reused across builds; a sibling
     * module's {@code target/classes} is rewritten at the same path by every build, and its
     * snapshot is recomputed exactly then — which is what lets the incremental compile see that a
     * dependency's API moved and recompile the sources that use it. Only the current snapshot of
     * an entry is kept for each version, so the shared snapshot cache stays bounded. The name is the path and not the
     * content: a store jar has one path wherever it is used, so byte-identical entries at two paths
     * are few and small, while naming by content would read every class byte on every compile. On
     * any failure the compile runs with no snapshots and stays source-incremental.
     */
    static List<Path> snapshotClasspath(List<File> classpath, Path dir, Snapshotter snapshotter) {
        try {
            Files.createDirectories(dir);
            List<Path> out = new ArrayList<>(classpath.size());
            for (File entry : classpath) {
                if (!entry.exists()) continue;
                String prefix = Hashing.sha256Hex(snapshotter.version() + "\n" + entry.getAbsolutePath()) + "-";
                Path snapshot = dir.resolve(prefix + shapeDigest(entry.toPath()) + SNAPSHOT_SUFFIX);
                if (!Files.isRegularFile(snapshot)) {
                    // Written beside and moved in whole: a concurrent compile of another module
                    // reading the same entry sees either no snapshot or a complete one.
                    Path staging = dir.resolve(prefix + UUID.randomUUID() + ".tmp");
                    try {
                        snapshotter.snapshot(entry.toPath(), staging);
                        try {
                            AtomicWrites.moveInto(staging, snapshot);
                        } catch (IOException moveFailed) {
                            // Another compile published the same snapshot first.
                            if (!Files.isRegularFile(snapshot)) throw moveFailed;
                        }
                    } finally {
                        Files.deleteIfExists(staging);
                    }
                    dropStale(dir, prefix, snapshot.getFileName().toString());
                }
                out.add(snapshot);
            }
            return out;
        } catch (Exception e) {
            return List.of();
        }
    }

    /**
     * A digest of what a classpath entry looks like right now: for a jar its size and mtime, for a
     * classes directory the sorted (relative path, size, mtime) of every file in it. Cheap to
     * compute against snapshotting, which reads every class file, and changes whenever a compiler
     * rewrote, added or deleted a class.
     */
    private static String shapeDigest(Path entry) throws IOException {
        MessageDigest digest = Hashing.newSha256();
        if (Files.isDirectory(entry)) {
            List<String> listing = new ArrayList<>();
            PathUtil.forEachRegularFile(
                    entry,
                    (file, attrs) -> listing.add(
                            entry.relativize(file).toString().replace(File.separatorChar, '/') + shape(attrs)));
            Collections.sort(listing);
            for (String line : listing) digest.update((line + "\n").getBytes(StandardCharsets.UTF_8));
        } else {
            digest.update(shape(Files.readAttributes(entry, BasicFileAttributes.class))
                    .getBytes(StandardCharsets.UTF_8));
        }
        return Hashing.hex(digest.digest());
    }

    private static String shape(BasicFileAttributes attrs) {
        return "\t" + attrs.size() + "\t" + attrs.lastModifiedTime().to(TimeUnit.NANOSECONDS);
    }

    /** Remove the snapshots of an entry that describe a shape it no longer has. */
    private static void dropStale(Path dir, String prefix, String keepName) throws IOException {
        List<Path> stale = new ArrayList<>();
        PathUtil.forEachChild(dir, (file, attrs) -> {
            String name = file.getFileName().toString();
            if (!name.equals(keepName) && name.startsWith(prefix) && name.endsWith(SNAPSHOT_SUFFIX)) {
                stale.add(file);
            }
            return true;
        });
        for (Path file : stale) {
            try {
                Files.deleteIfExists(file);
            } catch (IOException ignored) {
                // another worker may be reading or deleting it concurrently
            }
        }
    }

    /**
     * {@code target} as kotlinc spells it: Java 8 is {@code 1.8} (kotlinc refuses {@code 8}: hoplite's
     * {@code [java] version = 8} failed 'Unknown -jvm-target value: 8'), every later release its number.
     */
    static String kotlinJvmTarget(String target) {
        return "8".equals(target.trim()) ? "1.8" : target;
    }

    /**
     * Translate the spec into raw Kotlin compiler arguments (destination excluded — it's a builder
     * parameter). The plugin sets only what the spec describes; jk owns all policy (e.g. {@code
     * -no-stdlib}) via {@code ARG} entries appended verbatim at the end.
     *
     * @param kotlin the compiler's version
     */
    static List<String> buildArgs(CompileSpec spec, String kotlin) {
        List<String> args = new ArrayList<>();
        args.add("-jvm-target");
        args.add(kotlinJvmTarget(spec.jvmTarget));
        if (spec.moduleName != null) {
            args.add("-module-name");
            args.add(spec.moduleName);
        }
        if (spec.languageVersion != null) {
            args.add("-language-version");
            args.add(spec.languageVersion);
        }
        if (spec.apiVersion != null) {
            args.add("-api-version");
            args.add(spec.apiVersion);
        }
        if (!spec.classpath.isEmpty()) {
            args.add("-classpath");
            args.add(Classpaths.join(spec.classpath.stream().map(File::toPath).toList()));
        }
        if (!spec.friendPaths.isEmpty()) {
            args.add("-Xfriend-paths=" + joinCommas(spec.friendPaths));
        }
        if (spec.incremental() && kotlin.startsWith("2.4.")) {
            // The incremental runner needs it there; 2.5.0 has it on and warns of it.
            args.add("-Xuse-fir-ic");
        }
        args.addAll(spec.extraArgs);
        return args;
    }

    /** Comma-joined, for {@code -Xfriend-paths}: not a classpath, so not {@link Classpaths}. */
    private static String joinCommas(List<File> files) {
        return files.stream().map(File::getAbsolutePath).collect(Collectors.joining(","));
    }
}
