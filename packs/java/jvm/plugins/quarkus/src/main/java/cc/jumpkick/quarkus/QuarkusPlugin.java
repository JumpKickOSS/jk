// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.PreferIpv4;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.plugin.RuntimeEntry;
import cc.jumpkick.plugin.build.BuildContext;
import cc.jumpkick.plugin.build.BuildExtension;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.LockExtension;
import cc.jumpkick.plugin.build.PackageContext;
import cc.jumpkick.plugin.build.PackageExtension;
import cc.jumpkick.plugin.build.PackageIo;
import cc.jumpkick.plugin.build.TaskExec;
import cc.jumpkick.plugin.build.TestContext;
import cc.jumpkick.plugin.build.TestExtension;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Optional;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Quarkus build plugin: {@code quarkus-augment} step, {@code quarkus-test-model} step and the
 * {@code quarkus-fast-jar} packager.
 *
 * <p>Augmentation forks {@link QuarkusAugmentMain} on a BOM-aligned bootstrap tool classpath
 * (one step-dep {@code quarkus-bootstrap}: core + maven-resolver under {@code quarkus-bootstrap-bom}).
 * The packager consumes the augment output ({@code quarkus-run.jar} fast-jar layout or uber runner); augment failure fails the build.
 *
 * <p>The test-model step forks {@link QuarkusTestModelMain} on the same tool classpath before the
 * module's tests run: it resolves the locked test closure into Quarkus's {@code ApplicationModel},
 * with {@code target/classes} as the one application root, and serializes it where {@code
 * @QuarkusTest}'s bootstrap reads a serialized model instead of discovering a Maven workspace. The
 * forked test JVM receives the path as {@code -Dquarkus-internal-test.serialized-app-model.path}.
 */
public final class QuarkusPlugin implements Plugin, BuildExtension, PackageExtension, TestExtension, LockExtension {

    /** The oldest Quarkus this plugin drives: {@code min-version} of the table's version. */
    static final int OLDEST_QUARKUS = 4;

    static final String AUGMENT_STEP = "quarkus-augment";

    static final String NATIVE_SOURCES = "native-sources";
    static final String TEST_MODEL_STEP = "quarkus-test-model";
    static final String TEST_MODEL_DIR = "test-model";
    /** The file the engine reads for the test JVM's arguments, under {@link #TEST_MODEL_DIR}. */
    static final String TEST_JVM_ARGS = TEST_MODEL_DIR + "/jvm.args";

    /**
     * The {@code [[contribute.lock-closure]]} the augment reads: what Quarkus's resolver reads
     * building the production application model — the extensions' build-time closure.
     */
    static final String DEPLOYMENT_CLOSURE = "deployment";

    /**
     * The one the test model reads: the same for the test application model. Two closures, so a
     * test-only extension changes the test model's input and not the augment's.
     */
    static final String TEST_DEPLOYMENT_CLOSURE = "test-deployment";

    private static final String BOOTSTRAP_EXTRA = "quarkus-bootstrap";

    /**
     * Quarkus's build-time analytics, off in every fork and test JVM: nothing about the machine a
     * build runs on leaves it. (The bootstrap these forks run does not send, but the switch is
     * Quarkus's own, and it costs nothing to set.)
     */
    static final String NO_ANALYTICS = "-Dquarkus.analytics.disabled=true";

    /**
     * The forks' JVM: the serial collector and the client compiler alone. Each fork lives a few
     * seconds, loading and generating classes; C2's compiles and G1's workers cost it twice the CPU
     * and 80 MiB for nothing. quarkus-getting-started's augmentation, four runs each on 7 cores:
     * 2.12-2.19 s, 201-210 MiB and 3.8-4.3 s of CPU against 2.63-2.69 s, 280-292 MiB and 9.8-10.4 s
     * with the JVM's defaults.
     */
    static final List<String> FORK_JVM_FLAGS = List.of("-XX:+UseSerialGC", "-XX:TieredStopAtLevel=1");

