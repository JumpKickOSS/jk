// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.image;

import cc.jumpkick.host.Errors;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.TreeContent;
import cc.jumpkick.image.ImageConfig;
import com.google.cloud.tools.jib.api.CacheDirectoryCreationException;
import com.google.cloud.tools.jib.api.Containerizer;
import com.google.cloud.tools.jib.api.DockerDaemonImage;
import com.google.cloud.tools.jib.api.InvalidImageReferenceException;
import com.google.cloud.tools.jib.api.Jib;
import com.google.cloud.tools.jib.api.JibContainer;
import com.google.cloud.tools.jib.api.JibContainerBuilder;
import com.google.cloud.tools.jib.api.RegistryException;
import com.google.cloud.tools.jib.api.RegistryImage;
import com.google.cloud.tools.jib.api.TarImage;
import com.google.cloud.tools.jib.api.buildplan.AbsoluteUnixPath;
import com.google.cloud.tools.jib.api.buildplan.FileEntriesLayer;
import com.google.cloud.tools.jib.api.buildplan.FileEntry;
import com.google.cloud.tools.jib.api.buildplan.FilePermissions;
import com.google.cloud.tools.jib.api.buildplan.Platform;
import com.google.cloud.tools.jib.api.buildplan.Port;
import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.ExecutionException;
import org.jspecify.annotations.Nullable;

/**
 * Jib-core OCI image builder: base image, layered jars under {@code /app/}, {@link ImageConfig}
 * metadata, registry push or local tarball, deterministic timestamps.
 *
 * <p>Every registry is reached through {@link RegistryAuth} — the base-image pull included, which
 * is a registry read in tarball and daemon mode just as much as in push mode.
 */
public final class ImageBuilder {

    private ImageBuilder() {}

    public record Plan(
            ImageConfig config,
            String artifact,
            String version,
            String mainClass,
            Path mainJar,
            List<Path> dependencyJars,
            List<Path> snapshotJars,
            @Nullable Path classesDir,
            /**
             * Coordinate-derived file name per dependency jar. jk serves the runtime classpath from
             * the content-addressed store, so a jar's own path is its digest — shipping that into
             * an image leaves a lib/ directory nobody, and no scanner, can read.
             */
            Map<Path, String> jarNames,
            /**
             * A self-contained runnable tree the packager produced (Quarkus's {@code quarkus-app/}),
             * or null. When set it is the whole application: shipped as-is and launched with
             * {@code java -jar appJar} from its own directory.
             */
            @Nullable Path appDir,
            /** The jar to run inside {@link #appDir}. */
            @Nullable String appJar,
            /**
             * The lib-dir layout's directory name, or null. When set, {@link #mainJar} is the
             * layout's runnable jar, shipped at {@code /app} and started with {@code java -jar},
             * and the dependency jars land under {@code /app/<libDir>}, where its {@code
             * Class-Path} looks for them.
             */
            @Nullable String libDir) {

        /** Without coordinate names: jars keep their on-disk file name. */
        public Plan(
                ImageConfig config,
                String artifact,
                String version,
                String mainClass,
                Path mainJar,
                List<Path> dependencyJars,
                List<Path> snapshotJars,
                @Nullable Path classesDir) {
            this(
                    config,
                    artifact,
                    version,
                    mainClass,
                    mainJar,
                    dependencyJars,
                    snapshotJars,
                    classesDir,
                    Map.of(),
                    null,
                    null,
                    null);
        }

        /** The name this jar should carry in the image. */
        public String nameOf(Path jar) {
            String named = jarNames.get(jar);
            return named != null && !named.isBlank() ? named : jar.getFileName().toString();
        }

        /** With coordinate names but no packager-produced tree. */
        public Plan(
                ImageConfig config,
                String artifact,
                String version,
                String mainClass,
                Path mainJar,
                List<Path> dependencyJars,
                List<Path> snapshotJars,
                Path classesDir,
                Map<Path, String> jarNames) {
            this(
                    config,
                    artifact,
                    version,
                    mainClass,
                    mainJar,
                    dependencyJars,
                    snapshotJars,
                    classesDir,
                    jarNames,
                    null,
                    null,
                    null);
        }

        /** True when the plan ships the lib-dir layout. */
        public boolean hasLibDir() {
            return libDir != null && !libDir.isBlank();
        }

        /** True when the packager handed over a complete runnable tree. */
        public boolean hasAppTree() {
            return appDir != null && appJar != null && !appJar.isBlank();
        }

        /** The packager's runnable tree; only when {@link #hasAppTree()}. */
        public Path appTree() {
            return Objects.requireNonNull(appDir, "plan has no app tree");
        }

        /** The jar to run inside {@link #appTree()}; only when {@link #hasAppTree()}. */
        public String appTreeJar() {
            return Objects.requireNonNull(appJar, "plan has no app tree");
        }

        public Plan {
            Objects.requireNonNull(config, "config");
            jarNames = jarNames == null ? Map.of() : Map.copyOf(jarNames);
            Objects.requireNonNull(artifact, "artifact");
            Objects.requireNonNull(version, "version");
            Objects.requireNonNull(mainClass, "mainClass");
            Objects.requireNonNull(mainJar, "mainJar");
            dependencyJars = List.copyOf(dependencyJars);
            snapshotJars = snapshotJars == null ? List.of() : List.copyOf(snapshotJars);
            // classesDir nullable: set = classes-dir layout (Spring Boot layer mapping),
            // null = classic jar-on-classpath layout.
        }

        /** Classic layout: main jar + one dependency layer. */
        public Plan(
                ImageConfig config,
                String artifact,
                String version,
                String mainClass,
                Path mainJar,
                List<Path> dependencyJars) {
            this(config, artifact, version, mainClass, mainJar, dependencyJars, List.of(), null);
        }
    }

