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
import java.util.Map;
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
 * What is not carried yet is said by {@link Unsupported}: a step that reads the compiled classes
 * or runs after the compile, a packager, test-time contributions, plugin commands.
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
            "lint");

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
        String id = active.manifest().id();
        ProjectFacts facts = PluginBuild.facts(b, b.mainClass());
        String key = Hashing.sha256Hex(
                        (codeDigest(id) + '|' + PluginBuild.configToken(active.config()) + '|' + facts.token())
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
                PluginFork.Result r =
                        PluginFork.run(id, prefixOf(active), spec, System.getProperty("java.home"), null, null);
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
            List<String> problems,
            List<String> errors) {
        static final Planned NONE = new Planned(List.of(), List.of(), List.of(), List.of(), List.of());
    }

    /** The input roles the compile reads a plugin step's contributions under. */
    static final String ROLE_GENERATED_SOURCES = "generated-sources";

    static final String ROLE_GENERATED_RESOURCES = "generated-resources";

    /** Whether {@code b} at {@code dir} has an active plugin table this bridge carries. */
    static boolean anyActive(JkBuild b, Path dir) {
        bundled();
        for (ActivePlugin a : ActivePlugins.of(b, dir)) {
            if (carries(a.manifest().id())) return true;
        }
        return false;
    }

    /**
     * The plugin steps of {@code m}: one {@code java:plugin-step} action per source-generating
     * step its active plugins declare, in declaration order; a step only the test compile reads
     * (test protos) only when {@code tests} are planned, and a check after the compile only when
     * {@code checks} are.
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
            boolean checks)
            throws IOException, InterruptedException {
        bundled();
        List<ActivePlugin> active = ActivePlugins.of(b, m.dir());
        if (active.isEmpty()) return Planned.NONE;
        String prefix = Planner.prefix(m);
        List<Object> actions = new ArrayList<>();
        List<Object> compileIns = new ArrayList<>();
        List<Object> testCompileIns = new ArrayList<>();
        List<String> problems = new ArrayList<>();
        List<String> errors = new ArrayList<>();
        Map<String, Path> lockFile = new LinkedHashMap<>();
        PluginBuild.StepTools tools = new PluginBuild.StepTools();
        for (ActivePlugin a : active) {
            String id = a.manifest().id();
            if (!carries(id)) continue;
            PluginDeclarations decls = describe(a, b);
            for (TaskDecl step : decls.steps()) {
                String unsupported = unsupported(step);
                if (unsupported != null) {
                    problems.add("[" + a.manifest().table() + "] step " + step.name() + " " + unsupported);
                    continue;
                }
                if (!tests && testsOnly(step)) continue;
                // A check reads the compiled classes: planned where the verb builds the jar, not
                // for jk compile or jk run, so its tools are fetched only then.
                if (check(step) && !checks) continue;
                String stepId = prefix + "java:plugin:" + step.name();
                StepInputs in = stepInputs(m, r, members, a, decls, step, prefix, compileClasspathInputs);
                List<String> keyed = new ArrayList<>();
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
                } catch (IOException | RuntimeException e) {
                    errors.add("[" + a.manifest().table() + "] step " + step.name() + ": " + e.getMessage());
                    continue;
                }
                actions.add(stepAction(m, b, a, step, stepId, in, keyed, extras, toolchain, javaHome, packCode));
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
        return new Planned(actions, compileIns, testCompileIns, problems, errors);
    }

    /** Whether only the test compile reads what {@code step} writes. */
    private static boolean testsOnly(TaskDecl step) {
        return !step.contributesTestSources().isEmpty()
                && step.contributesSources().isEmpty()
                && step.contributesResources().isEmpty();
    }

    /** A step's inputs as jkd reads them, with what the worker needs of the sibling and chained ones. */
    private record StepInputs(List<Object> ins, Map<String, Object> siblingFiles, Map<String, Object> chained) {}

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
            List<Object> compileClasspathInputs)
            throws IOException {
        List<Object> ins = new ArrayList<>();
        Map<String, Object> siblingFiles = new LinkedHashMap<>();
        Map<String, Object> chained = new LinkedHashMap<>();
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
            }
        }
        return new StepInputs(ins, siblingFiles, chained);
    }

    /** The {@code java:plugin-step} action of {@code step}: the plugin forked on the javac pool with its spec. */
    private static Map<String, Object> stepAction(
            Members.Member m,
            JkBuild b,
            ActivePlugin a,
            TaskDecl step,
            String stepId,
            StepInputs in,
            List<String> keyed,
            Map<String, Object> extras,
            String toolchain,
            String javaHome,
            String packCode)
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
                check(step) ? "check" : "generate",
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
                        id + "@" + codeDigest(id),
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
                                        in.siblingFiles()))));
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
                && step.contributesResources().isEmpty();
    }

    /** Why the bridge does not run {@code step} yet, or null when it does. */
    static @Nullable String unsupported(TaskDecl step) {
        if (step.transforms()) return "replaces the compiled classes, which the Java pack does not run yet";
        if (!step.contributesTestClasspath().isEmpty()
                || !step.contributesTestJvmArgs().isEmpty()
                || step.testOnly()) {
            return "contributes to the test classpath or JVM, which the Java pack does not run yet";
        }
        if (!step.contributesClasses().isEmpty()) return "contributes classes, which the Java pack does not run yet";
        for (String input : step.inputs()) {
            boolean ok = input.equals("config")
                    || (input.equals("classes") && check(step))
                    || input.startsWith("project:")
                    || input.startsWith("sibling:")
                    || input.startsWith("step:")
                    || input.equals("compile-classpath")
                    || input.equals("runtime-classpath");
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
            return new Packaging(plugin, J.obj("worker", worker), inputs, key, program, scansMain);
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
        int n = 0;
        for (Members.Member s : members.closure(m.id(), false)) {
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
        for (Resolutions.Pkg k : r.runtime()) {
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
                                "scanMain",
                                scanMain)));
        var shape = a.manifest().packaging();
        boolean program = shape != null && "jar".equals(shape.execMode()) && shape.selfContained();
        return new Packaging(id, run, ins, key, program, scanMain);
    }
}
