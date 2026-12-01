// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.model.JkBuild;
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
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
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
 *       validates as {@code [protobuf]} does under jk.
 *   <li>Planning asks the plugin what it declares (jk's {@code describe} op, a fork of the plugin
 *       worker answered once per plugin, config and project facts, then memoized here and on disk)
 *       and turns each source-generating step into one action, {@code java:plugin-step}: its
 *       declared inputs as action inputs (module files by content, classpaths, chained steps), its
 *       config and its tools (the lock's {@code [[tool]]} digests) in the key, its declared output
 *       directories as outputs. The compile reads what a step contributes as sources.
 *   <li>The step runs on the {@code javac} worker's slot, which writes jk's spec file ({@link
 *       SpecWriter}) and forks the plugin worker JVM on it, as jk's engine forks one per step: a
 *       plugin may hold class loaders, threads or native state, so it never runs inside a pack
 *       JVM. jkd leases the fork as the action's {@code cost.childBytes}.
 * </ul>
 *
 * What is not carried yet is said by {@link Unsupported} and {@link #unsupported}: a step that
 * contributes classes or to the test classpath, plugin commands.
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
            // Its boot-jar packager (and -parameters, its BOM); the AOT step (aot = true) is not run.
            "spring-boot",
            // Its BOM and -parameters (javac and Kotlin); the AOT step (aot, on with [native]) is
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
            "javafx");

    /**
     * The plugins whose step forks load jk's own classes (the plugin's worker jar on the fork's
     * classpath, built for the pack's JDK): their forks run on the JDK this host runs on, not the
     * member's, which may be older (Quarkus's augment of a Java 21 application).
     */
    static final Set<String> HOST_JDK_FORKS = Set.of("quarkus");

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
     * What {@code active} declares for this module ({@code describe}): memoized by the plugin's
     * code, its config and the project facts, here and in jk's cache directory, so a host that
     * restarted forks no plugin to plan.
     */
    static PluginDeclarations describe(ActivePlugin active, JkBuild b) throws IOException, InterruptedException {
        return describe(active, b, bundledCode(active.manifest().id()));
    }

    /** {@link #describe(ActivePlugin, JkBuild)} of the plugin whose code is {@code code}. */
    static PluginDeclarations describe(ActivePlugin active, JkBuild b, Code code)
            throws IOException, InterruptedException {
        String id = active.manifest().id();
        ProjectFacts facts = PluginBuild.facts(b, b.mainClass());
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
                PluginFork.Result r = PluginFork.run(
                        id,
                        code.classpath(),
                        code.declared(),
                        prefixOf(active),
                        spec,
                        System.getProperty("java.home"),
                        null,
                        null,
                        () -> false,
                        null);
                if (r.error() != null || r.exit() != 0) {
                    throw new IOException("plugin " + id + " describe failed: " + r.failure());
                }
                lines = r.replies();
            } finally {
                Files.deleteIfExists(spec);
            }
            Files.createDirectories(cached.getParent());
            Path tmp = cached.resolveSibling(
                    cached.getFileName() + ".tmp" + ProcessHandle.current().pid());
            Files.write(tmp, lines, StandardCharsets.UTF_8);
            Files.move(tmp, cached, StandardCopyOption.REPLACE_EXISTING);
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
     * (a step the bridge does not run: warnings), and what stops the member (a step whose tools
     * cannot be had: errors, since the compile would miss what it generates).
     */
    record Planned(
            List<Object> actions,
            List<Object> compileInputs,
            List<Object> testCompileInputs,
            List<Object> testJvmInputs,
            boolean oneTestJvm,
            @Nullable String classesAction,
            List<String> problems,
            List<String> errors) {
        static final Planned NONE =
                new Planned(List.of(), List.of(), List.of(), List.of(), false, null, List.of(), List.of());
    }

    /**
     * The input role of a file whose lines ride every test JVM ({@code contributesTestJvmArgs}):
     * named by the file's path below the step output it lies in.
     */
    static final String ROLE_TEST_JVM_ARGS = "test-jvm-args";

    /** The input roles the compile reads a plugin step's contributions under. */
    static final String ROLE_GENERATED_SOURCES = "generated-sources";

    static final String ROLE_GENERATED_RESOURCES = "generated-resources";

    /** Whether {@code b} at {@code dir} has an active plugin table this bridge carries. */
    static boolean anyActive(JkBuild b, Path dir) {
        bundled();
        for (ActivePlugin a : ActivePlugins.of(b, dir)) {
            if (runs(a)) return true;
        }
        return false;
    }

    /**
     * Whether the bridge runs {@code a}: one of jk's own plugins it carries, or a plugin the member
     * declares under {@code [java.plugins]} ({@link ThirdPartyPlugins}), whose jar runs only once
     * the planner's gate found it pinned and trusted.
     */
    static boolean runs(ActivePlugin a) {
        return ThirdPartyPlugins.declared(a) || carries(a.manifest().id());
    }

    /**
     * What forks for a plugin: its classpath and the digest of that code. jk's own plugins are
     * their directory beside the pack; a declared plugin is its verified jar in jk's store and the
     * SDK floor its lock pins ({@link ThirdPartyPlugins#floor}).
     */
    record Code(List<Path> classpath, String digest, boolean declared) {}

    /** The code of jk's own plugin {@code id}, laid down beside the pack. */
    static Code bundledCode(String id) throws IOException {
        return new Code(classpath(id), codeDigest(id), false);
    }

    /** The code of {@code a}: {@link #bundledCode} or, for a declared plugin, its jar and SDK floor. */
    static Code code(ActivePlugin a, Resolutions.Resolved r, RepoGroup repos) throws IOException, InterruptedException {
        if (!ThirdPartyPlugins.declared(a)) return bundledCode(a.manifest().id());
        var d = Objects.requireNonNull(a.declaration(), "declaration");
        ThirdPartyPlugins.Checked c = ThirdPartyPlugins.check(a.moduleDir(), d);
        Path jar = c.jar();
        if (jar == null) throw new IOException(c.problem());
        // The planner's gate refused an untrusted plugin already; nothing of one is ever loaded.
        if (!ThirdPartyPlugins.trusted(d)) throw new IOException(ThirdPartyPlugins.refusal(d));
        List<Path> floor = ThirdPartyPlugins.floor(d, a.manifest(), r.lock(), repos);
        List<Path> cp = new ArrayList<>();
        cp.add(jar);
        cp.addAll(floor);
        return new Code(List.copyOf(cp), ThirdPartyPlugins.codeDigest(jar, floor), true);
    }

    /**
     * The plugin steps of {@code m}: one {@code java:plugin-step} action per source-generating
     * step its active plugins declare, in declaration order; a step only the test compile reads
     * (test protos) only when {@code tests} are planned, one that feeds the test JVMs only when
     * they also run ({@code runsTests}), a product the packager reads only when the jar is
     * {@code packaged}, a check after the compile only when {@code checks} are, and a step that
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
            List<Object> compileClasspathInputs,
            boolean tests,
            boolean runsTests,
            boolean packaged,
            boolean checks,
            boolean jar)
            throws IOException, InterruptedException {
        bundled();
        List<ActivePlugin> active = ActivePlugins.of(b, m.dir());
        if (active.isEmpty()) return Planned.NONE;
        String prefix = Planner.prefix(m);
        List<Object> actions = new ArrayList<>();
        List<Object> compileIns = new ArrayList<>();
        List<Object> testCompileIns = new ArrayList<>();
        List<Object> testJvmIns = new ArrayList<>();
        boolean oneTestJvm = false;
        String classesAction = null;
        List<String> problems = new ArrayList<>();
        List<String> errors = new ArrayList<>();
        Map<String, Path> lockFile = new LinkedHashMap<>();
        PluginBuild.StepTools tools = new PluginBuild.StepTools();
        for (ActivePlugin a : active) {
            String id = a.manifest().id();
            if (!runs(a)) continue;
            Code code;
            PluginDeclarations decls;
            try {
                code = code(a, r, repos);
                decls = describe(a, b, code);
            } catch (IOException e) {
                if (!ThirdPartyPlugins.declared(a)) throw e;
                errors.add("[" + a.manifest().table() + "] " + e.getMessage());
                continue;
            }
            if (code.declared() && decls.packager() != null && ActivePlugins.packagesMainArtifact(a)) {
                errors.add("[" + a.manifest().table() + "] packages the main artifact, which the Java pack does not"
                        + " run for a declared plugin yet");
            }
            if (code.declared() && !decls.commands().isEmpty()) {
                problems.add("[" + a.manifest().table() + "] commands ("
                        + decls.commands().size() + "): a declared plugin's commands are not run by the Java pack yet");
            }
            for (TaskDecl step : decls.steps()) {
                String unsupported = unsupported(step, decls);
                if (unsupported == null && code.declared()) unsupported = declaredUnsupported(step, decls);
                if (unsupported != null && code.declared()) {
                    // A declared plugin's step the bridge does not run: its output would be missing.
                    errors.add("[" + a.manifest().table() + "] step " + step.name() + " " + unsupported);
                    continue;
                }
                if (unsupported != null) {
                    problems.add("[" + a.manifest().table() + "] step " + step.name() + " " + unsupported);
                    continue;
                }
                if (!tests && testsOnly(step)) continue;
                boolean transform = ClassesTransform.runs(step);
                if (transform && !jar) continue;
                if (transform && classesAction != null) {
                    errors.add("[" + a.manifest().table() + "] step " + step.name()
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
                // A check reads the compiled classes: planned where the verb builds the jar, not
                // for jk compile or jk run, so its tools are fetched only then.
                if (!product && check(step) && !checks) continue;
                String stepId = prefix + "java:plugin:" + step.name();
                if (transform) classesAction = stepId;
                StepInputs in = stepInputs(m, r, members, a, decls, step, prefix, compileClasspathInputs, repos);
                List<String> keyed = new ArrayList<>(in.keyed());
                // The tools the step reads, fetched as the lock pins them, keyed by their bytes.
                Map<String, Object> extras = new TreeMap<>();
                List<PluginContributions.StepDep> deps;
                try {
                    Path lf = lockFile.computeIfAbsent("lock", k -> materializedLock(r));
                    deps = tools.forConsumer(b, m.dir(), lf, step.name());
                    for (Map.Entry<String, Path> t :
                            tools.fetch(deps, b, JkStores.storeCas(), lf, repos).entrySet()) {
                        extras.put(t.getKey(), t.getValue().toString());
                        keyed.add("tool:" + t.getKey() + "=" + toolDigest(t.getValue()));
                    }
                    // The closures the plugin resolved for the lock that this step reads, as the
                    // repositories its resolver takes them from, keyed by every file's digest.
                    for (LockClosures.Repo closure :
                            tools.lockClosures(b, m.dir(), JkStores.storeCas(), lf, id, step.name())) {
                        extras.put(closure.extra(), closure.materialize().toString());
                        keyed.add("tool:" + closure.token());
                    }
                } catch (IOException | RuntimeException e) {
                    errors.add("[" + a.manifest().table() + "] step " + step.name() + ": " + e.getMessage());
                    continue;
                }
                String forkHome = HOST_JDK_FORKS.contains(id) ? hostJavaHome(javaHome) : javaHome;
                actions.add(stepAction(
                        m, b, a, code, step, stepId, in, keyed, extras, toolchain, forkHome, packCode, product));
                for (String rel : step.contributesTestJvmArgs()) {
                    String root = outputOf(step, rel);
                    if (root == null) continue; // unsupported() refused it
                    testJvmIns.add(J.obj(
                            "role",
                            ROLE_TEST_JVM_ARGS,
                            "name",
                            Path.of(root).relativize(Path.of(rel)).toString().replace('\\', '/'),
                            "action",
                            stepId,
                            "output",
                            outputName(root)));
                }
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
                }
            }
        }
        return new Planned(
                actions, compileIns, testCompileIns, testJvmIns, oneTestJvm, classesAction, problems, errors);
    }

    /** Whether {@code step} feeds the test JVMs (arguments every one starts with). */
    static boolean feedsTestJvm(TaskDecl step) {
        return !step.contributesTestJvmArgs().isEmpty();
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
     * What {@code step} reads, by its declared inputs: the member's files, sibling members' trees,
     * an earlier step's outputs, the compile or runtime classpath. {@code config} is keyed apart.
     */
    private static StepInputs stepInputs(
            Members.Member m,
            Resolutions.Resolved r,
            Members members,
            ActivePlugin a,
            PluginDeclarations decls,
            TaskDecl step,
            String prefix,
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
                                prefix + "java:plugin:" + other,
                                "output",
                                outputName(out)));
                        names.add(out);
                    }
                }
                chained.put(other, names);
            } else if (input.equals("classes")) {
                ins.add(J.obj("role", "classes", "action", prefix + Planner.KIND_COMPILE, "output", "classes"));
            } else if (input.equals("compile-classpath")) {
                for (Object o : compileClasspathInputs) ins.add(withRole(o, "compile-classpath"));
                Planner.addPackages(ins, r.compileMain(), "compile-classpath");
            } else if (input.equals("runtime-classpath")) {
                for (Object o : compileClasspathInputs) ins.add(withRole(o, "runtime-classpath"));
                Planner.addPackages(ins, r.runtime(), "runtime-classpath");
            } else if (input.equals("runtime-entries")) {
                entries(m, members, r.runtime(), false, ins, entries);
            } else if (input.equals("test-runtime-entries")) {
                List<Resolutions.Pkg> own = new ArrayList<>(r.testRuntime());
                own.removeAll(r.testRunner());
                entries(m, members, own, true, ins, entries);
            } else if (input.equals("repositories")) {
                StepRoutes.Routes rs = StepRoutes.of(repos);
                routes.addAll(rs.spec());
                keyed.add("repositories=" + rs.token());
            }
        }
        return new StepInputs(ins, siblingFiles, chained, entries, routes, keyed);
    }

    /**
     * The runtime entries a step or packager reads, in classpath order, added to {@code ins} and
     * {@code entries}: each sibling member's jar ({@code tests}: over the member's test edges too),
     * then each package of {@code pkgs}, each with its coordinate and file name as jk's plugins
     * read them ({@code entry} lines).
     */
    static void entries(
            Members.Member m,
            Members members,
            List<Resolutions.Pkg> pkgs,
            boolean tests,
            List<Object> ins,
            List<Object> entries) {
        int n = entries.size();
        for (Members.Member s : members.closure(m.id(), tests)) {
            String name = "e" + n++;
            ins.add(J.obj("role", ROLE_ENTRY, "name", name, "action", Planner.prefix(s) + "java:jar", "output", "jar"));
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
                    s.version()));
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

    /** The {@code java:plugin-step} action of {@code step}: the plugin forked on the javac pool with its spec. */
    private static Map<String, Object> stepAction(
            Members.Member m,
            JkBuild b,
            ActivePlugin a,
            Code code,
            TaskDecl step,
            String stepId,
            StepInputs in,
            List<String> keyed,
            Map<String, Object> extras,
            String toolchain,
            String javaHome,
            String packCode,
            boolean product)
            throws IOException {
        String id = a.manifest().id();
        List<Object> outs = new ArrayList<>();
        for (String out : step.outputs()) {
            outs.add(J.obj("name", outputName(out), "path", "plugin/" + step.name() + "/" + out, "kind", "dir"));
        }
        // A step's findings (a check's every one) go to a report jkd reads after the run and on a
        // cache hit, as a compile's do, so a warning below the step's threshold is said again.
        outs.add(J.obj("name", DIAGNOSTICS, "path", "plugin/" + step.name() + ".diagnostics.jsonl", "kind", "file"));
        SpecWriter head = new SpecWriter()
                .op(PluginProtocol.OP_RUN_STEP, step.name(), id)
                .configValues(a.config().values())
                .project(PluginBuild.facts(b, b.mainClass()));
        List<Object> headLines = new ArrayList<>(head.lines());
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
                product
                        ? "package"
                        : feedsTestJvm(step)
                                ? "test"
                                : ClassesTransform.runs(step) ? "compile" : check(step) ? "check" : "generate",
                "inputs",
                in.ins(),
                "outputs",
                outs,
                "toolchain",
                toolchain,
                "key",
                Planner.key(
                        packCode,
                        "plugin",
                        id + "@" + code.digest(),
                        "spec",
                        Hashing.sha256Hex(String.join("\n", head.lines()).getBytes(StandardCharsets.UTF_8)),
                        "tools",
                        String.join("\n", keyed)),
                "cost",
                J.obj("childBytes", STEP_CHILD_BYTES),
                "reports",
                J.list(J.obj("output", DIAGNOSTICS, "format", Planner.DIAGNOSTICS_FORMAT)),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                J.obj(
                                        "op",
                                        PluginFork.OP,
                                        "plugin",
                                        id,
                                        // A declared plugin's fork classpath: its verified jar and
                                        // SDK floor in jk's store (jk's own plugins lie beside the pack).
                                        "declared",
                                        code.declared() ? stringPaths(code.classpath()) : null,
                                        "trustKey",
                                        code.declared()
                                                ? ThirdPartyPlugins.trustKey(
                                                        Objects.requireNonNull(a.declaration(), "declaration"))
                                                : null,
                                        "prefix",
                                        prefixOf(a),
                                        "step",
                                        step.name(),
                                        "head",
                                        headLines,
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
                                        in.repositories().isEmpty() ? null : in.repositories()))));
    }

    private static List<Object> stringPaths(List<Path> paths) {
        List<Object> out = new ArrayList<>();
        for (Path p : paths) out.add(p.toString());
        return out;
    }

    /**
     * Why the bridge does not run {@code step} of a declared plugin yet, or null: a step that
     * replaces the compiled classes, feeds the test JVMs or is the packager's product goes through
     * paths that know jk's own plugins only.
     */
    static @Nullable String declaredUnsupported(TaskDecl step, PluginDeclarations decls) {
        if (ClassesTransform.runs(step))
            return "replaces the compiled classes, which a declared plugin may not do in the Java pack yet";
        if (feedsTestJvm(step)) return "feeds the test JVMs, which a declared plugin may not do in the Java pack yet";
        if (product(step, decls))
            return "is read by the packager, which a declared plugin may not be in the Java pack yet";
        return null;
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
        if (!step.contributesTestClasspath().isEmpty()) {
            return "contributes to the test classpath, which the Java pack does not run yet";
        }
        for (String rel : step.contributesTestJvmArgs()) {
            if (outputOf(step, rel) == null) return "contributes " + rel + ", which is in none of its outputs";
        }
        if (step.testOnly() && !feedsTestJvm(step)) {
            return "contributes to the test JVM, which the Java pack does not run yet";
        }
        if (!step.contributesClasses().isEmpty()) return "contributes classes, which the Java pack does not run yet";
        for (String input : step.inputs()) {
            boolean ok = input.equals("config")
                    || (input.equals("classes")
                            && (check(step)
                                    || product(step, decls)
                                    || feedsTestJvm(step)
                                    || ClassesTransform.runs(step)))
                    || input.startsWith("project:")
                    || input.startsWith("sibling:")
                    || input.startsWith("step:")
                    || input.equals("compile-classpath")
                    || input.equals("runtime-classpath")
                    || input.equals("runtime-entries")
                    || input.equals("test-runtime-entries")
                    || input.equals("repositories");
            if (!ok) return "reads " + input + ", which the Java pack does not hand a plugin step yet";
        }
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
     * an existing file by path, anything else as the tree below it. Below the member it is
     * member-relative; below a sibling, workspace-relative.
     */
    static void projectInput(List<Object> ins, Members.Member m, Path base, String rel, String role) {
        String r = rel.replace('\\', '/');
        if (r.equals(".")) r = "";
        String glob;
        if (r.contains("*") || Files.isRegularFile(base.resolve(r))) glob = r;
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

    /** Each dependency sibling's directory under {@code key} of its own table (jk's {@code SiblingFiles}). */
    static List<Path> siblingDirs(Members.Member m, Members members, PluginDescriptor plugin, String key) {
        PluginDescriptor.SchemaKey schemaKey = plugin.schema().get(key);
        @Nullable Object fallback = schemaKey == null ? null : schemaKey.normalizedDefault();
        List<Path> out = new ArrayList<>();
        for (Members.Member s : members.closure(m.id(), false)) {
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

    /**
     * The member's lock as a file jk's tool fetch reads ({@code [[tool]]} rows): the jk workspace's
     * own lock, else the text jkd holds for the member, written once by its digest.
     */
    static Path materializedLock(Resolutions.Resolved r) {
        String text = r.lockText();
        if (text == null || text.isBlank()) text = LockfileWriter.render(r.lock());
        return materializedLock(text);
    }

    /** A lock's text as a file jk's tool fetch reads, written once by its digest. */
    static Path materializedLock(String text) {
        try {
            Path dir = JkDirs.cache()
                    .resolve("pack-java")
                    .resolve("locks")
                    .resolve(Hashing.sha256Hex(text.getBytes(StandardCharsets.UTF_8))
                            .substring(0, 24));
            Path f = dir.resolve(ManifestNames.LOCK);
            if (!Files.isRegularFile(f)) {
                Files.createDirectories(dir);
                Path tmp =
                        dir.resolve("jk-lock.toml.tmp" + ProcessHandle.current().pid());
                Files.writeString(tmp, text, StandardCharsets.UTF_8);
                Files.move(tmp, f, StandardCopyOption.REPLACE_EXISTING);
            }
            return f;
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private static final Map<Path, String> TOOL_DIGESTS = new ConcurrentHashMap<>();

    /** A fetched tool by content: a file's sha256, a directory's (a closure, an unpacked archive) tree. */
    static String toolDigest(Path p) throws IOException {
        String known = TOOL_DIGESTS.get(p);
        if (known != null) return known;
        String d;
        if (Files.isDirectory(p)) {
            Set<String> lines = new TreeSet<>();
            PathUtil.forEachRegularFile(
                    p, (f, attrs) -> lines.add(p.relativize(f).toString().replace('\\', '/') + "=" + attrs.size()));
            // A content-addressed directory (jk's closure and archive caches are named by what they
            // hold): its name and its listing stand for its bytes.
            d = Hashing.sha256Hex((p.getFileName() + "\n" + String.join("\n", lines)).getBytes(StandardCharsets.UTF_8));
        } else {
            d = Hashing.sha256Hex(p);
        }
        TOOL_DIGESTS.put(p, d);
        return d;
    }

    // ---- packaging ---------------------------------------------------------------------------

    /** The module's packager: what the jar action runs instead of jk's plain jar. */
    record Packaging(
            String plugin,
            Map<String, Object> run,
            List<Object> inputs,
            List<Object> outputs,
            String key,
            boolean program,
            boolean scansMain) {
        /** With the POM jk writes beside a jk workspace member's jar, which the packager op writes too. */
        @SuppressWarnings("unchecked")
        Packaging withPom(@Nullable String pom) {
            if (pom == null) return this;
            Map<String, Object> worker = new LinkedHashMap<>((Map<String, Object>) run.get("worker"));
            Map<String, Object> spec = new LinkedHashMap<>((Map<String, Object>) worker.get("spec"));
            spec.put("pom", pom);
            worker.put("spec", spec);
            return new Packaging(plugin, J.obj("worker", worker), inputs, outputs, key, program, scansMain);
        }
    }

    /** The input role of a runtime entry the packager lays into the artifact. */
    static final String ROLE_ENTRY = "entry";

    /**
     * The carried plugin that packages {@code m}'s main artifact (Spring Boot's boot jar), as the
     * jar action's run, inputs and key; null when none does. Its entries are the member's runtime
     * closure in classpath order (each with its coordinate and file name, as jk's packager reads
     * them), its tools the packager lane the lock pins.
     */
    static @Nullable Packaging packager(
            Members.Member m, JkBuild b, Resolutions.Resolved r, String javaHome, Members members, RepoGroup repos)
            throws IOException, InterruptedException {
        bundled();
        var found = ActivePlugins.packager(b, m.dir());
        if (found.isEmpty() || !carries(found.get().manifest().id())) return null;
        ActivePlugin a = found.get();
        String id = a.manifest().id();
        PluginDeclarations decls = describe(a, b);
        if (decls.packager() == null) return null;
        List<Object> ins = new ArrayList<>();
        List<Object> entries = new ArrayList<>();
        entries(m, members, r.runtime(), false, ins, entries);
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
        Path lf = materializedLock(r);
        for (Map.Entry<String, Path> t : PluginBuild.fetchPackagerDependencies(
                        b, m.dir(), JkStores.storeCas(), lf, repos)
                .entrySet()) {
            extras.put(t.getKey(), t.getValue().toString());
            keyed.add("tool:" + t.getKey() + "=" + toolDigest(t.getValue()));
        }
        SpecWriter head = new SpecWriter()
                .op(PluginProtocol.OP_PACKAGE, null, id)
                .configValues(a.config().values())
                .project(PluginBuild.facts(b, b.mainClass()));
        // No declared main: the worker finds the one compiled main, as jk's PlannerPlugin.resolvedMain
        // does, when the packager's shape asks for a scan (Spring Boot's Start-Class).
        var scanShape = a.manifest().packaging();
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
                                // A packager that writes its own runner (Quarkus's quarkus-run.jar
                                // starts its generated entry point) takes a main only if there is one.
                                "mainOptional",
                                scanShape != null
                                                && scanShape.appJar() != null
                                                && !scanShape.appJar().isBlank()
                                        ? true
                                        : null,
                                "scanMain",
                                scanMain)));
        var shape = a.manifest().packaging();
        boolean program = shape != null && "jar".equals(shape.execMode()) && shape.selfContained();
        // What a packager lays beside the jar (Quarkus's fast-jar: the application tree, and the
        // lib/, app/ and quarkus/ its run jar's Class-Path names), declared so a cache hit restores
        // a runnable layout, not a lone jar.
        List<Object> outs = new ArrayList<>();
        for (String dir : besideJar(a)) outs.add(J.obj("name", outputName(dir), "path", dir, "kind", "dir"));
        return new Packaging(id, run, ins, outs, key, program, scanMain);
    }

    /**
     * The directories {@code a}'s packager writes beside the jar: Quarkus's fast-jar lays its
     * application tree ({@code [packaging] app-dir}) and the run jar's siblings there; an uber-jar
     * ({@code package = "uber-jar"}), nothing.
     */
    private static @Nullable List<Object> besideJarNames(ActivePlugin a) {
        List<Object> out = new ArrayList<>();
        for (String dir : besideJar(a)) out.add(outputName(dir));
        return out.isEmpty() ? null : out;
    }

    static List<String> besideJar(ActivePlugin a) {
        var shape = a.manifest().packaging();
        if (shape == null || shape.appDir() == null || shape.appDir().isBlank()) return List.of();
        Object pkg = a.config().values().get("package");
        if (pkg instanceof String p
                && p.toLowerCase(Locale.ROOT).replace("-", "").startsWith("uber")) {
            return List.of();
        }
        if (pkg instanceof String p && p.toLowerCase(Locale.ROOT).startsWith("fat")) return List.of();
        return List.of("lib", "app", "quarkus", shape.appDir());
    }
}
