// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths.Shape;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.LockClosures;
import cc.jumpkick.runtime.PluginBuild;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.TaskDecl;
import cc.jumpkick.task.FileHashMemo;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Supplier;
import java.util.jar.JarFile;
import org.jspecify.annotations.Nullable;

/**
 * The bridge to jk's build plugins: one mechanism for every plugin that generates sources before
 * the compile (protobuf, antlr, avro, openapi, jooq, jaxb, json-schema, asyncapi, the generic
 * generator, localizer, …), with jk's own plugin jars and jk's own protocol, instead of a port per
 * plugin.
 *
 * <ul>
 *   <li>The plugins are jk's workers as jk ships them, laid down beside the pack by {@code
 *       assemble.sh} ({@link PluginBundles}: {@code plugins/<id>/} holds the jar and its runtime
 *       closure). Their {@code jk-plugin.toml} manifests are installed into jk's {@link
 *       PluginTableRegistry} before any manifest is read, so {@code [java.protobuf]} parses and
 *       validates as {@code [java.protobuf]} does under jk.
 *   <li>Planning asks the plugin what it declares (jk's {@code describe} op, a fork of the plugin
 *       worker answered once per plugin, config and project facts, then memoized here and on disk)
 *       and turns each source-generating step into one action, {@code java:plugin-step}: its
 *       declared inputs as action inputs (module files by content, classpaths, chained steps), its
 *       config and its tools (the lock's {@code tool} digests) in the key, its declared output
 *       directories as outputs. The compile reads what a step contributes as sources.
 *   <li>The step runs on the {@code javac} worker's slot, which writes jk's spec file ({@link
 *       SpecWriter}) and forks the plugin worker JVM on it, as jk's engine forks one per step: a
 *       plugin may hold class loaders, threads or native state, so it never runs inside a pack
 *       JVM. jkd leases the fork as the action's {@code cost.childBytes}.
 * </ul>
 *
 * What is not carried yet is said by {@link Unsupported} and {@link #unsupported}: a step that
 * contributes classes, plugin commands.
 */
final class Plugins {

    private Plugins() {}

    /** The step kind of a plugin step. */
    static final String KIND_STEP = "java:plugin-step";

    /** The heap a forked plugin worker gets, and what jkd leases for it beside the javac worker. */
    static final long STEP_HEAP_BYTES = 512L << 20;

    static final long STEP_CHILD_BYTES = STEP_HEAP_BYTES + (192L << 20);

    /**
     * The plugins this bridge carries: those that generate sources ahead of the compile and do
     * nothing else (no packager, no classes transform, no test-time contribution). Every other
     * bundled plugin stays refused by {@link Unsupported}, with its reason.
     */
    static final Set<String> CARRIED = Set.of(
            "protobuf",
            "antlr",
            "avro",
            "openapi",
            "jooq",
            "jaxb",
            "json-schema",
            "asyncapi",
            "generator",
            "localizer",
            "taglib",
            // Its boot-jar packager (and -parameters, its BOM); its AOT step for jk native ({@link
            // #nativeStep}), never for the jar, and that is said.
            "spring-boot",
            // Its BOM and -parameters (javac and Kotlin); the AOT step (aot, on with [java.native]) is
            // not run, and says so.
            "micronaut",
            // Checkstyle, PMD, SpotBugs and detekt: checks after the compile ({@link #check}).
            "lint",
            // Its augmentation after the compile ({@link #product}) and the fast-jar packager that
            // reads it, its test model for @QuarkusTest ({@link #feedsTestJvm}); the closures its
            // resolver reads are pinned in the lock (Resolutions). Dev mode and its native build
            // are not run, and say so.
            "quarkus",
            // Its bytecode enhancer, a step that replaces the compiled classes (ClassesTransform).
            "hibernate",
            // No step: its manifest's JVM modules ride the test JVMs and jk run (JvmModules).
            "javafx",
            // Its boot-jar packager, the grails-app roots (PluginRoots), its BOM and -parameters.
            "grails",
            // The platform's jars provided to the compiles and test JVMs (PluginProvided), its test
            // environment step (arguments and jars for every test JVM, one JVM) and the plugin zip.
            "intellij");

    /**
     * The plugins whose step forks load jk's own classes (the plugin's worker jar on the fork's
     * classpath, built for the pack's JDK): their forks run on the JDK this host runs on, not the
     * member's, which may be older (Quarkus's augment of a Java 21 application).
     */
    static final Set<String> HOST_JDK_FORKS = Set.of("quarkus", "intellij");

    // ---- the bundled plugins -----------------------------------------------------------------

    private static volatile @Nullable Map<String, Path> bundled;

    /** Where the plugins lie: {@code $JK_PACK_JAVA_PLUGINS}, else {@code plugins/} beside the pack's lib. */
    static @Nullable Path root() {
        String env = ProcessEnv.get("JK_PACK_JAVA_PLUGINS");
        if (env != null && !env.isBlank()) return Path.of(env);
        try {
            var src = Plugins.class.getProtectionDomain().getCodeSource();
            if (src == null) return null;
            Path jar = Path.of(src.getLocation().toURI());
            Path lib = jar.getParent();
            Path pack = lib == null ? null : lib.getParent();
            return pack == null ? null : pack.resolve("plugins");
        } catch (URISyntaxException | RuntimeException e) {
            return null;
        }
    }

    /**
     * The bundled plugins by id, each its directory; installs their manifests into jk's registry
     * the first time (idempotent, process-wide).
     */
    static Map<String, Path> bundled() {
        Map<String, Path> b = bundled;
        if (b != null) return b;
        synchronized (Plugins.class) {
            if (bundled != null) return bundled;
            Map<String, Path> out = new TreeMap<>();
            Path root = root();
            if (root != null && Files.isDirectory(root)) {
                try {
                    for (Path dir : PathUtil.childDirectories(root)) {
                        out.put(dir.getFileName().toString(), dir);
                        Path jar = workerJar(dir);
                        if (jar != null) PluginTableRegistry.installFromJar(jar);
                    }
                } catch (IOException e) {
                    // an unreadable plugins dir: no plugin is carried, and Unsupported says so
                }
            }
            bundled = Map.copyOf(out);
            return bundled;
        }
    }

    /** Whether the bridge runs the plugin {@code id} here (carried and laid down beside the pack). */
    static boolean carries(String id) {
        return CARRIED.contains(id) && bundled().containsKey(id);
    }