    static final String PLATFORM_PROPS_EXTRA = "quarkus-platform-properties";

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-quarkus", "##JKQ:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void build(BuildContext ctx) {
        // native-sources is the directory Quarkus writes when asked for a native build without
        // running native-image: the runner jar, its lib/, and the argument list it computed.
        // Declared as an output so the engine can find it and the action cache covers it.
        // The augment forks in the module directory, where Quarkus also reads .env and
        // config/application.properties: both are keyed, present or not.
        ctx.named(AUGMENT_STEP)
                .inputs(
                        In.classes(),
                        In.runtimeEntries(),
                        In.config(),
                        In.repositories(),
                        In.projectFiles(ManifestNames.ENV),
                        In.projectFiles("config"))
                .outputs("quarkus-app", NATIVE_SOURCES)
                .run(QuarkusPlugin::runAugment);
    }

    @Override
    public void test(TestContext ctx) {
        // The model names this checkout's classes and module, and jars in this home's stores, by
        // absolute path (Quarkus reads it so): in another checkout it would boot this one's classes.
        ctx.named(TEST_MODEL_STEP)
                .inputs(In.classes(), In.testRuntimeEntries(), In.config(), In.repositories(), In.location())
                .outputs(TEST_MODEL_DIR)
                .contributesTestJvmArgs(TEST_JVM_ARGS)
                .oneTestJvm()
                .run(QuarkusPlugin::runTestModel);
    }

    @Override
    public void pack(PackageContext ctx) {
        ctx.inputs(In.classes(), In.runtimeEntries(), In.stepOutput(AUGMENT_STEP), In.config())
                .produce("quarkus-fast-jar", QuarkusPlugin::produceFastJar);
    }

    private static void runAugment(TaskExec exec) throws Exception {
        Path classes = exec.classesDir();
        if (!Files.isDirectory(classes)) {
            throw new IOException("no classes to augment at " + classes);
        }

        Path outRoot = exec.outputDir("quarkus-app");
        Path nativeSourcesOut = exec.outputDir(NATIVE_SOURCES);
        Path listFile = writeRuntimeList(exec, exec.scratch().resolve("runtime-jars.tsv"));
        List<Path> cp = toolClasspath(exec);

        String baseName = exec.project().name();
        exec.label("quarkus augment (" + baseName + ")");

        String quarkusVersion = quarkusVersion(exec);
        // The schema admits its two values and defaults to fast-jar (jk-plugin.toml).
        String packageType = exec.config().stringOpt("package").orElseThrow();
        // The routes file carries credentials: written inside the try, so the finally removes it.
        Path notices = HostTemp.file("quarkus-notices", ".txt");
        Path routes = null;
        TaskExec.ToolRun.Result run;
        try {
            routes = writeRepositoryRoutes(exec);
            run = exec.java()
                    .classpath(cp)
                    .arg(PreferIpv4.JVM_FLAG)
                    .arg(ForkNotices.flag(notices))
                    .arg(NO_ANALYTICS)
                    .args(FORK_JVM_FLAGS)
                    .arg("-Djava.util.logging.manager=org.jboss.logmanager.LogManager")
                    .arg("-D" + QuarkusAugmentMain.PACKAGE_TYPE + "=" + packageType)
                    .arg("-Djk.quarkus.native.sources=" + exec.project().nativeDeclared())
                    .arg("-Djk.quarkus.native.sources.out=" + nativeSourcesOut)
                    .mainClass(QuarkusAugmentMain.class.getName())
                    .args(augmentArgs(exec, classes, outRoot, baseName, listFile, quarkusVersion, routes))
                    .cwd(exec.moduleDir())
                    .run();
            ForkNotices.relay(notices, exec);
        } finally {
            if (routes != null) Files.deleteIfExists(routes);
            Files.deleteIfExists(notices);
        }
        String unindexed = unindexedBeans(exec, classes);
        if (run.exit() != 0) {
            // Fail loudly: a cached "success" with no quarkus-app would silently ship a
            // non-production artifact on every later build.
            String hint = unindexed != null && run.output().contains(UNSATISFIED) ? " " + unindexed : "";
            throw new IOException("quarkus-augment failed (exit " + run.exit() + "):" + hint + "\n"
                    + failureText(QuarkusAugmentMain.LOG_PREFIX, run.output()));
        }
        if (unindexed != null) exec.notice(unindexed);
    }

    /** What Quarkus's bean container throws for an injection point no bean it sees satisfies. */
    private static final String UNSATISFIED = "UnsatisfiedResolutionException";

    private static @Nullable String unindexedBeans(TaskExec exec, Path classes) throws IOException {
        return UnindexedBeans.notice(
                exec.runtimeEntries(), classes, exec.moduleDir().resolve("config"));
    }

    /**
     * The {@value #DEPLOYMENT_CLOSURE} and {@value #TEST_DEPLOYMENT_CLOSURE} closures: every file
     * Quarkus's resolver reads building the production, or the test, application model from the
     * lock being written — the extensions' {@code -deployment} artifacts and their closure, and each
     * POM it walks — resolved in a fork on the augment's own tool classpath ({@link
     * QuarkusLockClosureMain}), each with where the resolver holds its bytes. The lock pins them and
     * the sync stages them, so the augment and the test model read them from the store. What the
     * fork says a build of this lock would leave out of the application reaches {@code exec} as a
     * notice, which {@code jk lock} says.
     */
    @Override
    public List<Pin> lockClosure(String name, TaskExec exec, List<RuntimeEntry> testRuntimeEntries) throws Exception {
        List<RuntimeEntry> entries;
        if (DEPLOYMENT_CLOSURE.equals(name)) {
            entries = exec.runtimeEntries();
        } else if (TEST_DEPLOYMENT_CLOSURE.equals(name)) {
            entries = testRuntimeEntries;
        } else {
            throw new IOException("quarkus resolves no lock closure named `" + name + "`");
        }
        exec.label("quarkus " + name + " closure (" + exec.project().name() + ")");
        Path scratch = exec.scratch();
        Path list = writeRuntimeList(entries, scratch.resolve(name + "-jars.tsv"));
        Path out = scratch.resolve(name + ".txt");
        Path notices = HostTemp.file("quarkus-notices", ".txt");
        Path routes = null;
        TaskExec.ToolRun.Result run;
        try {
            routes = writeRepositoryRoutes(exec);
            run = exec.java()
                    .classpath(toolClasspath(exec))
                    .arg(ForkNotices.flag(notices))
                    .arg(NO_ANALYTICS)
                    .args(FORK_JVM_FLAGS)
                    .mainClass(QuarkusLockClosureMain.class.getName())
                    .args(List.of(
                            exec.classesDir().toString(),
                            scratch.resolve("resolve-" + name).toString(),
                            exec.project().group(),
                            exec.project().name(),
                            exec.project().version(),
                            list.toString(),
                            quarkusVersion(exec),
                            routes.toString(),
                            closureRepositories(exec, name),
                            Boolean.toString(exec.offline()),
                            out.toString()))
                    .cwd(exec.moduleDir())
                    .run();
            ForkNotices.relay(notices, exec);
        } finally {
            if (routes != null) Files.deleteIfExists(routes);
            Files.deleteIfExists(notices);
        }
        if (run.exit() != 0 || !Files.isRegularFile(out)) {
            throw new IOException("quarkus " + name + " closure failed (exit " + run.exit() + "):\n"
                    + failureText(QuarkusLockClosureMain.LOG_PREFIX, run.output()));
        }
        List<Pin> files = new ArrayList<>();
        for (String line : Files.readAllLines(out, StandardCharsets.UTF_8)) {
            if (line.isBlank()) continue;
            int tab = line.indexOf('\t');
            files.add(
                    tab < 0
                            ? new Pin(line.strip(), null)
                            : new Pin(line.substring(0, tab), Path.of(line.substring(tab + 1))));
        }
        return files;
    }

    /**
     * Resolve the locked test closure into a serialized {@code ApplicationModel} and hand the
     * forked test JVM its path. The model names {@code target/classes} as the application's
     * one root, so the test bootstrap indexes the application archive once — a Maven workspace read
     * off the module's {@code pom.xml} would add {@code target/classes}, the parent of both class
     * trees, and every bean would register twice.
     */
    private static void runTestModel(TaskExec exec) throws Exception {
        Path classes = exec.classesDir();
        if (!Files.isDirectory(classes)) {
            throw new IOException("no classes to model at " + classes);
        }
        Path outDir = exec.outputDir(TEST_MODEL_DIR);
        Path listFile = writeRuntimeList(exec, exec.scratch().resolve("test-runtime-jars.tsv"));
        exec.label("quarkus test model (" + exec.project().name() + ")");
        Path notices = HostTemp.file("quarkus-notices", ".txt");
        Path routes = null;
        TaskExec.ToolRun.Result run;
        try {
            routes = writeRepositoryRoutes(exec);
            run = exec.java()
                    .classpath(toolClasspath(exec))
                    .arg(PreferIpv4.JVM_FLAG)
                    .arg(ForkNotices.flag(notices))
                    .arg(NO_ANALYTICS)
                    .args(FORK_JVM_FLAGS)
                    .arg("-Djava.util.logging.manager=org.jboss.logmanager.LogManager")
                    .mainClass(QuarkusTestModelMain.class.getName())
                    .args(testModelArgs(exec, classes, outDir, listFile, quarkusVersion(exec), routes))
                    .cwd(exec.moduleDir())
                    .run();
            ForkNotices.relay(notices, exec);
        } finally {
            if (routes != null) Files.deleteIfExists(routes);
            Files.deleteIfExists(notices);
        }
        if (run.exit() != 0) {
            throw new IOException("quarkus-test-model failed (exit " + run.exit() + "):\n"
                    + failureText(QuarkusTestModelMain.LOG_PREFIX, run.output()));
        }
        Path model = outDir.resolve(QuarkusTestModelMain.MODEL_FILE);
        if (!Files.isRegularFile(model)) {
            throw new IOException("quarkus-test-model wrote no " + model);
        }
        String unindexed = unindexedBeans(exec, classes);
        if (unindexed != null) exec.notice(unindexed);
        Files.write(exec.scratch().resolve(TEST_JVM_ARGS), testJvmArgs(model), StandardCharsets.UTF_8);
    }

    /**
     * The arguments every test JVM of a Quarkus module forks with: the serialized model's path.
     * The test bootstrap keeps one augmented application resident per test profile for the JVM's
     * life — the discovery JVM that lists the classes included, since {@code @QuarkusTest}
     * augments as its classes load — and a test JVM's metaspace is the JVM's own, uncapped, as
     * under Surefire; the module's {@code [java.test] jvm-args} come after this and are the one place a
     * cap comes from.
     */
    static List<String> testJvmArgs(Path model) {
        return List.of(
                "-D" + QuarkusTestModelMain.SERIALIZED_TEST_APP_MODEL + "="
                        + model.toAbsolutePath().normalize(),
                NO_ANALYTICS);
    }

    /**
     * The test-model fork's positional argument vector — the contract {@link
     * QuarkusTestModelMain#main} parses. Same shape as {@link #augmentArgs} without the base name:
     * the model is serialized, not augmented.
     */
    static List<String> testModelArgs(
            TaskExec exec, Path classes, Path outDir, Path listFile, String quarkusVersion, Path routes) {
        return List.of(
                exec.moduleDir().toString(),
                classes.toString(),
                outDir.toString(),
                exec.project().group(),
                exec.project().name(),
                exec.project().version(),
                listFile.toString(),
                quarkusVersion,
                exec.requireExtra(PLATFORM_PROPS_EXTRA).toString(),
                routes.toString(),
                closureRepository(exec, TEST_DEPLOYMENT_CLOSURE),
                Boolean.toString(exec.offline()));
    }

    /**
     * The routed remote repositories the engine handed this step, written for the fork's resolver
     * outside the step's scratch: the file carries credentials, and the scratch is what the action
     * cache keeps. The caller deletes it once the fork has returned.
     */
    private static Path writeRepositoryRoutes(TaskExec exec) throws IOException {
        Path routes = HostTemp.file("quarkus-repositories", ".jsonl");
        try {
            RepositoryRoutes.write(exec.repositories(), routes);
        } catch (IOException | RuntimeException e) {
            Files.deleteIfExists(routes);
            throw e;
        }
        return routes;
    }

    /**
     * The declared entries as {@code gav<TAB>jar} lines for a fork. The coordinate rides on the
     * entry: deriving it from the path cannot work because jk serves the classpath out of the
     * content-addressed store, so {@code jar} is a hash. A workspace member's line says it is one:
     * no repository has its coordinate.
     */
    private static Path writeRuntimeList(TaskExec exec, Path listFile) throws IOException {
        return writeRuntimeList(exec.runtimeEntries(), listFile);
    }

    /** {@code entries} as the lines {@link LockedClosure#line} writes, one an entry with a jar. */
    static Path writeRuntimeList(List<RuntimeEntry> entries, Path listFile) throws IOException {
        List<String> lines = new ArrayList<>();
        for (RuntimeEntry e : entries) {
            Path jar = e.jar();
            if (jar == null || !Files.isRegularFile(jar)) continue;
            lines.add(LockedClosure.line(e.gav(), jar.toAbsolutePath().normalize(), e.member()));
        }
        Files.write(listFile, lines, StandardCharsets.UTF_8);
        return listFile;
    }

    /**
     * Pure bootstrap: worker jar + one BOM-aligned tool closure (step-dep quarkus-bootstrap). The
     * engine resolves core + maven-resolver under quarkus-bootstrap-bom — no dual freestyle trees,
     * no hand-pinned smallrye modules.
     */
    private static List<Path> toolClasspath(TaskExec exec) throws IOException {
        List<Path> cp = new ArrayList<>();
        cp.add(ToolJars.codeSource(QuarkusPlugin.class));
        // The forked mains parse their offline flag with the engine's host helpers and read the
        // repository routes with the SDK's; both jars are on the plugin's loader, never on a bare
        // fork's classpath.
        cp.add(ToolJars.codeSource(EnvValues.class));
        cp.add(ToolJars.codeSource(RepositoryRoute.class));
        Path tools = exec.requireExtra(BOOTSTRAP_EXTRA);
        if (Files.isDirectory(tools)) {
            cp.addAll(ToolJars.classpath(tools));
        } else if (Files.isRegularFile(tools)) {
            cp.add(tools);
        } else {
            throw new IOException("step-dependency `" + BOOTSTRAP_EXTRA + "` missing at " + tools);
        }
        return cp;
    }

    /**
     * [java.quarkus] version may be a selector ("^4"); the forks hand it to Maven as a real version
     * when they resolve the platform BOM and its properties artifact. Take the version the lock
     * actually chose, which is what quarkus-core resolved to.
     */
    private static String quarkusVersion(TaskExec exec) throws IOException {
        return supported(resolvedQuarkusVersion(exec.runtimeEntries())
                .orElseGet(() -> exec.config().string("version")));
    }

    /**
     * {@code version}, when it is of the line this plugin drives. The table refuses an older one it
     * names; a selector such as {@code latest}, or another BOM, can still have locked one.
     */
    static String supported(String version) throws IOException {
        String major = version.split("[.-]", 2)[0];
        if (!major.matches("\\d+") || Integer.parseInt(major) >= OLDEST_QUARKUS) return version;
        throw new IOException("jk-lock.toml holds Quarkus " + version + ", and JumpKick supports Quarkus "
                + OLDEST_QUARKUS + " and later: set [java.quarkus] version to one, then run jk update");
    }

    /**
     * The augment's positional argument vector — the contract {@link QuarkusAugmentMain#main}
     * parses, in one place so both ends can be read together and pinned by a test.
     *
     * <p>Offline is positional rather than a {@code -D}: the augment is a grandchild JVM, and the
     * engine's per-job decision has to arrive as data it cannot be launched without. The platform
     * properties path is positional for the same reason — it is a step-dependency the engine
     * fetched through jk's repo stack, and the augment must never resolve the coordinate itself.
     * So is the repository-routes file: the remotes the augment's own resolver may ask are the
     * ones jk routed for this module, and it must never fall back to Maven's defaults.
     */
    static List<String> augmentArgs(
            TaskExec exec,
            Path classes,
            Path outRoot,
            String baseName,
            Path listFile,
            String quarkusVersion,
            Path routes) {
        return List.of(
                exec.moduleDir().toString(),
                classes.toString(),
                outRoot.toString(),
                baseName,
                exec.project().group(),
                exec.project().name(),
                exec.project().version(),
                listFile.toString(),
                quarkusVersion,
                exec.requireExtra(PLATFORM_PROPS_EXTRA).toString(),
                routes.toString(),
                closureRepository(exec, DEPLOYMENT_CLOSURE),
                Boolean.toString(exec.offline()));
    }

    /**
     * The lock closure {@code closure} as the engine hands it to the step that reads it — a
     * Maven-layout repository of every pinned file, linked from the store — or blank when none
     * was handed over: the forks' resolver's only local tail.
     */
    static String closureRepository(TaskExec exec, String closure) {
        return exec.extra("lock-closure." + closure).map(Path::toString).orElse("");
    }

    /** The extras that name the directories of what jk already holds, {@code lock-closure-held.<n>}. */
    static final String HELD_EXTRA = "lock-closure-held";

    /**
     * What a lock closure's fork reads before any remote repository, as a path list: the seed the
     * engine linked ({@link #closureRepository}), then each directory the engine names as what it
     * already holds ({@value #HELD_EXTRA}{@code .0}, {@code .1}, …: jk's store, whose parents and
     * BOMs the seed leaves out).
     */
    static String closureRepositories(TaskExec exec, String closure) {
        List<Path> dirs = new ArrayList<>();
        exec.extra("lock-closure." + closure).ifPresent(dirs::add);
        for (int i = 0; ; i++) {
            Optional<Path> held = exec.extra(HELD_EXTRA + "." + i);
            if (held.isEmpty()) break;
            dirs.add(held.get());
        }
        return Classpaths.join(dirs);
    }

    /** What a fast-jar package lays beside its jar. */
    private static final List<String> FAST_JAR_SIBLINGS = List.of("lib", "app", "quarkus", "quarkus-app");

    static void produceFastJar(PackageIo io) throws Exception {
        Path outJar = io.artifactPath();
        Files.createDirectories(outJar.getParent());

        Path augmentRoot = io.stepOutput(AUGMENT_STEP)
                .orElseThrow(() -> new IOException("quarkus-augment produced no output; rebuild with -r"));
        // Uber-jar: single self-contained runner (no sibling lib/).
        Path uber = findUberJar(augmentRoot);
        if (uber != null) {
            io.label("package " + outJar.getFileName() + " (quarkus uber-jar)");
            Files.copy(uber, outJar, StandardCopyOption.REPLACE_EXISTING);
            // A fast-jar package laid these beside the jar; left there, an image built from this
            // directory ships the old layout next to the new runner.
            for (String child : FAST_JAR_SIBLINGS) {
                Path stale = outJar.resolveSibling(child);
                if (Files.exists(stale)) PathUtil.deleteRecursivelyOrThrow(stale);
            }
            return;
        }
        // Fast-jar: quarkus-run.jar + relative Class-Path into lib/.
        Path runJar = findQuarkusRunJar(augmentRoot);
        if (runJar == null) {
            throw new IOException("no quarkus-run.jar or *-runner.jar under " + augmentRoot + "; rebuild with -r");
        }
        Path layoutRoot = runJar.getParent(); // directory containing quarkus-run.jar + lib/
        if (layoutRoot == null) throw new IOException("quarkus-run.jar has no parent directory: " + runJar);
        io.label("package " + outJar.getFileName() + " (quarkus-run.jar)");
        for (String child : List.of("lib", "app", "quarkus")) {
            Path src = layoutRoot.resolve(child);
            if (Files.isDirectory(src)) {
                Path dest = outJar.resolveSibling(child);
                if (Files.exists(dest)) {
                    PathUtil.deleteRecursivelyOrThrow(dest);
                }
                stageTree(src, dest, "lib".equals(child) ? QuarkusPlugin::isJar : rel -> false);
                io.produced(dest);
            }
        }
        Files.copy(runJar, outJar, StandardCopyOption.REPLACE_EXISTING);
        // Canonical quarkus-app/ tree for docs / docker layering.
        Path appDir = outJar.resolveSibling("quarkus-app");
        if (Files.exists(appDir)) {
            PathUtil.deleteRecursivelyOrThrow(appDir);
        }
        stageTree(layoutRoot, appDir, rel -> rel.startsWith("lib") && isJar(rel));
        // The run jar's Class-Path needs these siblings — declare them so a packaging
        // cache hit after `jk clean` restores a runnable layout, not a lone jar.
        io.produced(appDir);
    }

    private static @Nullable Path findQuarkusRunJar(Path root) throws IOException {
        if (!Files.isDirectory(root)) return null;
        // Prefer a runner whose sibling lib/ exists (fast-jar Class-Path is relative).
        Path nested = root.resolve("quarkus-app").resolve("quarkus-run.jar");
        if (Files.isRegularFile(nested) && Files.isDirectory(nested.resolveSibling("lib"))) {
            return nested;
        }
        Path direct = root.resolve("quarkus-run.jar");
        if (Files.isRegularFile(direct) && Files.isDirectory(root.resolve("lib"))) {
            return direct;
        }
        Path[] runner = {null};
        // The sibling lib/ probe is the one stat, and only a regular quarkus-run.jar pays it.
        PathUtil.forEachEntry(root, PathUtil.deeperThan(root, 5), (p, attrs) -> {
            if (!attrs.isRegularFile()
                    || !p.getFileName().toString().equals("quarkus-run.jar")
                    || !Files.isDirectory(p.resolveSibling("lib"))) {
                return true;
            }
            runner[0] = p;
            return false;
        });
        if (runner[0] != null) return runner[0];
        return Files.isRegularFile(direct) ? direct : null;
    }

    /**
     * The uber jar the augment staged in its output, {@code quarkus-app/}. A fast-jar tree has other
     * {@code *-runner.jar} files (the {@code native-sources/} input, {@code lib/boot}'s
     * bootstrap runner), so only the staged name counts.
     */
    private static @Nullable Path findUberJar(Path root) {
        Path staged = root.resolve("quarkus-app").resolve(QuarkusAugmentMain.UBER_JAR_FILE);
        return Files.isRegularFile(staged) ? staged : null;
    }

    /**
     * The Quarkus version this build resolved to, read off {@code io.quarkus:quarkus-core} in the
     * runtime closure. Empty when the closure has no Quarkus core — the caller falls back to the
     * configured floor and the augment reports whatever Maven makes of it.
     */
    static Optional<String> resolvedQuarkusVersion(List<RuntimeEntry> entries) {
        for (RuntimeEntry e : entries) {
            if ("io.quarkus".equals(e.group()) && "quarkus-core".equals(e.artifact())) {
                return e.version().isEmpty() ? Optional.empty() : Optional.of(e.version());
            }
        }
        return Optional.empty();
    }

    /**
     * Lay {@code from} out at {@code to}, leaving out plugin scratch: {@code .jk-*} must not ride
     * into a staged layout. A file {@code link} accepts, by its path relative to {@code from}, is
     * hard-linked where the filesystem allows. That is for dependency jars, which a fast-jar lays out
     * twice and nothing writes after the augment staged them; everything else is copied.
     */
    private static void stageTree(Path from, Path to, Predicate<Path> link) throws IOException {
        PathUtil.copyTree(
                from,
                to,
                dir -> dir.getFileName() != null && dir.getFileName().toString().startsWith(".jk-"),
                target -> false,
                file -> link.test(from.relativize(file)));
    }

    private static boolean isJar(Path rel) {
        return rel.getFileName() != null && rel.getFileName().toString().endsWith(".jar");
    }

    /** How many of the fork's last lines a failure carries; Quarkus's own stack trace fits. */
    private static final int FAILURE_TAIL_LINES = 60;

    /**
     * A failed fork's report: the fork's own {@code <prefix>:} lines — the remote repositories it
     * was routed to, the locked closure it resolved — kept at the top, then its last {@link
     * #FAILURE_TAIL_LINES} lines. A header line already inside that window is not repeated. The
     * head is what explains a routing or closure problem, and a long augment log pushes it out of
     * any tail.
     */
    static String failureText(String prefix, String output) {
        String said = output == null ? "" : PickedUpOptions.drop(output);
        if (said.isBlank()) return "";
        String[] lines = said.split("\n");
        int from = Math.max(0, lines.length - FAILURE_TAIL_LINES);
        List<String> kept = new ArrayList<>();
        String header = prefix + ":";
        for (int i = 0; i < from; i++) {
            if (lines[i].startsWith(header)) kept.add(lines[i]);
        }
        kept.addAll(Arrays.asList(lines).subList(from, lines.length));
        return String.join("\n", kept);
    }
}