    /**
     * What a build produced. {@code aotNotice} is set when {@code [java.image] aot-cache} asked for a
     * cache the image does not carry, saying why: the user has to hear it on a passing build.
     */
    public record Result(
            String imageReference, String digest, @Nullable String aotNotice) {
        /** An image built as its config asked. */
        public Result(String imageReference, String digest) {
            this(imageReference, digest, null);
        }
    }

    /** The built image and the notice its build owes the user, if any. */
    private record Built(JibContainer container, @Nullable String aotNotice) {}

    /**
     * Push to a registry. {@code cacheRoot} is jk's cache root — where an AOT build extracts the
     * base image's JRE, under the bound the engine declares for {@code CacheTree.BASE_JRE}.
     */
    public static Result pushToRegistry(Plan plan, Path cacheRoot, RegistryAuth auth)
            throws IOException, InterruptedException {
        try {
            Built built = run(plan, Containerizer.to(registryTarget(plan, auth)), cacheRoot, auth);
            return result(plan, built);
        } catch (InvalidImageReferenceException e) {
            throw new IOException("invalid target image reference: " + e.getMessage(), e);
        }
    }

    /**
     * Load the image directly into the local Docker/Podman daemon. {@code dockerExecutable} is the
     * resolved CLI path (e.g. {@code "docker"} or {@code "podman"}, or an absolute path); pass
     * {@code null} to let Jib auto-detect via {@code PATH}.
     */
    public static Result loadToLocalDaemon(
            Plan plan, @Nullable Path dockerExecutable, Path cacheRoot, RegistryAuth auth)
            throws IOException, InterruptedException {
        try {
            DockerDaemonImage target =
                    DockerDaemonImage.named(plan.config().targetReference(plan.artifact(), plan.version()));
            if (dockerExecutable != null) target = target.setDockerExecutable(dockerExecutable);
            Built built = run(plan, Containerizer.to(target), cacheRoot, auth);
            return result(plan, built);
        } catch (InvalidImageReferenceException e) {
            throw new IOException("invalid target image reference: " + e.getMessage(), e);
        }
    }

    /** Build to a local OCI tarball ({@code --tarball} mode). */
    public static Result writeToTarball(Plan plan, Path tarball, Path cacheRoot, RegistryAuth auth)
            throws IOException, InterruptedException {
        try {
            Built built = run(
                    plan,
                    Containerizer.to(
                            TarImage.at(tarball).named(plan.config().targetReference(plan.artifact(), plan.version()))),
                    cacheRoot,
                    auth);
            return result(plan, built);
        } catch (InvalidImageReferenceException e) {
            throw new IOException("invalid target image reference: " + e.getMessage(), e);
        }
    }