    /** The jar of a plugin's directory that holds its {@code jk-plugin.toml}, or null. */
    static @Nullable Path workerJar(Path dir) {
        try {
            for (Path jar : jars(dir)) {
                try (JarFile j = new JarFile(jar.toFile())) {
                    if (j.getEntry(ManifestNames.PLUGIN_MANIFEST) != null) return jar;
                }
            }
        } catch (IOException e) {
            return null;
        }
        return null;
    }

    /** The classpath of a plugin's fork: every jar of its directory, its worker jar first. */
    static List<Path> classpath(String id) throws IOException {
        Path dir = bundled().get(id);
        if (dir == null) throw new IOException("plugin " + id + " is not laid down beside the Java pack");
        List<Path> out = new ArrayList<>();
        Path worker = workerJar(dir);
        // A worker with no plugin manifest (the image builder): its own jk-<id> jar leads.
        if (worker == null) {
            for (Path jar : jars(dir)) {
                if (jar.getFileName().toString().startsWith(id + "-")) worker = jar;
            }
        }
        if (worker != null) out.add(worker);
        for (Path jar : jars(dir)) {
            if (!jar.equals(worker)) out.add(jar);
        }
        return out;
    }

    /** The jars of a plugin's directory, by name. */
    private static List<Path> jars(Path dir) throws IOException {
        List<Path> out = new ArrayList<>();
        for (Path f : PathUtil.childFiles(dir)) {
            if (f.getFileName().toString().endsWith(".jar")) out.add(f);
        }
        out.sort(null);
        return out;
    }

    /** The digest of a plugin's code: its jars by content, for every key of its steps. */
    private static final Map<String, String> CODE = new ConcurrentHashMap<>();

    static String codeDigest(String id) throws IOException {
        String known = CODE.get(id);
        if (known != null) return known;
        StringBuilder sb = new StringBuilder();
        for (Path jar : classpath(id)) {
            sb.append(jar.getFileName())
                    .append('=')
                    .append(Hashing.sha256Hex(jar))
                    .append('\n');
        }
        String d = Hashing.sha256Hex(sb.toString().getBytes(StandardCharsets.UTF_8));
        CODE.put(id, d);
        return d;
    }

    // ---- describe ----------------------------------------------------------------------------

    private static final Map<String, PluginDeclarations> DESCRIBED = new ConcurrentHashMap<>();

    /**
     * The project facts a plugin is handed for {@code b} ({@code PluginBuild.facts}), its version the
     * one the request ships ({@link SnapshotQualifier}): a packager names and stamps its artifact with
     * it, as a plain jar is named.
     */
    static ProjectFacts facts(JkBuild b, @Nullable String main) {
        return PluginBuild.facts(SnapshotQualifier.qualify(b, Set.of()), main);
    }

    /**
     * What {@code active} declares for this module ({@code describe}): memoized by the plugin's
     * code, its config and the project facts, here and in jk's cache directory, so a host that
     * restarted forks no plugin to plan.
     */
    static PluginDeclarations describe(ActivePlugin active, JkBuild b, PluginCode code)
            throws IOException, InterruptedException {
        String id = active.manifest().id();
        ProjectFacts facts = Plugins.facts(b, b.mainClass());
        String key = Hashing.sha256Hex(
                        (code.digest() + '|' + PluginBuild.configToken(active.config()) + '|' + facts.token())
                                .getBytes(StandardCharsets.UTF_8))
                .substring(0, 24);
        PluginDeclarations known = DESCRIBED.get(key);
        if (known != null) return known;
        Path cached =
                JkDirs.cache().resolve("pack-java").resolve("plugin-describe").resolve(id + "-" + key + ".jsonl");
        List<String> lines;
        if (Files.isRegularFile(cached)) {
            lines = Files.readAllLines(cached, StandardCharsets.UTF_8);
        } else {
            SpecWriter w = new SpecWriter()
                    .op(PluginProtocol.OP_DESCRIBE, null, id)
                    .configValues(active.config().values())
                    .project(facts)
                    .offline(true);
            Path spec = w.writeTempSpec();
            try {
                PluginFork.Result r = code.fork(id, prefixOf(active), spec);
                if (r.error() != null || r.exit() != 0) {
                    throw new IOException("plugin " + id + " describe failed: " + r.failure());
                }
                lines = r.replies();
            } finally {
                Files.deleteIfExists(spec);
            }
            // Another host may be writing or reading the same answer: replaced atomically.
            StringBuilder text = new StringBuilder();
            for (String line : lines) text.append(line).append('\n');
            AtomicWrites.replace(cached, text.toString().getBytes(StandardCharsets.UTF_8));
        }
        PluginDeclarations d = PluginDeclarations.decode(lines);
        DESCRIBED.put(key, d);
        return d;
    }

    static String prefixOf(ActivePlugin active) {
        PluginDescriptor.Code code = active.manifest().code();
        return code == null ? "" : code.protocolPrefix();
    }

    // ---- planning ----------------------------------------------------------------------------

    /** A member's plugin steps as actions, and what the compile reads of them. */
    /**
     * A member's plugin steps as actions, what the compile reads of them, what is built without
     * (a step the bridge does not run, or runs for {@code jk native} only: warnings, the latter
     * for every other verb), and what stops the member (a step whose tools
     * cannot be had: errors, since the compile would miss what it generates).
     */
    record Planned(
            List<Object> actions,
            List<Object> compileInputs,
            List<Object> testCompileInputs,
            List<Object> testSourceDirs,
            List<Object> testJvmInputs,
            StepJvmArgs.Tools testJvmTools,
            boolean oneTestJvm,
            @Nullable String classesAction,
            List<String> problems,
            List<String> nativeOnly,
            List<String> errors) {
        static final Planned NONE = new Planned(
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                new StepJvmArgs.Tools(),
                false,
                null,
                List.of(),
                List.of(),
                List.of());
    }

    /**
     * The input role of a file whose lines ride every test JVM ({@code contributesTestJvmArgs}):
     * named by the file's path below the step output it lies in.
     */
    static final String ROLE_TEST_JVM_ARGS = "test-jvm-args";

    /**
     * The input role of a file whose lines (jar paths) join every test JVM's classpath ({@code
     * contributesTestClasspath}), named as {@link #ROLE_TEST_JVM_ARGS}'s.
     */
    static final String ROLE_TEST_CLASSPATH = "test-classpath";

    /** The input roles the compile reads a plugin step's contributions under. */
    static final String ROLE_GENERATED_SOURCES = "generated-sources";

    static final String ROLE_GENERATED_RESOURCES = "generated-resources";

    /** Whether {@code b} at {@code dir} has an active plugin table this bridge carries. */
    static boolean anyActive(JkBuild b, Path dir) {
        bundled();
        return ActivePlugins.of(b, dir).stream().anyMatch(ThirdPartyPlugins::runs);
    }

    /**
     * The plugin steps of {@code m}: one {@code java:plugin-step} action per source-generating
     * step its active plugins declare, in declaration order; a step only the test compile reads
     * (test protos) only when {@code tests} are planned, one that feeds the test JVMs only when
     * they also run ({@code runsTests}), a product the packager reads only when the jar is
     * {@code packaged}, a check after the compile only where {@code checks} place it ({@link
     * LintVerb}), and a step that
     * replaces the compiled classes ({@link ClassesTransform}) only where the {@code jar} is.
     */
    static Planned plan(
            Members.Member m,
            JkBuild b,
            Resolutions.Resolved r,
            String toolchain,
            String javaHome,
            String packCode,
            Members members,
            RepoGroup repos,
            Planner.Picked picked,
            List<Object> compileClasspathInputs,
            boolean tests,
            boolean runsTests,
            boolean packaged,
            LintVerb.Checks checks,
            boolean jar)
            throws IOException, InterruptedException {
        bundled();
        List<ActivePlugin> active = ActivePlugins.of(b, m.dir());
        if (active.isEmpty()) return Planned.NONE;
        String prefix = Planner.prefix(m);
        List<Object> actions = new ArrayList<>();
        List<Object> compileIns = new ArrayList<>();
        List<Object> testCompileIns = new ArrayList<>();
        List<Object> testSourceDirs = new ArrayList<>();
        List<Object> testJvmIns = new ArrayList<>();
        StepJvmArgs.Tools testJvmTools = new StepJvmArgs.Tools();
        boolean oneTestJvm = false;
        String classesAction = null;
        List<String> problems = new ArrayList<>();
        List<String> nativeOnly = new ArrayList<>();
        List<String> errors = new ArrayList<>();
        PluginBuild.StepTools tools = new PluginBuild.StepTools();
        for (ActivePlugin a : active) {
            String id = a.manifest().id();
            if (!ThirdPartyPlugins.runs(a)) continue;
            PluginCode.Described described = PluginCode.described(a, b, r, repos, errors, problems);
            if (described == null) continue;
            PluginCode code = described.code();
            // Beside the pack, jk's own are part of its identity; a declared plugin's lie in the store.
            if (code.declared()) for (Path own : code.classpath()) picked.readTool(own);
            PluginDeclarations decls = described.decls();
            for (TaskDecl step : decls.steps()) {
                // The step a native image needs (Spring's AOT) is Natives' to plan. A JVM program
                // misses it only where its own table asked for it, not an image's table.
                if (!code.declared() && step.name().equals(nativeImageStep(a))) {
                    if (!b.nativeImage()
                            || describe(a, b.withNative(null), code).step(step.name()) != null)
                        nativeOnly.add("[" + a.manifest().path() + "] step " + step.name()
                                + ", which runs for jk native only");
                    continue;
                }
                String unsupported =
                        code.declared() ? ThirdPartyPlugins.unsupported(step, decls) : unsupported(step, decls);
                if (unsupported != null) {
                    (code.declared() ? errors : problems)
                            .add("[" + a.manifest().path() + "] step " + step.name() + " " + unsupported);
                    continue;
                }
                if (!tests && testsOnly(step)) continue;
                boolean transform = ClassesTransform.runs(step);
                if (transform && !jar) continue;
                if (transform && classesAction != null) {
                    errors.add("[" + a.manifest().path() + "] step " + step.name()
                            + " replaces the compiled classes, and so does " + classesAction
                            + "; only one step may");
                    continue;
                }
                // A step that feeds the test JVMs runs only where they do.
                if (feedsTestJvm(step) && !(tests && runsTests)) continue;
                // A product of the compiled classes the packager reads (Quarkus's augmentation):
                // planned where the packager is, for the jar.
                boolean product = product(step, decls);
                if (product && !packaged) continue;
                // A check reads the compiled classes: planned where LintVerb places it, never for
                // jk compile or jk run, so its tools are fetched only then.
                if (!product && check(step) && !LintVerb.planned(a, checks)) continue;
                String stepId = prefix + "java:plugin:" + step.name();
                if (transform) classesAction = stepId;
                StepInputs in = stepInputs(
                        m,
                        r,
                        members,
                        a,
                        decls,
                        step,
                        new StepClasses(prefix + Planner.KIND_COMPILE, () -> {
                            List<Object> runtime = new ArrayList<>(compileClasspathInputs);
                            Planner.addPackages(runtime, r.runtime(), "runtime-classpath");
                            return runtime;
                        }),
                        compileClasspathInputs,
                        repos);
                List<String> keyed = new ArrayList<>(in.keyed());
                String forkHome = HOST_JDK_FORKS.contains(id) ? hostJavaHome(javaHome) : javaHome;
                Map<String, Object> extras;
                Map<String, Object> probe;
                try {
                    extras = stepTools(tools, m, b, id, step, r.lock(), repos, picked, keyed);
                    probe = KeyProbes.plan(
                            m, id, a.config(), code, step, extras, in.ins(), toolchain, forkHome, packCode);
                } catch (IOException | RuntimeException e) {
                    errors.add("[" + a.manifest().path() + "] step " + step.name() + ": " + e.getMessage());
                    continue;
                }
                if (probe != null) actions.add(probe);
                actions.add(stepAction(
                        m,
                        b,
                        a,
                        code,
                        step,
                        stepId,
                        in,
                        keyed,
                        extras,
                        toolchain,
                        forkHome,
                        packCode,
                        b.mainClass(),
                        null,
                        product
                                ? "package"
                                : feedsTestJvm(step)
                                        ? "test"
                                        : transform ? "compile" : check(step) ? "check" : "generate"));
                StepJvmArgs.planned(step, stepId, step.contributesTestJvmArgs(), ROLE_TEST_JVM_ARGS, testJvmIns);
                StepJvmArgs.planned(step, stepId, step.contributesTestClasspath(), ROLE_TEST_CLASSPATH, testJvmIns);
                if (feedsTestJvm(step)) testJvmTools.add(extras, keyed);
                if (step.oneTestJvm()) oneTestJvm = true;
                for (String rel : step.contributesSources()) {
                    compileIns.add(J.obj("role", ROLE_GENERATED_SOURCES, "action", stepId, "output", outputName(rel)));
                }
                for (String rel : step.contributesResources()) {
                    compileIns.add(
                            J.obj("role", ROLE_GENERATED_RESOURCES, "action", stepId, "output", outputName(rel)));
                }
                for (String rel : step.contributesTestSources()) {
                    testCompileIns.add(
                            J.obj("role", ROLE_GENERATED_SOURCES, "action", stepId, "output", outputName(rel)));
                    testSourceDirs.add(outputPath(step, rel));
                }
            }
        }
        return new Planned(
                actions,
                compileIns,
                testCompileIns,
                testSourceDirs,
                testJvmIns,
                testJvmTools,
                oneTestJvm,
                classesAction,
                problems,
                nativeOnly,
                errors);
    }