    /**
     * Ship the trained tree verbatim at {@code /app}, timestamps included. The archive validates
     * each entry by size and modification time, so the bytes that were trained against and the
     * bytes that ship have to agree on both.
     */
    /** Ship {@code src} under {@code /app}: a directory verbatim, or a single file at {@code as}. */
    private static FileEntriesLayer treeLayer(Path src, @Nullable String as) throws IOException {
        FileEntriesLayer.Builder layer = FileEntriesLayer.builder();
        if (Files.isRegularFile(src)) {
            layer.addEntry(
                    src,
                    AbsoluteUnixPath.get(AotCacheTrainer.APP_DIR + "/" + (as == null ? src.getFileName() : as)),
                    FilePermissions.DEFAULT_FILE_PERMISSIONS,
                    AotCacheTrainer.LAYER_TIME.toInstant());
            return layer.build();
        }
        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(src, (file, attrs) -> files.add(file));
        files.sort(null);
        for (Path file : files) {
            layer.addEntry(
                    file,
                    AbsoluteUnixPath.get(AotCacheTrainer.APP_DIR + "/"
                            + src.relativize(file).toString().replace('\\', '/')),
                    FilePermissions.DEFAULT_FILE_PERMISSIONS,
                    AotCacheTrainer.LAYER_TIME.toInstant());
        }
        return layer.build();
    }

    /** The name of an app tree's {@code lib/} layer. */
    static final String APP_TREE_LIB = "lib";

    /**
     * A packager's app tree as two layers: its {@code lib/} first, then the rest, either left out
     * when it holds nothing. A code edit leaves {@code lib/}'s bytes as they were, though the packager
     * lays every file down again, so that layer is kept by its bytes and the rest is built every time.
     */
    static List<FileEntriesLayer> appTreeLayers(Path tree) throws IOException {
        FileEntriesLayer.Builder lib = FileEntriesLayer.builder().setName(APP_TREE_LIB);
        FileEntriesLayer.Builder rest = FileEntriesLayer.builder().setName("application");
        String libPrefix = AotCacheTrainer.APP_DIR + "/lib/";
        int libCount = 0;
        int restCount = 0;
        for (FileEntry e : treeLayer(tree, null).getEntries()) {
            if (e.getExtractionPath().toString().startsWith(libPrefix)) {
                lib.addEntry(e);
                libCount++;
            } else {
                rest.addEntry(e);
                restCount++;
            }
        }
        List<FileEntriesLayer> out = new ArrayList<>();
        if (libCount > 0) out.add(lib.build());
        if (restCount > 0) out.add(rest.build());
        return out;
    }

    /**
     * The files staged before training, in the layers the image keeps without a cache, least
     * volatile first: the release dependency jars, then the snapshot and sibling jars, then the
     * application; the cache follows as a layer of its own. Each file keeps the path and the time it
     * was trained at, which is all the JVM checks of a classpath entry, so which layer carries it
     * does not touch the cache's validity, and an application change re-pushes the application's
     * layer and the cache's only. Training-run droppings are not staged files and ship nowhere. The
     * jars are staged under {@code libs/}, or under {@code lib/} where Spring Boot's extractor
     * wrote them.
     */
    static List<FileEntriesLayer> stagedLayers(AotCacheTrainer.Result aot, Plan plan) throws IOException {
        Set<String> release = new HashSet<>();
        Set<String> snapshot = new HashSet<>();
        for (String dir : List.of("libs/", "lib/")) {
            for (Path jar : plan.dependencyJars()) release.add(dir + plan.nameOf(jar));
            for (Path jar : plan.snapshotJars()) snapshot.add(dir + plan.nameOf(jar));
        }
        Path root = aot.stagingRoot();
        List<FileEntriesLayer.Builder> layers = List.of(
                FileEntriesLayer.builder().setName("dependencies"),
                FileEntriesLayer.builder().setName("snapshot-dependencies"),
                FileEntriesLayer.builder().setName("application"));
        int[] counts = new int[layers.size()];
        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(root, (file, attrs) -> files.add(file));
        files.sort(null);
        for (Path file : files) {
            String rel = root.relativize(file).toString().replace('\\', '/');
            if (!aot.stagedFiles().contains(rel)) continue;
            int index = release.contains(rel) ? 0 : snapshot.contains(rel) ? 1 : 2;
            counts[index]++;
            layers.get(index)
                    .addEntry(
                            file,
                            AbsoluteUnixPath.get(AotCacheTrainer.APP_DIR + "/" + rel),
                            FilePermissions.DEFAULT_FILE_PERMISSIONS,
                            AotCacheTrainer.LAYER_TIME.toInstant());
        }
        List<FileEntriesLayer> out = new ArrayList<>();
        for (int i = 0; i < layers.size(); i++) {
            if (counts[i] > 0) out.add(layers.get(i).build());
        }
        return out;
    }