    /** What the key's line of a tool, by its content, starts with. */
    static final String TOOL = "tool:";

    /**
     * The tools {@code step} reads, fetched as the lock pins them and keyed by their bytes in
     * {@code keyed}: its {@code [[contribute.step-dependency]]} artifacts, and the closures the
     * plugin resolved for the lock, as the repositories its resolver takes them from.
     */
    private static Map<String, Object> stepTools(
            PluginBuild.StepTools tools,
            Members.Member m,
            JkBuild b,
            String plugin,
            TaskDecl step,
            Lockfile lock,
            RepoGroup repos,
            Planner.Picked picked,
            List<String> keyed)
            throws IOException, InterruptedException {
        Map<String, Object> extras = new TreeMap<>();
        List<PluginContributions.StepDep> deps = tools.forConsumer(b, m.dir(), lock, step.name());
        for (Map.Entry<String, Path> t :
                tools.fetch(deps, JkStores.storeCas(), lock, repos).entrySet()) {
            extras.put(t.getKey(), t.getValue().toString());
            keyed.add(TOOL + t.getKey() + "=" + picked.readTool(t.getValue()));
        }
        for (LockClosures.Repo closure :
                tools.lockClosures(b, m.dir(), JkStores.storeCas(), lock, plugin, step.name(), repos)) {
            Path repo = closure.materialize();
            picked.readToolDirectory(repo);
            extras.put(closure.extra(), repo.toString());
            keyed.add(TOOL + closure.token());
        }
        StepPlaces.into(step, TestPick.workspaceRoot(m), m.dir(), extras, keyed);
        return extras;
    }

    // ---- the step a native image needs ---------------------------------------------------------

    /**
     * The step without whose output a native image of {@code a}'s program cannot start ({@code
     * [packaging] native-image-step}: Spring's {@code spring-aot}), or null when its manifest names
     * none.
     */
    static @Nullable String nativeImageStep(ActivePlugin a) {
        var shape = a.packaging();
        String step = shape == null ? null : shape.nativeImageStep();
        return step == null || step.isBlank() ? null : step;
    }

    /** A planned native step: its action, and what of its output leads the image's class path. */
    record NativeStep(Map<String, Object> action, List<Object> classpath) {}

    /**
     * Why the bridge does not run {@code step} ahead of a native image, or null when it does: it
     * reads what any step may, the compiled classes too, and what it adds (classes, resources) is
     * for the image's class path alone.
     */
    static @Nullable String nativeUnsupported(TaskDecl step) {
        if (step.transforms()) return "replaces the compiled classes";
        if (step.keyProbe() != null) return "reads a live input, which jk native does not probe";
        if (!step.contributesSources().isEmpty()) return "contributes sources, which the compile would have read";
        if (feedsTestJvm(step) || step.testOnly()) return "contributes to the test JVM";
        String unread = unread(step, true);
        if (unread != null) return unread;
        List<String> added = new ArrayList<>(step.contributesClasses());
        added.addAll(step.contributesResources());
        for (String rel : added) {
            if (!step.outputs().contains(rel)) return "contributes " + rel + ", which is none of its outputs";
        }
        return null;
    }

    /**
     * {@code step} of jk's own plugin {@code a} for {@code c}'s native image of {@code main} (null:
     * the one main class the worker finds, as the packager does): run on the member's classes and
     * the class path the image is built of, keyed and cached as any plugin step is, and on the JDK
     * that runs it: what a framework decides ahead of time may ask which Java this is.
     */
    static NativeStep nativeStep(
            Shipping.Context c,
            @Nullable String main,
            ActivePlugin a,
            PluginCode code,
            PluginDeclarations decls,
            TaskDecl step,
            Members members,
            RepoGroup repos)
            throws IOException, InterruptedException {
        Members.Member m = c.m();
        JkBuild b = m.build();
        String id = a.manifest().id();
        StepInputs in = stepInputs(
                m,
                c.r(),
                members,
                a,
                decls,
                step,
                new StepClasses(c.compile(), c::runtimeDeps),
                c.siblingClasspath(),
                repos);
        List<String> keyed = new ArrayList<>(in.keyed());
        Map<String, Object> extras =
                stepTools(new PluginBuild.StepTools(), m, b, id, step, c.r().lock(), repos, c.picked(), keyed);
        String home = c.jdk().home();
        if (main == null) in.ins().add(mainFound(c));
        String stepId = Planner.prefix(m) + "java:plugin:" + step.name();
        Map<String, Object> action = stepAction(
                m,
                b,
                a,
                code,
                step,
                stepId,
                in,
                keyed,
                extras,
                c.jdk().toolchain(),
                HOST_JDK_FORKS.contains(id) ? hostJavaHome(home) : home,
                c.code(),
                main,
                J.obj(
                        SPEC_SCAN_MAIN,
                        main == null ? true : null,
                        Unshipped.SPEC,
                        Unshipped.of(b, m.dir(), c.r().lock()).spec()),
                "package");
        action.put("toolchainExact", true);
        List<Object> added = new ArrayList<>();
        for (List<String> rels : List.of(step.contributesClasses(), step.contributesResources())) {
            for (String rel : rels) added.add(J.obj("role", "added", "action", stepId, "output", outputName(rel)));
        }
        return new NativeStep(action, added);
    }

    /** The key of a worker's spec that has it find the main class in the compiled classes itself. */
    static final String SPEC_SCAN_MAIN = "scanMain";

    /**
     * What an action that finds the main class itself waits for: the member's jar, whose packager
     * looks first and says why there is no one answer, so that is said once.
     */
    static Map<String, Object> mainFound(Shipping.Context c) {
        return J.obj("role", "after", "action", c.jar(), "output", "jar");
    }

    /**
     * Whether {@code step} feeds the test JVMs: arguments every one starts with, or jars on every
     * one's classpath.
     */
    static boolean feedsTestJvm(TaskDecl step) {
        return !step.contributesTestJvmArgs().isEmpty()
                || !step.contributesTestClasspath().isEmpty();
    }

    /**
     * Whether {@code step} is a product of the compiled classes: it reads them, contributes nothing
     * to a compile, and the plugin's packager reads its output ({@code In.stepOutput}): Quarkus's
     * augmentation, whose application tree the fast-jar packager lays out.
     */
    static boolean product(TaskDecl step, PluginDeclarations decls) {
        PluginDeclarations.PackagerDecl p = decls.packager();
        return step.inputs().contains("classes")
                && step.contributesSources().isEmpty()
                && step.contributesResources().isEmpty()
                && step.contributesTestSources().isEmpty()
                && !feedsTestJvm(step)
                && p != null
                && p.inputs().contains("step:" + step.name());
    }

    /** The declared output {@code rel} lies in (itself or a directory above it), or null. */
    static @Nullable String outputOf(TaskDecl step, String rel) {
        Path file = Path.of(rel).normalize();
        for (String out : step.outputs()) {
            if (file.startsWith(Path.of(out).normalize())
                    && !file.equals(Path.of(out).normalize())) return out;
        }
        return null;
    }

    /**
     * The JDK a fork that loads jk's own classes runs on: the member's when it is at least the one
     * this host runs on, else this host's (jk's classes are built for it).
     */
    static String hostJavaHome(String memberHome) {
        String host = System.getProperty("java.home");
        try {
            if (Planner.feature(Path.of(memberHome)) >= Runtime.version().feature()) return memberHome;
        } catch (RuntimeException e) {
            // an unreadable release file: this host's JDK, which can load the classes
        }
        return host;
    }

    /** Whether only the test compile reads what {@code step} writes. */
    private static boolean testsOnly(TaskDecl step) {
        return !step.contributesTestSources().isEmpty()
                && step.contributesSources().isEmpty()
                && step.contributesResources().isEmpty();
    }

    /** A step's inputs as jkd reads them, with what the worker needs of the sibling and chained ones. */
    private record StepInputs(
            List<Object> ins,
            Map<String, Object> siblingFiles,
            Map<String, Object> chained,
            List<Object> entries,
            List<Object> repositories,
            List<String> keyed) {}

    /**
     * Where a step finds the member's compiled classes (the action whose {@code classes} output
     * they are) and its runtime class path.
     */
    private record StepClasses(String action, Supplier<List<Object>> runtime) {}

    /**
     * What {@code step} reads, by its declared inputs: the member's files, sibling members' trees,
     * an earlier step's outputs, the compile or runtime classpath. {@code config} is keyed apart,
     * and {@code location} with the tools ({@link StepPlaces}).
     */
    private static StepInputs stepInputs(
            Members.Member m,
            Resolutions.Resolved r,
            Members members,
            ActivePlugin a,
            PluginDeclarations decls,
            TaskDecl step,
            StepClasses compiled,
            List<Object> compileClasspathInputs,
            RepoGroup repos)
            throws IOException {
        List<Object> ins = new ArrayList<>();
        Map<String, Object> siblingFiles = new LinkedHashMap<>();
        Map<String, Object> chained = new LinkedHashMap<>();
        List<Object> entries = new ArrayList<>();
        List<Object> routes = new ArrayList<>();
        List<String> keyed = new ArrayList<>();
        for (String input : step.inputs()) {
            if (input.equals("config")) continue; // keyed below
            if (input.startsWith("project:")) {
                projectInput(ins, m, m.dir(), input.substring("project:".length()), "project");
            } else if (input.startsWith("sibling:")) {
                String cfgKey = input.substring("sibling:".length());
                List<Object> dirs = new ArrayList<>();
                for (Path d : siblingDirs(m, members, a.manifest(), cfgKey)) {
                    dirs.add(d.toString());
                    projectInput(ins, m, d, ".", "sibling:" + cfgKey);
                }
                siblingFiles.put(cfgKey, dirs);
            } else if (input.startsWith("step:")) {
                String other = input.substring("step:".length());
                TaskDecl o = decls.step(other);
                List<Object> names = new ArrayList<>();
                if (o != null) {
                    for (String out : o.outputs()) {
                        ins.add(J.obj(
                                "role",
                                "step:" + other,
                                "action",
                                Planner.prefix(m) + "java:plugin:" + other,
                                "output",
                                outputName(out)));
                        names.add(out);
                    }
                }
                chained.put(other, names);
            } else if (input.equals("classes")) {
                ins.add(J.obj("role", "classes", "action", compiled.action(), "output", "classes"));
            } else if (input.equals("compile-classpath")) {
                for (Object o : compileClasspathInputs) ins.add(withRole(o, "compile-classpath"));
                Planner.addPackages(ins, r.compileMain(), "compile-classpath");
            } else if (input.equals("runtime-classpath")) {
                for (Object o : compiled.runtime().get()) ins.add(withRole(o, "runtime-classpath"));
            } else if (input.equals("runtime-entries")) {
                entries(
                        m,
                        members,
                        r.runtime(),
                        Unshipped.of(m.build(), m.dir(), r.lock()).ships(),
                        ins,
                        entries);
            } else if (input.equals("test-runtime-entries")) {
                List<Resolutions.Pkg> own = new ArrayList<>(r.testRuntime());
                own.removeAll(r.testRunner());
                entries(m, members, own, Shape.of(ClasspathResolver.TEST), ins, entries);
            } else if (input.equals("repositories")) {
                StepRoutes.of(repos).into(routes, keyed);
            }
        }
        return new StepInputs(ins, siblingFiles, chained, entries, routes, keyed);
    }