    /**
     * Entrypoint for a packager-produced app tree: {@code java [-XX:AOTCache=app.aot] -jar
     * <appJar>}. No lock-derived classpath — the tree is the whole program.
     */
    static List<String> appTreeEntrypoint(Plan plan, boolean aotCache) {
        List<String> entry = new ArrayList<>();
        entry.add("java");
        entry.addAll(javaOpts(plan.config()));
        if (aotCache) entry.add("-XX:AOTCache=" + AotCacheTrainer.CACHE_FILE);
        entry.add("-jar");
        entry.add(plan.appTreeJar());
        return entry;
    }

    /**
     * Entrypoint for the lib-dir layout: {@code java -jar <jar>} from {@code /app}, where the jar's
     * {@code Class-Path} finds the lib directory beside it.
     */
    static List<String> libDirEntrypoint(Plan plan) {
        List<String> entry = new ArrayList<>();
        entry.add("java");
        entry.addAll(javaOpts(plan.config()));
        entry.add("-jar");
        entry.add(plan.mainJar().getFileName().toString());
        return entry;
    }

    /** Dependency jars at {@code /app/libs}, named by coordinate rather than by CAS digest. */
    private static FileEntriesLayer namedJarLayer(Plan plan, List<Path> jars) {
        return namedJarLayer(plan, jars, "libs");
    }

    /** Dependency jars at {@code /app/<dir>}, named by coordinate rather than by CAS digest. */
    private static FileEntriesLayer namedJarLayer(Plan plan, List<Path> jars, String dir) {
        FileEntriesLayer.Builder layer = FileEntriesLayer.builder();
        Set<String> seen = new HashSet<>();
        for (Path jar : jars) {
            String name = plan.nameOf(jar);
            // Two entries at one path would extract as "last tar entry wins" — a jar silently
            // missing from the runtime classpath. The engine disambiguates names; this guards
            // the fallback (raw file names) and any future naming drift.
            if (!seen.add(name)) {
                throw new IllegalStateException("duplicate image jar name /app/" + dir + "/" + name);
            }
            layer.addEntry(jar, AbsoluteUnixPath.get("/app/" + dir + "/" + name));
        }
        return layer.build();
    }

    /** The base image the plan builds on; the engine resolves it, so its absence is a broken spec. */
    static String baseOf(ImageConfig cfg) throws IOException {
        String base = cfg.base();
        if (base == null || base.isBlank()) throw new IOException("[java.image] the spec names no base image");
        return base;
    }

    /** The directory holding {@code jar} — where the AOT trainer stages its work. */
    private static Path dirOf(Path jar) throws IOException {
        Path dir = jar.getParent();
        if (dir == null) throw new IOException("main artifact has no parent directory: " + jar);
        return dir;
    }

    private static Result result(Plan plan, Built built) {
        return new Result(
                plan.config().targetReference(plan.artifact(), plan.version()),
                built.container().getDigest().toString(),
                built.aotNotice());
    }

    /**
     * Build the image. An {@code [java.image] aot-cache} the platform rules out ({@link
     * AotCacheTrainer#platformCheck}) is not trained: the image ships without one, and says so,
     * rather than with a cache its JVM would refuse at every start.
     */
    private static Built run(Plan plan, Containerizer containerizer, Path cacheRoot, RegistryAuth given)
            throws IOException, InterruptedException, InvalidImageReferenceException {
        AotCacheTrainer.PlatformCheck check =
                plan.config().aotCache() ? AotCacheTrainer.platformCheck(plan) : AotCacheTrainer.PlatformCheck.NATIVE;
        String notice = check.noCache() == null ? null : "the image has no AOT cache: " + check.noCache();
        return new Built(build(plan, containerizer, cacheRoot, given, check), notice);
    }