    /**
     * The runtime entries a step or packager reads, in classpath order, added to {@code ins} and
     * {@code entries}: each sibling member's jar, on the class path of {@code shape}, then each package of {@code pkgs}, each with its coordinate and file name as jk's plugins
     * read them ({@code entry} lines).
     */
    static void entries(
            Members.Member m,
            Members members,
            List<Resolutions.Pkg> pkgs,
            Shape shape,
            List<Object> ins,
            List<Object> entries) {
        int n = entries.size();
        for (Members.Member s : members.closure(m.id(), shape)) {
            String name = "e" + n++;
            ins.add(J.obj("role", ROLE_ENTRY, "name", name, "action", LibraryJar.action(s), "output", "jar"));
            entries.add(J.obj(
                    "name",
                    name,
                    "file",
                    s.name() + "-" + s.version() + ".jar",
                    "group",
                    s.group(),
                    "artifact",
                    s.name(),
                    "version",
                    s.version(),
                    PluginFork.MEMBER,
                    true));
        }
        for (Resolutions.Pkg k : pkgs) {
            String name = "e" + n++;
            ins.add(J.obj("role", ROLE_ENTRY, "name", name, "package", k.id(), "version", k.version()));
            String[] ga = k.id().startsWith("maven:") ? k.id().substring(6).split(":") : new String[] {"", k.id()};
            entries.add(J.obj(
                    "name",
                    name,
                    "file",
                    k.file(),
                    "group",
                    ga[0],
                    "artifact",
                    ga.length > 1 ? ga[1] : k.id(),
                    "version",
                    k.version()));
        }
    }