    private static JibContainer build(
            Plan plan,
            Containerizer containerizer,
            Path cacheRoot,
            RegistryAuth given,
            AotCacheTrainer.PlatformCheck check)
            throws IOException, InterruptedException, InvalidImageReferenceException {
        boolean trainable = check.noCache() == null;
        // Every pull lands under jk's cache root, never in Jib's unbounded default.
        RegistryAuth auth = given.orCacheRoot(cacheRoot);
        ImageConfig cfg = plan.config();
        String base = baseOf(cfg);
        JibContainerBuilder builder;
        try {
            builder = Jib.from(auth.base(base));
        } catch (InvalidImageReferenceException e) {
            throw new IOException("invalid base image: " + base, e);
        }

        // A packager-produced tree is the entire application. Shipping it verbatim is the only
        // layout that runs — Quarkus enters through its own bootstrap and loads lib/main with its
        // own class loader, so a lock-derived classpath describes a different program.
        // Layers kept across builds under the cache root: release jars and an app tree's lib/ by
        // their bytes.
        List<KeptLayer> kept = new ArrayList<>();

        if (plan.hasAppTree()) {
            for (FileEntriesLayer layer : appTreeLayers(plan.appTree())) {
                boolean lib = layer.getName().equals(APP_TREE_LIB);
                builder = builder.addFileEntriesLayer(lib ? released(layer, cacheRoot, kept) : layer);
            }
            builder = builder.setWorkingDirectory(AbsoluteUnixPath.get(AotCacheTrainer.APP_DIR));
            boolean aot = cfg.aotCache() && trainable;
            if (aot) {
                AotCacheTrainer.Result trained = AotCacheTrainer.train(
                        plan, check, dirOf(plan.mainJar()), cacheRoot, auth, msg -> System.err.println("jk: " + msg));
                builder = builder.addFileEntriesLayer(treeLayer(trained.cache(), AotCacheTrainer.CACHE_FILE));
            }
            builder = builder.setEntrypoint(appTreeEntrypoint(plan, aot));
            return finish(builder, plan.config(), containerizer, auth, kept);
        }

        // The lib-dir layout, as its own directory: release jars, then snapshot and sibling jars,
        // then the runnable jar, each its own layer so an app rebuild ships only the last one.
        boolean aotCache = cfg.aotCache() && trainable;
        if (plan.hasLibDir() && !aotCache) {
            String dir = Objects.requireNonNull(plan.libDir());
            if (!plan.dependencyJars().isEmpty()) {
                builder = builder.addFileEntriesLayer(
                        released(namedJarLayer(plan, plan.dependencyJars(), dir), cacheRoot, kept));
            }
            if (!plan.snapshotJars().isEmpty()) {
                builder = builder.addFileEntriesLayer(namedJarLayer(plan, plan.snapshotJars(), dir));
            }
            builder = builder.addFileEntriesLayer(treeLayer(plan.mainJar(), null));
            builder = builder.setWorkingDirectory(AbsoluteUnixPath.get(AotCacheTrainer.APP_DIR));
            builder = builder.setEntrypoint(libDirEntrypoint(plan));
            return finish(builder, plan.config(), containerizer, auth, kept);
        }

        // AOT cache: the trainer stages the runnable layout at /app, trains, and hands back the
        // staged manifest + cache. The staged tree IS the application, shipped in the same three
        // layers as without a cache and the cache last; shipping the whole post-training staging
        // root would embed whatever the app wrote during the record run.
        AotCacheTrainer.Result aot = null;
        String appClasspath = null;
        if (aotCache) {
            String blocked = AotCacheTrainer.unsupportedReason(plan);
            if (blocked != null) {
                throw new IOException("[java.image] aot-cache: " + blocked);
            }
            aot = AotCacheTrainer.train(
                    plan, check, dirOf(plan.mainJar()), cacheRoot, auth, msg -> System.err.println("jk: " + msg));
            List<FileEntriesLayer> staged = stagedLayers(aot, plan);
            for (FileEntriesLayer layer : staged) {
                boolean release = layer.getName().equals("dependencies");
                builder = builder.addFileEntriesLayer(release ? released(layer, cacheRoot, kept) : layer);
            }
            builder = builder.addFileEntriesLayer(treeLayer(aot.cache(), AotCacheTrainer.CACHE_FILE));
            builder = builder.setWorkingDirectory(AbsoluteUnixPath.get(AotCacheTrainer.APP_DIR));
        } else {
            // Layer 1 — release dependency jars (change least often).
            if (!plan.dependencyJars().isEmpty()) {
                builder = builder.addFileEntriesLayer(
                        released(namedJarLayer(plan, plan.dependencyJars()), cacheRoot, kept));
            }
            // Layer 2 — SNAPSHOT dependency jars (their own layer: they churn while releases
            // don't, so a snapshot bump never invalidates the big release-deps layer).
            if (!plan.snapshotJars().isEmpty()) {
                builder = builder.addFileEntriesLayer(namedJarLayer(plan, plan.snapshotJars()));
            }
            // Layer 3 — the application: either exploded classes (Boot layer mapping — the
            // most-frequently-changing bytes ride the smallest layer) or the classic main jar.
            if (plan.classesDir() != null) {
                builder = builder.addFileEntriesLayer(classesLayer(plan.classesDir()));
                appClasspath = "/app/classes:/app/libs/*";
            } else {
                builder = builder.addLayer(List.of(plan.mainJar()), AbsoluteUnixPath.get("/app/classpath"));
                appClasspath = "/app/classpath/*:/app/libs/*";
            }
        }

        // Entrypoint: java -cp <app classpath> <main>
        List<String> entrypoint = new ArrayList<>();
        entrypoint.add("java");
        entrypoint.addAll(javaOpts(cfg));
        if (aot != null) {
            entrypoint.add("-XX:AOTCache=" + AotCacheTrainer.CACHE_FILE);
            entrypoint.addAll(aot.runArgs());
        } else {
            entrypoint.add("-cp");
            entrypoint.add(appClasspath);
            entrypoint.add(plan.mainClass());
        }
        builder = builder.setEntrypoint(entrypoint);
        return finish(builder, plan.config(), containerizer, auth, kept);
    }

    /**
     * {@code layer}, release jars or an app tree's {@code lib/}, read from its copies under {@code
     * cacheRoot} and added to {@code kept}, so the build can start from its compressed blob; as
     * given when it cannot be.
     */
    private static FileEntriesLayer released(FileEntriesLayer layer, Path cacheRoot, List<KeptLayer> kept)
            throws IOException {
        return kept(KeptLayer.byContent(cacheRoot, layer), layer, kept);
    }

    /** {@code layer} as {@code keeping} builds it, added to {@code kept}; {@code given} when it is not kept. */
    static FileEntriesLayer kept(@Nullable KeptLayer keeping, FileEntriesLayer given, List<KeptLayer> kept) {
        if (keeping == null) return given;
        kept.add(keeping);
        return keeping.layer();
    }

    /**
     * The JVM flags {@code [java.image] env JAVA_OPTS} carries, split on whitespace. They lead the
     * entrypoint and every AOT training run alike: a cache is only valid for the collector and
     * heap shape it was trained with, so the two must never differ.
     */
    static List<String> javaOpts(ImageConfig cfg) {
        String javaOpts = cfg.env().get("JAVA_OPTS");
        if (javaOpts == null || javaOpts.isBlank()) return List.of();
        return List.of(javaOpts.trim().split("\\s+"));
    }

    /** Everything after the entrypoint: identity, ports, env, labels, platforms, and the build. */
    static JibContainer finish(
            JibContainerBuilder builder, ImageConfig cfg, Containerizer containerizer, RegistryAuth auth)
            throws IOException, InterruptedException, InvalidImageReferenceException {
        return finish(builder, cfg, containerizer, auth, List.of());
    }