    /**
     * The {@code java:plugin-step} action of {@code step}: the plugin forked on the javac pool with
     * its spec, {@code more} added to it, for a program whose main class is {@code main}.
     */
    private static Map<String, Object> stepAction(
            Members.Member m,
            JkBuild b,
            ActivePlugin a,
            PluginCode code,
            TaskDecl step,
            String stepId,
            StepInputs in,
            List<String> keyed,
            Map<String, Object> extras,
            String toolchain,
            String javaHome,
            String packCode,
            @Nullable String main,
            @Nullable Map<String, Object> more,
            String stage)
            throws IOException {
        String id = a.manifest().id();
        List<Object> outs = new ArrayList<>();
        for (String out : step.outputs()) {
            outs.add(J.obj("name", outputName(out), "path", outputPath(step, out), "kind", "dir"));
        }
        // A step's findings (a check's every one) go to a report jkd reads after the run and on a
        // cache hit, as a compile's do, so a warning below the step's threshold is said again.
        outs.add(J.obj("name", DIAGNOSTICS, "path", "plugin/" + step.name() + ".diagnostics.jsonl", "kind", "file"));
        SpecWriter head = new SpecWriter()
                .op(PluginProtocol.OP_RUN_STEP, step.name(), id)
                .configValues(LintVerb.keyed(a))
                .project(Plugins.facts(b, main));
        Map<String, Object> spec = J.obj(
                "op",
                PluginFork.OP,
                "plugin",
                id,
                "declared",
                code.spec(),
                "prefix",
                prefixOf(a),
                "step",
                step.name(),
                "head",
                new ArrayList<Object>(head.lines()),
                "javaHome",
                javaHome,
                "moduleDir",
                m.dir().toString(),
                "outputs",
                new ArrayList<Object>(step.outputs()),
                "extras",
                extras,
                "chained",
                in.chained(),
                "siblingFiles",
                in.siblingFiles(),
                "entries",
                in.entries().isEmpty() ? null : in.entries(),
                "repositories",
                in.repositories().isEmpty() ? null : in.repositories(),
                StepSecrets.SPEC,
                StepSecrets.named(a.config()));
        if (more != null) spec.putAll(more);
        return J.obj(
                "id",
                stepId,
                "member",
                m.id(),
                "kind",
                KIND_STEP,
                "label",
                step.name(),
                "stage",
                stage,
                "inputs",
                in.ins(),
                "outputs",
                outs,
                "toolchain",
                toolchain,
                "key",
                Planner.tookEnv(
                        Planner.key(
                                packCode,
                                "plugin",
                                id + "@" + code.digest(),
                                "spec",
                                Hashing.sha256Hex(
                                        String.join("\n", head.lines()).getBytes(StandardCharsets.UTF_8)),
                                "tools",
                                String.join("\n", keyed),
                                "more",
                                more == null ? null : MiniJson.write(more),
                                StepSecrets.SPEC,
                                StepSecrets.keyed(a.config())),
                        "spec",
                        a.config().env()),
                // The worker reads the secrets the step names from it.
                "jobEnv",
                a.config().secrets().isEmpty() ? null : true,
                "cost",
                J.obj("childBytes", STEP_CHILD_BYTES),
                "reports",
                J.list(J.obj("output", DIAGNOSTICS, "format", Planner.DIAGNOSTICS_FORMAT)),
                "logins",
                StepRoutes.logins(in.repositories(), code.spec() != null),
                "run",
                J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec)));
    }

    /** The output a step's diagnostics report is written to. */
    static final String DIAGNOSTICS = "diagnostics";

    /**
     * Whether {@code step} is a check: it reads the compiled classes and contributes nothing to
     * the build (jk's lint steps), so it runs after the compile and only its findings and its
     * success are its result.
     */
    static boolean check(TaskDecl step) {
        return step.inputs().contains("classes")
                && step.contributesSources().isEmpty()
                && step.contributesResources().isEmpty()
                && !feedsTestJvm(step)
                && !step.transforms();
    }

    /** Why the bridge does not run {@code step} yet, or null when it does. */
    static @Nullable String unsupported(TaskDecl step, PluginDeclarations decls) {
        String transform = ClassesTransform.unsupported(step);
        if (transform != null) return transform;
        for (String rel : step.contributesTestJvmArgs()) {
            if (outputOf(step, rel) == null) return "contributes " + rel + ", which is in none of its outputs";
        }
        for (String rel : step.contributesTestClasspath()) {
            if (outputOf(step, rel) == null) return "contributes " + rel + ", which is in none of its outputs";
        }
        if (step.testOnly() && !feedsTestJvm(step)) {
            return "contributes to the test JVM, which the Java pack does not run yet";
        }
        if (!step.contributesClasses().isEmpty()) return "contributes classes, which the Java pack does not run yet";
        String unread =
                unread(step, check(step) || product(step, decls) || feedsTestJvm(step) || ClassesTransform.runs(step));
        if (unread != null) return unread;
        for (String rel : step.contributesSources()) {
            if (!step.outputs().contains(rel)) return "contributes " + rel + ", which is none of its outputs";
        }
        for (String rel : step.contributesResources()) {
            if (!step.outputs().contains(rel)) return "contributes " + rel + ", which is none of its outputs";
        }
        for (String rel : step.contributesTestSources()) {
            if (!step.outputs().contains(rel)) return "contributes " + rel + ", which is none of its outputs";
        }
        return null;
    }

    /** The input of {@code step} the bridge does not hand it, as a refusal, or null when it hands it every one. */
    private static @Nullable String unread(TaskDecl step, boolean classes) {
        for (String input : step.inputs()) {
            boolean ok = input.equals("config")
                    || (classes && input.equals("classes"))
                    || input.startsWith("project:")
                    || input.startsWith("sibling:")
                    || input.startsWith("step:")
                    || input.equals("compile-classpath")
                    || input.equals("runtime-classpath")
                    || input.equals("runtime-entries")
                    || input.equals("test-runtime-entries")
                    || input.equals("repositories")
                    || input.equals(StepPlaces.INPUT);
            if (!ok) return "reads " + input + ", which the Java pack does not hand a plugin step yet";
        }
        return null;
    }

    /** Where a step's output lies below the member's outputs. */
    private static String outputPath(TaskDecl step, String rel) {
        return "plugin/" + step.name() + "/" + rel;
    }

    /** An output's action-output name: its path with {@code /} spelled {@code -}. */
    static String outputName(String rel) {
        return rel.replace('/', '-').replace('\\', '-');
    }

    private static Object withRole(Object input, String role) {
        @SuppressWarnings("unchecked")
        Map<String, Object> m = new LinkedHashMap<>((Map<String, Object>) input);
        m.put("role", role);
        m.remove("name");
        m.remove("interface");
        return m;
    }

    /**
     * A file, directory or glob below {@code base} the step reads, by content: a glob as written,
     * anything else as {@code <path>/**}, which is the file of that name too. What is there is not
     * asked: jkd reads the glob when the step runs, and a kept plan holds whichever comes. Below the member it is
     * member-relative; below a sibling, workspace-relative.
     */
    static void projectInput(List<Object> ins, Members.Member m, Path base, String rel, String role) {
        String r = rel.replace('\\', '/');
        if (r.equals(".")) r = "";
        String glob;
        if (r.contains("*")) glob = r;
        else glob = r.isEmpty() ? "**" : r + "/**";
        Path member = m.dir().toAbsolutePath().normalize();
        Path b = base.toAbsolutePath().normalize();
        if (b.equals(member)) {
            ins.add(J.obj("role", role, "glob", glob));
            return;
        }
        Path root = TestPick.workspaceRoot(m);
        String prefix = root.relativize(b).toString().replace('\\', '/');
        ins.add(J.obj("role", role, "glob", prefix.isEmpty() ? glob : prefix + "/" + glob, "base", "workspace"));
    }

    /** Each dependency sibling's directory under {@code key} of its own table. */
    static List<Path> siblingDirs(Members.Member m, Members members, PluginDescriptor plugin, String key) {
        PluginDescriptor.SchemaKey schemaKey = plugin.schema().get(key);
        @Nullable Object fallback = schemaKey == null ? null : schemaKey.normalizedDefault();
        List<Path> out = new ArrayList<>();
        for (Members.Member s : members.closure(m.id(), ClasspathResolver.RUNTIME)) {
            var table = s.build().pluginConfig(plugin.id());
            if (table.isEmpty()) continue;
            Object value = table.get().values().getOrDefault(key, fallback);
            if (value instanceof String rel && !rel.isBlank()) out.add(s.dir().resolve(rel));
            if (value instanceof List<?> rels) {
                for (Object rel : rels)
                    if (rel instanceof String str && !str.isBlank())
                        out.add(s.dir().resolve(str));
            }
        }
        return out;
    }

    /** By path alone: a directory's stamp says nothing (each use touches it), and its name says its content. */
    private static final StampedMemo<Path, String, String> DIRECTORY_DIGESTS = StampedMemo.bounded(4_096);

    /** A fetched tool by content: a file's sha256, a directory's (a closure, an unpacked archive) tree. */
    static String toolDigest(Path p) throws IOException {
        if (!Files.isDirectory(p)) return FileHashMemo.contentHash(p);
        try {
            return DIRECTORY_DIGESTS.get(p, "directory", () -> directoryDigest(p));
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static String directoryDigest(Path p) {
        try {
            Set<String> lines = new TreeSet<>();
            PathUtil.forEachRegularFile(
                    p, (f, attrs) -> lines.add(p.relativize(f).toString().replace('\\', '/') + "=" + attrs.size()));
            // A content-addressed directory (jk's closure and archive caches are named by what they
            // hold): its name and its listing stand for its bytes.
            return Hashing.sha256Hex(
                    (p.getFileName() + "\n" + String.join("\n", lines)).getBytes(StandardCharsets.UTF_8));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    // ---- packaging ---------------------------------------------------------------------------

    /**
     * The module's packager: what the jar action runs instead of jk's plain jar, the extension of
     * the artifact it writes there, and the JVM flags a run of that artifact takes.
     */
    record Packaging(
            String plugin,
            Map<String, Object> run,
            List<Object> inputs,
            List<Object> outputs,
            String key,
            Set<String> env,
            boolean program,
            boolean scansMain,
            String extension,
            List<String> runArgs) {}

    /** The input role of a runtime entry the packager lays into the artifact. */
    static final String ROLE_ENTRY = "entry";

    /**
     * The carried plugin that packages {@code m}'s main artifact (Spring Boot's boot jar), as the
     * jar action's run, inputs and key; null when none does. Its entries are the member's runtime
     * closure in classpath order (each with its coordinate and file name, as jk's packager reads
     * them), its tools the packager lane the lock pins.
     */
    static @Nullable Packaging packager(
            Members.Member m,
            JkBuild b,
            Resolutions.Resolved r,
            String javaHome,
            Members members,
            RepoGroup repos,
            Planner.Picked picked)
            throws IOException, InterruptedException {
        return packager(m, b, r, javaHome, members, repos, picked, null);
    }

    /** A packager is asked for the module's war, over the web files of {@code web}, if it has any. */
    record War(@Nullable Path web) {}

    /**
     * As above, or with {@code war} the packager's war of the module: one that starts by itself, with
     * what where it runs may bring marked ({@link Unshipped#warLib}).
     */
    static @Nullable Packaging packager(
            Members.Member m,
            JkBuild b,
            Resolutions.Resolved r,
            String javaHome,
            Members members,
            RepoGroup repos,
            Planner.Picked picked,
            @Nullable War war)
            throws IOException, InterruptedException {
        bundled();
        var found = ActivePlugins.packager(b, m.dir());
        if (found.isEmpty() || !ThirdPartyPlugins.jksOwn(found.get())) return null;
        ActivePlugin a = found.get();
        String id = a.manifest().id();
        PluginDeclarations decls = describe(a, b, PluginCode.bundled(id));
        if (decls.packager() == null) return null;
        List<Object> ins = new ArrayList<>();
        List<Object> entries = new ArrayList<>();
        Unshipped unshipped = Unshipped.of(b, m.dir(), r.lock());
        List<Resolutions.Pkg> held = war == null ? unshipped.packaged(r.runtime()) : unshipped.packages(r.runtime());
        entries(m, members, held, unshipped.ships(), ins, entries);
        if (war != null) Bundles.markProvided(m, r, members, unshipped, ins, entries);
        // The steps whose output the packager reads (In.stepOutput: Quarkus's augmentation), each
        // by its first output, the directory the worker hands over being the one that output lies in.
        // Only a product the bridge plans ({@link #plan}): a step output is optional to a packager
        // (Spring Boot's spring-aot, not declared without aot = true and not run, is read if there).
        Map<String, Object> chained = new TreeMap<>();
        for (String input : decls.packager().inputs()) {
            if (!input.startsWith("step:")) continue;
            String other = input.substring("step:".length());
            TaskDecl o = decls.step(other);
            if (o == null || o.outputs().isEmpty() || !product(o, decls) || unsupported(o, decls) != null) continue;
            String first = o.outputs().getFirst();
            ins.add(J.obj(
                    "role",
                    "step:" + other,
                    "action",
                    Planner.prefix(m) + "java:plugin:" + other,
                    "output",
                    outputName(first)));
            chained.put(other, J.list(first));
        }
        Map<String, Object> extras = new TreeMap<>();
        List<String> keyed = new ArrayList<>();
        for (Map.Entry<String, Path> t : PluginBuild.fetchPackagerDependencies(
                        b, m.dir(), JkStores.storeCas(), r.lock(), repos)
                .entrySet()) {
            extras.put(t.getKey(), t.getValue().toString());
            keyed.add(TOOL + t.getKey() + "=" + picked.readTool(t.getValue()));
        }
        SpecWriter head = new SpecWriter()
                .op(PluginProtocol.OP_PACKAGE, null, id)
                .configValues(a.config().values())
                .project(Plugins.facts(b, b.mainClass()));
        // No declared main: the worker finds the one compiled main, as jk's PlannerPlugin.resolvedMain
        // does, when the packager's shape asks for a scan (Spring Boot's Start-Class).
        var scanShape = a.packaging();
        boolean scanMain =
                (b.mainClass() == null || b.mainClass().isBlank()) && scanShape != null && scanShape.mainScan();
        String key = Hashing.sha256Hex((id + "@" + codeDigest(id) + "\n" + String.join("\n", head.lines()) + "\n"
                        + (scanMain ? "scan-main\n" : "")
                        + String.join("\n", keyed) + "\n" + entries)
                .getBytes(StandardCharsets.UTF_8));
        Map<String, Object> run = J.obj(
                "worker",
                J.obj(
                        "pool",
                        PackWorkerMain.POOL_JAVAC,
                        "spec",
                        J.obj(
                                "op",
                                PluginFork.OP_PACKAGE,
                                "plugin",
                                id,
                                "prefix",
                                prefixOf(a),
                                "head",
                                new ArrayList<Object>(head.lines()),
                                "javaHome",
                                javaHome,
                                "moduleDir",
                                m.dir().toString(),
                                "entries",
                                entries,
                                "extras",
                                extras,
                                "chained",
                                chained.isEmpty() ? null : chained,
                                "besideJar",
                                besideJarNames(a),
                                // A packager that generates the entry point takes a main only if there is one.
                                "mainOptional",
                                scanShape != null && scanShape.ownEntryPoint() ? true : null,
                                // The main class declared, unless the entry point is the packager's own.
                                MainClass.SPEC,
                                b.mainClass() == null
                                                || b.mainClass().isBlank()
                                                || scanShape != null && scanShape.ownEntryPoint()
                                        ? null
                                        : b.mainClass(),
                                SPEC_SCAN_MAIN,
                                scanMain,
                                Unshipped.SPEC,
                                unshipped.spec(),
                                PluginFork.OUTPUT,
                                war == null ? null : "war",
                                PluginFork.WEBAPP,
                                war == null || war.web() == null
                                        ? null
                                        : war.web().toString())));
        var shape = a.packaging();
        boolean program = shape != null && "jar".equals(shape.execMode()) && shape.selfContained();
        // What a packager lays beside the jar (Quarkus's fast-jar: the application tree, and the
        // lib/, app/ and quarkus/ its run jar's Class-Path names), declared so a cache hit restores
        // a runnable layout, not a lone jar.
        List<Object> outs = new ArrayList<>();
        for (String dir : besideJar(a)) outs.add(J.obj("name", outputName(dir), "path", dir, "kind", "dir"));
        return new Packaging(
                id,
                run,
                ins,
                outs,
                key,
                a.config().env(),
                program,
                scanMain,
                PluginShapes.extension(shape),
                PluginShapes.runArgs(shape));
    }

    /**
     * The directories {@code a}'s packager writes beside the jar: Quarkus's fast-jar lays its
     * application tree ({@code [packaging] app-dir}) and the run jar's siblings there; an uber-jar,
     * the plugin's packaging variant without one, nothing.
     */
    private static @Nullable List<Object> besideJarNames(ActivePlugin a) {
        List<Object> out = new ArrayList<>();
        for (String dir : besideJar(a)) out.add(outputName(dir));
        return out.isEmpty() ? null : out;
    }

    static List<String> besideJar(ActivePlugin a) {
        var shape = a.packaging();
        if (shape == null || shape.appDir() == null || shape.appDir().isBlank()) return List.of();
        return List.of("lib", "app", "quarkus", shape.appDir());
    }
}