    /**
     * {@link #finish(JibContainerBuilder, ImageConfig, Containerizer, RegistryAuth)}, with the
     * {@code released} layers' kept blobs in the build's layer cache before it and kept after it.
     */
    static JibContainer finish(
            JibContainerBuilder builder,
            ImageConfig cfg,
            Containerizer containerizer,
            RegistryAuth auth,
            List<KeptLayer> released)
            throws IOException, InterruptedException, InvalidImageReferenceException {

        if (cfg.user() != null && !cfg.user().isBlank()) {
            builder = builder.setUser(cfg.user());
        }
        if (!cfg.ports().isEmpty()) {
            Set<Port> ports = new HashSet<>();
            for (int p : cfg.ports()) ports.add(Port.tcp(p));
            builder = builder.setExposedPorts(ports);
        }
        if (!cfg.env().isEmpty()) {
            builder = builder.setEnvironment(cfg.env());
        }
        if (!cfg.labels().isEmpty()) {
            builder = builder.setLabels(cfg.labels());
        }
        if (!cfg.platforms().isEmpty()) {
            Set<Platform> platforms = new HashSet<>();
            for (String p : cfg.platforms()) {
                int slash = p.indexOf('/');
                if (slash <= 0 || slash >= p.length() - 1) {
                    throw new IOException("invalid platform `" + p + "` (expect os/arch)");
                }
                platforms.add(new Platform(p.substring(slash + 1), p.substring(0, slash)));
            }
            builder = builder.setPlatforms(platforms);
        }
        // Creation time is the same pinned instant every layer entry carries. Anything else makes
        // the image digest a function of something other than its content: a wall clock is a new
        // digest per build, and the main jar's mtime is a filesystem attribute that does not
        // survive `jk clean`, a fresh clone, a CI runner or a CAS restore — and is not in the
        // action key, so a cache hit and a cache miss on identical inputs would disagree.
        builder = builder.setCreationTime(AotCacheTrainer.LAYER_TIME.toInstant());

        // Jib keys its application-layer cache on each entry's paths, permissions and modification
        // times — never on content. Every entry here carries the one pinned instant (and the AOT
        // staging tree's files are stamped to it, because the cache header records mtimes), so a
        // rebuilt jar under an unchanged name looks to Jib like the layer it already has, and the
        // image ships the previous build's bytes while the cache beside it was trained on the new
        // ones. A cache that lives only as long as this build cannot remember a previous one; the
        // kept layers alone are seeded into it, from a store keyed by more than Jib reads. The
        // base-image layer cache is untouched: those layers are content-addressed by the registry.
        Path applicationLayers = Files.createTempDirectory("jk-image-layers-");
        try {
            for (KeptLayer layer : released) layer.seed(applicationLayers);
            JibContainer built = auth.containerize(builder, containerizer.setApplicationLayersCache(applicationLayers));
            for (KeptLayer layer : released) layer.keep(applicationLayers);
            return built;
        } catch (RegistryException | ExecutionException | CacheDirectoryCreationException e) {
            throw new IOException("image build failed: " + causes(e), e);
        } finally {
            PathUtil.deleteRecursively(applicationLayers);
        }
    }

    /**
     * The exploded app-classes layer at {@code /app/classes}, with jk's compile freshness stamps
     * filtered out — build-host metadata, never image content. Files sorted for deterministic
     * layer bytes.
     */
    private static FileEntriesLayer classesLayer(Path classesDir) throws IOException {
        var layer = FileEntriesLayer.builder().setName("classes");
        AbsoluteUnixPath target = AbsoluteUnixPath.get("/app/classes");
        List<Path> files = new ArrayList<>();
        // // Attributes from the walk instead of a stat per entry (via's owner).
        PathUtil.forEachRegularFile(classesDir, (file, attrs) -> files.add(file));
        files.sort(Comparator.comparing(p -> classesDir.relativize(p).toString()));
        for (Path file : files) {
            String rel = classesDir.relativize(file).toString().replace(File.separatorChar, '/');
            if (!TreeContent.isContent(rel)) continue;
            layer.addEntry(file, target.resolve(rel));
        }
        return layer.build();
    }

    private static RegistryImage registryTarget(Plan plan, RegistryAuth auth) throws InvalidImageReferenceException {
        return auth.target(plan.config().targetReference(plan.artifact(), plan.version()));
    }

    /** Convert parsed HOCON data into an {@link ImageConfig}. */
    public static ImageConfig fromParsed(Map<String, Object> envMap, ImageConfig defaults) {
        return defaults; // placeholder — the jk image verb (ImageVerb) is the bridge.
    }

    /**
     * {@code t}'s message and every cause's, outermost first: a class whose initializer failed is
     * reported later as a bare {@code NoClassDefFoundError}, and only its cause names what failed.
     */
    static String causes(Throwable t) {
        StringBuilder sb = new StringBuilder(String.valueOf(t.getMessage()));
        Errors.chain(t).stream().skip(1).forEach(c -> sb.append("; caused by ").append(c));
        return sb.toString();
    }
}
