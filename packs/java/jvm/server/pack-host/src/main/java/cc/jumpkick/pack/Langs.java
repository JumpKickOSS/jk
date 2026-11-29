// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathProcessors;
import cc.jumpkick.compile.GroovycRequest;
import cc.jumpkick.compile.GroovycSpec;
import cc.jumpkick.compile.KotlincInputs;
import cc.jumpkick.compile.KotlincRequest;
import cc.jumpkick.compile.KotlincSpec;
import cc.jumpkick.compile.KspProcessors;
import cc.jumpkick.diagnostic.CompilerLocus;
import cc.jumpkick.groovy.GroovyResolver;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.runtime.PlannerKsp;
import cc.jumpkick.runtime.ScalaCompile;
import cc.jumpkick.runtime.base.CompileSupport;
import cc.jumpkick.runtime.base.CompileToolchain;
import cc.jumpkick.runtime.base.GroovyToolResolver;
import cc.jumpkick.runtime.base.KotlinBtaResolver;
import cc.jumpkick.runtime.base.KspResolver;
import cc.jumpkick.task.JavaSourceApi;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.MalformedURLException;
import java.net.URI;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import org.jspecify.annotations.Nullable;

/**
 * The JVM languages beside Java, compiled as jk's engine compiles them and with jk's own compilers:
 *
 * <ul>
 *   <li><b>Kotlin</b>: jk's {@code jk-kotlin-compiler} plugin (the Kotlin Build Tools API, in
 *       process, incremental in the action's state directory with classpath ABI snapshots) compiles
 *       the {@code .kt} sources first, reading the Java sources' declarations
 *       ({@code -Xjava-source-roots}); javac then compiles the Java sources against its classes.
 *   <li><b>Groovy</b>: jk's {@code jk-groovy-compiler} plugin compiles the {@code .groovy} sources
 *       first, in joint mode beside the Java sources (it sweeps them for resolution only); javac
 *       then compiles the Java against its classes. A full compile, as jk's (Groovy has no
 *       incremental state).
 *   <li><b>Scala</b>: jk's Zinc compiler with a real Scala 3 compiler and the sbt bridge compiles
 *       the Java and Scala sources in one incremental session ({@code ZincJavaCompiler
 *       .compileResidentMixed}), in place of the javac compile.
 * </ul>
 *
 * Every compile of these runs on the {@link #POOL} worker pool: a JVM of its own, which serves one
 * compile at a time (jkd starts one per compile running at once, leases it and idles it out), as
 * jk's engine kept a warm worker per compiler. The compilers' closures (resolved here, by version,
 * through the member's repositories) load into a class loader of their own in that JVM, kept for the
 * next compile on the same closure; a compiler's class loaders, threads and static state never
 * reach the javac worker that compiles every Java member.
 *
 * The classes a Kotlin or Groovy compile writes are an input of the member's javac compile
 * ({@link #ROLE_CLASSES}): on its classpath, and copied into its classes output, so siblings, the
 * tests and the jar read one tree as before.
 */
final class Langs {

    private Langs() {}

    /** The worker pool the Kotlin, Groovy and Scala compiles run on. */
    static final String POOL = "langs";

    static final String OP_KOTLINC = "kotlinc";
    static final String OP_GROOVYC = "groovyc";

    /** The role of a Kotlin or Groovy compile's classes in the member's javac compile. */
    static final String ROLE_CLASSES = "lang-classes";

    /** The role of the Java sources a Kotlin or Groovy compile reads for their declarations. */
    static final String ROLE_JAVA_SOURCE = "java-source";

    /** The languages a compile's source roots hold besides Java. */
    record Mix(boolean kotlin, boolean groovy, boolean scala) {
        boolean any() {
            return kotlin || groovy || scala;
        }
    }

    /** The member-relative source roots of the main ({@code test} false) or test compile. */
    static List<String> roots(Members.Member m, boolean test) {
        if (m.simpleLayout()) return List.of(test ? "test/src" : "src");
        String base = test ? "src/test/" : "src/main/";
        return List.of(base + "java", base + "kotlin", base + "groovy", base + "scala");
    }

    /** What the main or test source roots of {@code m} hold besides Java: one walk of each root. */
    static Mix mix(Members.Member m, boolean test) {
        boolean[] seen = new boolean[3];
        for (String r : roots(m, test)) {
            Path root = m.dir().resolve(r);
            if (!Files.isDirectory(root)) continue;
            try {
                PathUtil.forEachRegularFile(root, (f, attrs) -> {
                    String n = f.getFileName().toString();
                    if (n.endsWith(".kt")) seen[0] = true;
                    else if (n.endsWith(".groovy")) seen[1] = true;
                    else if (n.endsWith(".scala")) seen[2] = true;
                });
            } catch (IOException e) {
                // an unreadable tree holds nothing this compile can name
            }
        }
        return new Mix(seen[0], seen[1], seen[2]);
    }

    /** Source globs of {@code ext} under the compile's roots. */
    static List<Object> globs(Members.Member m, boolean test, String role, String ext) {
        List<Object> out = new ArrayList<>();
        for (String r : roots(m, test)) out.add(J.obj("role", role, "glob", r + "/**/*" + ext));
        return out;
    }

    /** Whether this pack carries the compiler of {@code language} ({@code kotlin}, {@code groovy}, {@code scala}). */
    static boolean compiles(String language) {
        return switch (language) {
            case "kotlin" -> pluginJar("jk-kotlin-compiler") != null;
            case "groovy" -> pluginJar("jk-groovy-compiler") != null;
            case "scala" -> true; // jk's Zinc compiler, on the pack's classpath
            default -> false;
        };
    }

    /** One Kotlin compiler plugin a compile runs: its id, its jar, its options. */
    record KotlinPlugin(String id, Path jar, List<String> options) {}

    /**
     * The Kotlin compiler plugins {@code m} compiles with, as jk's {@code PlannerLang} finds them:
     * the carried build plugins' contributions (Spring's all-open, no-arg) and its own {@code
     * [[kotlin-plugins]]}, a plugin without a version taking the compiler's. Each jar is fetched
     * through the member's repositories; where the lock has a {@code [[plugin]]} row for it the jar
     * must have that row's digest. The jar's digest keys the compile.
     */
    static List<KotlinPlugin> kotlinPlugins(Members.Member m, Resolutions.Resolved r, String version, RepoGroup repos)
            throws IOException, InterruptedException {
        JkBuild b = m.build();
        List<KotlinPlugin> out = new ArrayList<>();
        for (PluginContributions.KotlinPluginUse use :
                PluginContributions.kotlinPlugins(b, m.dir(), version, r.lock().classpathModules())) {
            out.add(new KotlinPlugin(
                    use.id(), fetch(r, repos, use.group(), use.artifact(), use.version()), use.options()));
        }
        for (var decl : b.build().kotlinPlugins()) {
            String[] parts = decl.coordinate().split(":");
            String v = parts.length == 3 ? parts[2] : version;
            out.add(new KotlinPlugin(decl.id(), fetch(r, repos, parts[0], parts[1], v), decl.options()));
        }
        return out;
    }

    private static Path fetch(Resolutions.Resolved r, RepoGroup repos, String group, String artifact, String version)
            throws IOException, InterruptedException {
        Coordinate c = Coordinate.of(group, artifact, version);
        String pinned = null;
        for (Lockfile.PluginEntry row : r.lock().plugins()) {
            if (row.coordinate().equals(c.module()) && row.version().equals(version)) pinned = row.sha256Hex();
        }
        var hit = pinned == null ? repos.tryFetchArtifact(c) : repos.tryFetchArtifact(c, pinned);
        if (hit.isEmpty()) {
            throw new IOException("cannot fetch the Kotlin compiler plugin " + group + ":" + artifact + ":" + version
                    + (pinned == null ? "" : " with the digest jk-lock.toml pins") + " from any repository");
        }
        return hit.get().fetched().cachePath();
    }

    // ---- planning ---------------------------------------------------------------------------

    /** The compiler closures by language and version, resolved once per host. */
    private static final Map<String, Tool> TOOLS = new ConcurrentHashMap<>();

    /** A compiler's closure (the worker loads it), the jars its users compile against, and their digest. */
    record Tool(String version, List<Path> closure, List<Path> library, Map<String, Path> named, String digest) {}

    static String kotlinVersion(Members.Member m, Resolutions.Resolved r) {
        String v = CompileToolchain.kotlinVersionFor(r.lock(), m.build());
        return KotlinResolver.floored(v == null || v.isBlank() ? KotlinResolver.DEFAULT_VERSION : v);
    }

    static String groovyVersion(Members.Member m, Resolutions.Resolved r) {
        String v = CompileToolchain.groovyVersionFor(r.lock(), m.build());
        return v == null || v.isBlank() ? GroovyResolver.DEFAULT_VERSION : v;
    }

    static Tool kotlin(String version, RepoGroup repos) throws IOException, InterruptedException {
        Tool t = TOOLS.get("kotlin@" + version);
        if (t != null) return t;
        List<Path> closure = KotlinBtaResolver.resolveClasspath(repos, JkStores.storeCas(), version);
        Path stdlib = KotlinBtaResolver.resolveStdlib(repos, JkStores.storeCas(), version);
        t = tool(version, closure, List.of(stdlib), Map.of());
        TOOLS.put("kotlin@" + version, t);
        return t;
    }

    static Tool groovy(String version, RepoGroup repos) throws IOException, InterruptedException {
        Tool t = TOOLS.get("groovy@" + version);
        if (t != null) return t;
        List<Path> closure = GroovyToolResolver.resolveClasspath(repos, JkStores.storeCas(), version);
        Path jar = GroovyToolResolver.resolveGroovyJar(repos, JkStores.storeCas(), version);
        t = tool(version, closure, List.of(jar), Map.of());
        TOOLS.put("groovy@" + version, t);
        return t;
    }

    static Tool scala(Members.Member m, Resolutions.Resolved r, RepoGroup repos) throws IOException {
        String version = ScalaCompile.version(m.build(), r.lock());
        Tool t = TOOLS.get("scala@" + version);
        if (t != null) return t;
        // The member's repositories as the pack routes them (through jkd's fetch, its offline
        // setting and logins), not jk's own: those asked the network directly.
        ScalaCompile.Setup s = ScalaCompile.prepare(m.build(), r.lock(), JkStores.storeCas(), repos);
        Map<String, Path> named = new LinkedHashMap<>();
        named.put("bridge", s.bridgeJar());
        named.put("compiler", s.compilerJar());
        t = tool(s.version(), s.compilerClasspath(), s.libraryJars(), named);
        TOOLS.put("scala@" + version, t);
        return t;
    }

    /** A tool keyed by the content of every jar it loads or adds to a compile. */
    private static Tool tool(String version, List<Path> closure, List<Path> library, Map<String, Path> named)
            throws IOException {
        StringBuilder sb = new StringBuilder(version);
        for (List<Path> part : List.of(closure, library)) {
            sb.append('\n');
            for (Path p : part)
                sb.append(p.getFileName())
                        .append(' ')
                        .append(Hashing.sha256Hex(p))
                        .append('\n');
        }
        return new Tool(
                version,
                List.copyOf(closure),
                List.copyOf(library),
                Map.copyOf(named),
                Hashing.sha256Hex(sb.toString()));
    }

    private static List<Object> paths(List<Path> ps) {
        List<Object> out = new ArrayList<>();
        for (Path p : ps) out.add(p.toString());
        return out;
    }

    /** The classpath inputs of a javac compile, which the Kotlin or Groovy compile ahead of it reads too. */
    static List<Object> classpathOf(List<Object> javacInputs) {
        return inputsOf(javacInputs, "classpath");
    }

    private static List<Object> inputsOf(List<Object> javacInputs, String role) {
        List<Object> out = new ArrayList<>();
        for (Object o : javacInputs) {
            if (o instanceof Map<?, ?> in && role.equals(in.get("role"))) out.add(in);
        }
        return out;
    }

    /**
     * The Kotlin or Groovy compile ahead of a javac compile ({@code id}), or null when the roots hold
     * neither language. {@code friend} is the main compile a test compile is the friend of (Kotlin's
     * {@code internal}), null for the main compile.
     */
    static @Nullable Map<String, Object> ahead(
            Members.Member m,
            Resolutions.Resolved r,
            RepoGroup repos,
            Mix mix,
            boolean test,
            String id,
            String code,
            String toolchain,
            Planner.Jdk jdk,
            int release,
            List<Object> javacInputs,
            @Nullable String friend)
            throws IOException, InterruptedException {
        if (!mix.kotlin() && !mix.groovy()) return null;
        String lang = mix.kotlin() ? "kotlin" : "groovy";
        String ext = mix.kotlin() ? ".kt" : ".groovy";
        Tool tool = mix.kotlin() ? kotlin(kotlinVersion(m, r), repos) : groovy(groovyVersion(m, r), repos);
        int host = Planner.feature(Path.of(jdk.home()));
        int target = mix.kotlin()
                ? CompileSupport.kotlinJvmTarget(release, host)
                : CompileSupport.effectiveRelease(release, host);
        List<Object> ins = new ArrayList<>(globs(m, test, "source", ext));
        ins.addAll(globs(m, test, ROLE_JAVA_SOURCE, ".java"));
        ins.addAll(classpathOf(javacInputs));
        // Groovy's joint sweep runs javac over the Java sources: with the processors jk's javac
        // compile runs, or references to what they generate fail resolution (jk's groovyRequest).
        if (mix.groovy() && !mix.kotlin()) ins.addAll(inputsOf(javacInputs, "processorpath"));
        if (friend != null) ins.add(J.obj("role", "friend", "action", friend, "output", "classes"));
        List<Object> javaRoots = new ArrayList<>();
        for (String root : roots(m, test)) {
            if (Files.isDirectory(m.dir().resolve(root)))
                javaRoots.add(m.dir().resolve(root).toString());
        }
        List<String> args = new ArrayList<>();
        if (mix.kotlin()) {
            // The in-process compiler has no Kotlin home to supply the stdlib: it rides the classpath.
            args.add("-no-stdlib");
            for (String a :
                    PluginContributions.kotlinArgs(m.build(), m.dir(), r.lock().classpathModules())) {
                if (!args.contains(a)) args.add(a);
            }
        } else {
            for (String a :
                    PluginContributions.groovyArgs(m.build(), m.dir(), r.lock().classpathModules())) {
                if (!args.contains(a)) args.add(a);
            }
        }
        String moduleName = m.name();
        List<Object> plugins = new ArrayList<>();
        StringBuilder pluginKey = new StringBuilder();
        if (mix.kotlin()) {
            for (KotlinPlugin p : kotlinPlugins(m, r, tool.version(), repos)) {
                plugins.add(
                        J.obj("id", p.id(), "jar", p.jar().toString(), "options", new ArrayList<Object>(p.options())));
                pluginKey
                        .append(p.id())
                        .append(' ')
                        .append(Hashing.sha256Hex(p.jar()))
                        .append(' ')
                        .append(String.join(",", p.options()))
                        .append('\n');
            }
        }
        return J.obj(
                "id",
                id,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                (test ? "compile-test-" : "compile-") + lang,
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", "classes", "path", (test ? "test-" : "") + lang + "-classes", "kind", "dir"),
                        J.obj(
                                "name",
                                "diagnostics",
                                "path",
                                (test ? "compile-test-" : "compile-") + lang + "-diagnostics.jsonl",
                                "kind",
                                "file")),
                "toolchain",
                toolchain,
                "key",
                Planner.key(
                        code,
                        lang,
                        tool.digest(),
                        "target",
                        Integer.toString(target),
                        "module",
                        moduleName,
                        "jdk",
                        mix.kotlin() ? jdk.toolchain() : null,
                        "args",
                        MiniJson.write(args),
                        "plugins",
                        pluginKey.isEmpty() ? null : Hashing.sha256Hex(pluginKey.toString()),
                        "javaRoots",
                        MiniJson.write(javaRoots)),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                POOL,
                                "spec",
                                J.obj(
                                        "op",
                                        mix.kotlin() ? OP_KOTLINC : OP_GROOVYC,
                                        "version",
                                        tool.version(),
                                        "closure",
                                        paths(tool.closure()),
                                        "library",
                                        paths(tool.library()),
                                        "jvmTarget",
                                        target,
                                        "javaHome",
                                        jdk.home(),
                                        "discoverProcessors",
                                        mix.groovy() && !mix.kotlin() && !r.declaredProcessors(),
                                        "moduleName",
                                        moduleName,
                                        "args",
                                        new ArrayList<Object>(args),
                                        "plugins",
                                        plugins,
                                        "javaRoots",
                                        javaRoots))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", Planner.DIAGNOSTICS_FORMAT)),
                // Kotlin's incremental state, and Groovy's scratch, between runs.
                "state",
                true);
    }

    static final String OP_KSP = "ksp";

    /** The roles of a KSP round's outputs in the Kotlin compile after it: sources it compiles, Java it reads. */
    static final String ROLE_KSP_KOTLIN = "ksp-kotlin";

    static final String ROLE_KSP_JAVA = "ksp-java";

    /**
     * The KSP round ahead of a Kotlin compile ({@code id}), as jk's engine runs it ({@code KspArm},
     * {@code PlannerKsp}): KSP2's {@code KSPJvmMain} forked on this JVM's runtime with the member's
     * processor path, over its Kotlin and Java sources and its compile classpath. What the
     * processors write joins the compiles after it: generated Kotlin the Kotlin compile, generated
     * Java the javac compile, classes (Micronaut writes its bean definitions as classes) and
     * resources the member's classes. A processor path with no KSP provider runs nothing: javac's
     * processors see the Java sources only, as in jk (kapt is not run, and the round says so).
     */
    static Map<String, Object> ksp(
            Members.Member m,
            Resolutions.Resolved r,
            RepoGroup repos,
            boolean test,
            String id,
            String code,
            String toolchain,
            Planner.Jdk jdk,
            int release,
            List<Object> javacInputs)
            throws IOException, InterruptedException {
        String kotlinVersion = kotlinVersion(m, r);
        Tool kotlin = kotlin(kotlinVersion, repos);
        String kspVersion = KspResolver.versionFor(m.build());
        Tool tool = TOOLS.get("ksp@" + kspVersion);
        if (tool == null) {
            tool = tool(
                    kspVersion,
                    KspResolver.resolveClasspath(repos, JkStores.storeCas(), kspVersion),
                    List.of(),
                    Map.of());
            TOOLS.put("ksp@" + kspVersion, tool);
        }
        int target = CompileSupport.kotlinJvmTarget(release, Planner.feature(Path.of(jdk.home())));
        List<Object> ins = new ArrayList<>(globs(m, test, "source", ".kt"));
        ins.addAll(globs(m, test, "source", ".java"));
        ins.addAll(classpathOf(javacInputs));
        ins.addAll(inputsOf(javacInputs, "processorpath"));
        String base = test ? "ksp-test/" : "ksp/";
        List<Object> roots = new ArrayList<>();
        for (String root : roots(m, test)) roots.add(root);
        return J.obj(
                "id",
                id,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                test ? "ksp-test" : "ksp",
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", "kotlin", "path", base + "kotlin", "kind", "dir"),
                        J.obj("name", "java", "path", base + "java", "kind", "dir"),
                        J.obj("name", "classes", "path", base + "classes", "kind", "dir"),
                        J.obj("name", "resources", "path", base + "resources", "kind", "dir")),
                "toolchain",
                toolchain,
                "key",
                Planner.key(
                        code,
                        "ksp",
                        tool.digest(),
                        "kotlin",
                        kotlin.digest(),
                        "target",
                        Integer.toString(target),
                        "module",
                        m.name(),
                        "jdk",
                        jdk.toolchain()),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                POOL,
                                "spec",
                                J.obj(
                                        "op",
                                        OP_KSP,
                                        "version",
                                        kspVersion,
                                        "kotlinVersion",
                                        kotlinVersion,
                                        "closure",
                                        paths(tool.closure()),
                                        "library",
                                        paths(kotlin.library()),
                                        "jvmTarget",
                                        target,
                                        "javaHome",
                                        jdk.home(),
                                        "moduleName",
                                        m.name(),
                                        "roots",
                                        roots))));
    }

    /** The KSP round (op {@link #OP_KSP}) on this worker. */
    static PackWorkerMain.Outcome kspRound(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path kotlinOut = x.output("kotlin");
        Path javaOut = x.output("java");
        Path classesOut = x.output("classes");
        Path resourcesOut = x.output("resources");
        List<Path> processorPath = x.inputs("processorpath");
        KspProcessors.Split split = KspProcessors.split(processorPath);
        Path work = Files.createTempDirectory("jk-ksp-");
        try {
            for (Path d : List.of(kotlinOut, javaOut, classesOut, resourcesOut)) {
                PathUtil.deleteRecursively(d);
                Files.createDirectories(d);
            }
            boolean kotlinSources = false;
            for (Path p : x.inputs("source")) kotlinSources |= p.toString().endsWith(".kt");
            if (split.ksp().isEmpty() || !kotlinSources) {
                if (kotlinSources && !split.javac().isEmpty()) {
                    x.event(
                            "diagnostic",
                            J.obj(
                                    "diagnostic",
                                    J.obj(
                                            "severity",
                                            "warning",
                                            "code",
                                            "java:unsupported",
                                            "message",
                                            "the annotation processors are not KSP processors: they run on the Java"
                                                    + " sources only (kapt is not built), so what they would generate"
                                                    + " from Kotlin code is missing")));
                }
                x.event("label", J.obj("text", "KSP: no KSP processor"));
                return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
            }
            List<Path> ktRoots = new ArrayList<>();
            for (String root : J.strs(spec, "roots")) {
                Path d = x.cwd().resolve(root);
                if (Files.isDirectory(d)) ktRoots.add(d);
            }
            List<Path> libs = new ArrayList<>(x.inputs("classpath"));
            libs.removeIf(p -> !Files.exists(p));
            libs.addAll(pathsOf(spec, "library"));
            Path javaHome = Path.of(J.str(spec, "javaHome", System.getProperty("java.home")));
            List<String> cmd = PlannerKsp.command(
                    JdkFingerprint.java(Path.of(System.getProperty("java.home"))),
                    pathsOf(spec, "closure"),
                    J.str(spec, "moduleName", "main"),
                    ktRoots,
                    x.cwd(),
                    work,
                    J.str(spec, "kotlinVersion", ""),
                    String.valueOf((int) J.num(spec, "jvmTarget", 21)),
                    javaHome,
                    libs,
                    List.of(),
                    processorPath);
            // KSP's JVM takes this worker's user.home (Rpc.homeFromEnvironment), not the account's.
            cmd = new ArrayList<>(cmd);
            cmd.add(1, "-Duser.home=" + System.getProperty("user.home"));
            x.event(
                    "label",
                    J.obj(
                            "text",
                            "KSP " + J.str(spec, "version", "") + ": "
                                    + split.ksp().size() + " processor jar"
                                    + (split.ksp().size() == 1 ? "" : "s")));
            ProcessBuilder pb =
                    new ProcessBuilder(cmd).directory(x.cwd().toFile()).redirectErrorStream(true);
            Process proc = ChildEnv.start(pb);
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            Future<?> drain = JkThreads.platform().submit(() -> {
                try (var in = proc.getInputStream()) {
                    in.transferTo(bytes);
                } catch (IOException ignored) {
                    // closed with the process
                }
            });
            boolean done = proc.waitFor(15, TimeUnit.MINUTES);
            if (!done) proc.destroyForcibly();
            try {
                drain.get(5, TimeUnit.SECONDS);
            } catch (ExecutionException | TimeoutException ignored) {
                // the output read so far is what there is
            }
            String output = bytes.toString(StandardCharsets.UTF_8);
            for (String[] d : PlannerKsp.diagnostics(output)) {
                x.event(
                        "diagnostic",
                        J.obj(
                                "diagnostic",
                                J.obj(
                                        "severity",
                                        "warn".equals(d[0]) ? "warning" : "info",
                                        "code",
                                        "java:ksp",
                                        "message",
                                        d[1])));
            }
            if (!done || proc.exitValue() != 0) {
                x.event(
                        "diagnostic",
                        J.obj(
                                "diagnostic",
                                J.obj(
                                        "severity",
                                        "error",
                                        "code",
                                        "java:ksp",
                                        "message",
                                        (done ? "KSP exited " + proc.exitValue() : "KSP timed out after 15 minutes")
                                                + (output.isBlank() ? "" : ":\n" + tailOf(output, 60)))));
                return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
            }
            for (String[] sub : new String[][] {
                {"kotlin", kotlinOut.toString()},
                {"java", javaOut.toString()},
                {"classes", classesOut.toString()},
                {"resources", resourcesOut.toString()}
            }) {
                Path from = work.resolve(sub[0]);
                if (Files.isDirectory(from)) PathUtil.copyTree(from, Path.of(sub[1]));
            }
            return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
        } finally {
            PathUtil.deleteRecursively(work);
        }
    }

    private static String tailOf(String s, int lines) {
        String[] all = s.strip().split("\n");
        return String.join("\n", Arrays.asList(all).subList(Math.max(0, all.length - lines), all.length));
    }

    /**
     * Turns a member's javac compile into a joint Java and Scala compile on {@link #POOL}: the
     * Scala sources join the compile's sources, the Scala compiler closure and library its spec, and
     * the graph facts (a javac listener) are not collected for it.
     */
    static void scalaCompile(Map<String, Object> compile, Members.Member m, boolean test, Tool scala) {
        @SuppressWarnings("unchecked")
        List<Object> ins = (List<Object>) compile.get("inputs");
        ins.addAll(globs(m, test, "source", ".scala"));
        @SuppressWarnings("unchecked")
        List<Object> outs = (List<Object>) compile.get("outputs");
        outs.removeIf(o -> o instanceof Map<?, ?> d && "graph".equals(d.get("name")));
        @SuppressWarnings("unchecked")
        List<Object> reports = (List<Object>) compile.get("reports");
        reports.removeIf(o -> o instanceof Map<?, ?> d && "graph".equals(d.get("output")));
        Map<String, Object> worker = J.map(J.map(compile, "run"), "worker");
        worker.put("pool", POOL);
        J.map(worker, "spec")
                .put(
                        "scala",
                        J.obj(
                                "version", scala.version(),
                                "closure", paths(scala.closure()),
                                "library", paths(scala.library()),
                                "bridge", String.valueOf(scala.named().get("bridge")),
                                "compiler", String.valueOf(scala.named().get("compiler"))));
        @SuppressWarnings("unchecked")
        Map<String, Object> key = (Map<String, Object>) compile.get("key");
        @SuppressWarnings("unchecked")
        List<Object> material = (List<Object>) key.get("material");
        material.add(J.obj("name", "scala", "value", scala.digest()));
    }

    // ---- the worker -------------------------------------------------------------------------

    /**
     * The jar of a compiler plugin jk ships, laid down beside the pack as the bridge's plugins are
     * ({@code plugins/jk-kotlin-compiler/}, {@code plugins/jk-groovy-compiler/}: {@code assemble.sh}), or
     * null without it. Never on the pack's own classpath: jk's plugin launcher finds the one plugin
     * of a JVM by its service file, and a compiler plugin there would be a second it cannot load.
     */
    static @Nullable Path pluginJar(String artifact) {
        Path root = Plugins.root();
        if (root == null) return null;
        // PluginBundles names a bundle by its plugin id, else (a compiler plugin has no table) its artifact.
        Path dir = root.resolve(artifact);
        if (!Files.isDirectory(dir)) return null;
        try {
            for (Path p : PathUtil.childFiles(dir)) {
                String n = p.getFileName().toString();
                if (n.startsWith(artifact + "-") && n.endsWith(".jar") && !n.endsWith("-sources.jar")) return p;
            }
        } catch (IOException e) {
            return null;
        }
        return null;
    }

    /**
     * The class loaders of the compiler closures this worker has loaded, by closure: the plugin's
     * own classes and the compiler's load child-first, so neither meets the pack's copies of the
     * libraries a compiler bundles; jk's plugin protocol and host classes come from the pack. Two
     * at most (a Kotlin and a Groovy), the least recently used closed past that.
     */
    private static final Map<List<Path>, URLClassLoader> LOADERS = new LinkedHashMap<>(4, 0.75f, true);

    /** Whether this worker holds a compiler's class loader (Kotlin's or Groovy's) for a next compile. */
    static synchronized boolean holdsCompilers() {
        return !LOADERS.isEmpty();
    }

    private static synchronized Plugin plugin(String artifact, String className, List<Path> closure)
            throws IOException, ReflectiveOperationException {
        Path jar = pluginJar(artifact);
        if (jar == null) throw new IOException("the pack has no " + artifact + " jar");
        List<Path> cp = new ArrayList<>();
        cp.add(jar);
        cp.addAll(closure);
        URLClassLoader loader = LOADERS.get(cp);
        if (loader == null) {
            loader = new ChildFirst(urls(cp), Langs.class.getClassLoader());
            LOADERS.put(cp, loader);
            while (LOADERS.size() > 2) {
                var eldest = LOADERS.entrySet().iterator().next();
                LOADERS.remove(eldest.getKey());
                eldest.getValue().close();
            }
        }
        return (Plugin) loader.loadClass(className).getDeclaredConstructor().newInstance();
    }

    private static URL[] urls(List<Path> cp) throws MalformedURLException {
        URL[] out = new URL[cp.size()];
        for (int i = 0; i < cp.size(); i++) out[i] = cp.get(i).toUri().toURL();
        return out;
    }

    /** Child-first but for the JDK and jk's own classes outside the compiler plugins. */
    static final class ChildFirst extends URLClassLoader {
        ChildFirst(URL[] urls, ClassLoader parent) {
            super(urls, parent);
        }

        static boolean parentFirst(String name) {
            if (name.startsWith("cc.jumpkick.kotlin.compiler.") || name.startsWith("cc.jumpkick.groovy.compiler."))
                return false;
            return name.startsWith("java.")
                    || name.startsWith("javax.")
                    || name.startsWith("jdk.")
                    || name.startsWith("sun.")
                    || name.startsWith("com.sun.")
                    || name.startsWith("cc.jumpkick.")
                    || name.startsWith("org.jspecify.");
        }

        @Override
        protected Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
            if (parentFirst(name)) return super.loadClass(name, resolve);
            synchronized (getClassLoadingLock(name)) {
                Class<?> c = findLoadedClass(name);
                if (c == null) {
                    try {
                        c = findClass(name);
                    } catch (ClassNotFoundException notHere) {
                        return super.loadClass(name, resolve);
                    }
                }
                if (resolve) resolveClass(c);
                return c;
            }
        }

        @Override
        public @Nullable URL getResource(String name) {
            URL u = findResource(name);
            return u != null ? u : super.getResource(name);
        }

        @Override
        public Enumeration<URL> getResources(String name) throws IOException {
            // The compiler's own service files and extension points before the pack's.
            List<URL> out = new ArrayList<>(Collections.list(findResources(name)));
            ClassLoader parent = getParent();
            if (parent != null) {
                for (URL u : Collections.list(parent.getResources(name))) {
                    if (!out.contains(u)) out.add(u);
                }
            }
            return Collections.enumeration(out);
        }
    }

    /** What a compile said, as jk's plugin protocol lines; the diagnostics in the pack's report form. */
    private record Said(
            int exit, @Nullable String status, List<String> diagnostics, int errors, List<String> compiled) {}

    private static Said run(Plugin plugin, Path spec) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        int exit;
        // The compiler's own loader as the thread's context loader, as on a plugin JVM's main
        // thread: Groovy parents its compile class loader on it, and with the pack's (no Groovy)
        // the compile classpath would load a second Groovy that its transforms do not match.
        Thread self = Thread.currentThread();
        ClassLoader context = self.getContextClassLoader();
        self.setContextClassLoader(plugin.getClass().getClassLoader());
        try (PrintStream ps = new PrintStream(bytes, true, StandardCharsets.UTF_8)) {
            exit = plugin.run(List.of("@" + spec), new ProtocolWriter(ps, ""));
        } catch (StackOverflowError e) {
            // Groovy formats some errors recursively without end; say so instead of failing the worker.
            exit = 1;
            bytes.writeBytes(
                    ("{\"t\":\"diagnostic\",\"sev\":\"ERROR\",\"msg\":\"the compiler failed and its error report"
                                    + " overflowed the stack ("
                                    + plugin.getClass().getSimpleName() + ")\"}\n")
                            .getBytes(StandardCharsets.UTF_8));
        } finally {
            self.setContextClassLoader(context);
        }
        String status = null;
        List<String> diags = new ArrayList<>();
        List<String> compiled = new ArrayList<>();
        int errors = 0;
        for (String line : bytes.toString(StandardCharsets.UTF_8).split("\\R")) {
            if (line.isBlank()) continue;
            Map<String, Object> m;
            try {
                m = Rpc.asMap(MiniJson.parse(line));
            } catch (RuntimeException notJson) {
                continue;
            }
            switch (J.str(m, "t", "")) {
                case "result" -> status = J.str(m, "status");
                case "compiled" -> compiled.addAll(J.strs(m, "files"));
                case "diagnostic" -> {
                    Map<String, Object> d = diagnostic(m);
                    if (d == null) continue;
                    if ("error".equals(d.get("severity"))) errors++;
                    diags.add(MiniJson.write(d));
                }
                default -> {}
            }
        }
        return new Said(exit, status, diags, errors, compiled);
    }

    /**
     * One diagnostic line of a compiler plugin in the pack's report form, located from its fields
     * or, for the Kotlin logger's bare text, from the text ({@link CompilerLocus}); null for the
     * compiler's chatter (INFO lines).
     */
    static @Nullable Map<String, Object> diagnostic(Map<String, Object> m) {
        String sev = J.str(m, "sev", "").toUpperCase(Locale.ROOT);
        String severity =
                switch (sev) {
                    case "ERROR", "EXCEPTION" -> "error";
                    case "WARNING", "STRONG_WARNING", "MANDATORY_WARNING" -> "warning";
                    default -> null;
                };
        if (severity == null) return null;
        String msg = J.str(m, "msg", "");
        String file = J.str(m, "file");
        long line = J.num(m, "line", 0);
        long col = J.num(m, "col", 0);
        if (file == null || file.isBlank()) {
            CompilerLocus locus = CompilerLocus.parse(msg);
            if (locus != null) {
                file = locus.file().startsWith("file://")
                        ? Path.of(URI.create(locus.file())).toString()
                        : locus.file();
                line = locus.line();
                col = locus.col();
            }
        }
        Map<String, Object> loc = file == null || file.isBlank()
                ? null
                : J.obj("file", file, "line", line > 0 ? line : null, "col", line > 0 && col > 0 ? col : null);
        return J.obj("severity", severity, "message", msg, "location", loc);
    }

    private static List<Path> pathsOf(Map<String, Object> spec, String key) {
        List<Path> out = new ArrayList<>();
        for (String s : J.strs(spec, key)) out.add(Path.of(s));
        return out;
    }

    /** The processors javac runs on the member's Java: declared, else found on the classpath, as the javac compile finds them. */
    private static List<Path> processors(PackWorkerMain.Exec x, Map<String, Object> spec, List<Path> classpath)
            throws IOException {
        List<Path> declared = x.inputs("processorpath");
        if (!declared.isEmpty() || !J.bool(spec, "discoverProcessors")) return declared;
        return ClasspathProcessors.discover(classpath);
    }

    private static List<KotlincRequest.Plugin> kotlinPluginsOf(Map<String, Object> spec) {
        List<KotlincRequest.Plugin> out = new ArrayList<>();
        for (Map<String, Object> p : J.maps(spec, "plugins")) {
            out.add(new KotlincRequest.Plugin(J.str(p, "id", ""), Path.of(J.str(p, "jar", "")), J.strs(p, "options")));
        }
        return out;
    }

    /**
     * The sources of the languages compiled here that no syntactic tier of jkd's graph reads:
     * unread until a build reports their exact facts (Kotlin and Groovy, {@link LangFacts}; Scala's
     * are not read, so a Scala source stays unread).
     */
    static final List<String> UNEXTRACTED = List.of(".kt", ".scala", ".groovy");

    /**
     * The member-relative roots those sources are compiled from in the standard layout ({@link
     * #roots}); a simple layout's are not named, so its files of those languages are not counted.
     */
    static final List<String> UNEXTRACTED_ROOTS = List.of(
            "src/main/java",
            "src/main/kotlin",
            "src/main/groovy",
            "src/main/scala",
            "src/test/java",
            "src/test/kotlin",
            "src/test/groovy",
            "src/test/scala");

    /** The Java declarations a Kotlin state was compiled against, in its incremental directory. */
    private static final String JAVA_API_FILE = "jk-java-api";

    /** Each Java source kotlinc reads, with jk's digest of its declarations, one per line, sorted. */
    static String javaApi(KotlincRequest req) throws IOException {
        List<Path> javaSources = KotlincInputs.javaSources(req);
        if (javaSources.isEmpty()) return "";
        List<String> lines = new ArrayList<>();
        for (Map.Entry<Path, String> e : JavaSourceApi.digests(javaSources).entrySet()) {
            lines.add(e.getKey().toAbsolutePath() + "=" + e.getValue());
        }
        Collections.sort(lines);
        return String.join("\n", lines);
    }

    private static String readOrEmpty(Path file) throws IOException {
        return Files.isRegularFile(file) ? Files.readString(file, StandardCharsets.UTF_8) : "";
    }

    /** Where a Kotlin or Groovy compile keeps its classes between runs, in its state directory. */
    static final String STATE_CLASSES = "classes";

    /**
     * Runs a {@link #OP_KOTLINC} or {@link #OP_GROOVYC} execution: jk's compiler plugin over the
     * sources, its classes into the state directory (where Kotlin's incremental compile keeps them
     * beside its caches) and then the declared output. The request's facts are the action's key
     * material, which {@link #ahead} wrote; this builds the compiler's request from them.
     */
    static PackWorkerMain.Outcome compile(PackWorkerMain.Exec x, Map<String, Object> spec, boolean kotlin)
            throws Exception {
        List<Path> sources = new ArrayList<>(x.inputs("source"));
        // What a KSP round ahead wrote: its Kotlin is compiled with the member's, its Java read.
        for (Path dir : x.inputs(ROLE_KSP_KOTLIN)) {
            if (!Files.isDirectory(dir)) continue;
            List<Path> generated = new ArrayList<>();
            PathUtil.forEachRegularFile(dir, (f, attrs) -> {
                if (f.toString().endsWith(".kt")) generated.add(f);
            });
            generated.sort(null);
            sources.addAll(generated);
        }
        Path out = x.output("classes");
        Path report = x.optionalOutput("diagnostics");
        Path state = x.stateDir();
        Path scratch = null;
        Path work;
        if (state != null) {
            work = state.resolve(STATE_CLASSES);
        } else {
            scratch = Files.createTempDirectory("jk-lang-");
            work = scratch.resolve(STATE_CLASSES);
        }
        Files.createDirectories(work);
        List<Path> classpath = new ArrayList<>(x.inputs("classpath"));
        for (Path lib : pathsOf(spec, "library")) if (!classpath.contains(lib)) classpath.add(lib);
        classpath.removeIf(p -> !Files.exists(p));
        List<Path> closure = pathsOf(spec, "closure");
        List<Path> javaRoots = new ArrayList<>(pathsOf(spec, "javaRoots"));
        for (Path dir : x.inputs(ROLE_KSP_JAVA)) if (Files.isDirectory(dir)) javaRoots.add(dir);
        List<String> args = new ArrayList<>(J.strs(spec, "args"));
        int target = (int) J.num(spec, "jvmTarget", 21);
        Said said;
        boolean ok = false;
        try {
            if (sources.isEmpty()) {
                said = new Said(0, "COMPILATION_SUCCESS", List.of(), 0, List.of());
                PathUtil.deleteRecursively(work);
                Files.createDirectories(work);
            } else if (kotlin) {
                List<Path> friends = x.inputs("friend");
                if (!friends.isEmpty()) {
                    StringBuilder f = new StringBuilder();
                    for (Path p : friends) f.append(f.isEmpty() ? "" : ",").append(p.toAbsolutePath());
                    args.add("-Xfriend-paths=" + f);
                }
                if (!javaRoots.isEmpty()) {
                    StringBuilder roots = new StringBuilder();
                    for (Path p : javaRoots)
                        roots.append(roots.isEmpty() ? "" : ",").append(p.toAbsolutePath());
                    args.add("-Xjava-source-roots=" + roots);
                }
                // The incremental state is valid only for the configuration that wrote it (jk's
                // PlannerLang keys its working directory the same way).
                String config = Hashing.sha256Hex(target + "|" + J.str(spec, "moduleName", "") + "|"
                                + String.join(",", args) + "|" + J.str(spec, "javaHome", "") + "|"
                                + MiniJson.write(new ArrayList<Object>(J.maps(spec, "plugins"))))
                        .substring(0, 12);
                Path ic = null;
                if (state != null) {
                    ic = state.resolve("ic-" + config);
                    for (Path d : PathUtil.childDirectories(state)) {
                        String n = d.getFileName().toString();
                        if (n.startsWith("ic-") && !d.equals(ic)) {
                            PathUtil.deleteRecursively(d);
                            PathUtil.deleteRecursively(work); // classes of another configuration
                            Files.createDirectories(work);
                        }
                    }
                }
                KotlincRequest req = new KotlincRequest(
                        sources,
                        classpath,
                        work,
                        target,
                        closure,
                        Path.of(J.str(spec, "javaHome", System.getProperty("java.home"))),
                        ic,
                        ic == null ? null : CacheTree.KOTLIN_CP_SNAPSHOTS.under(JkDirs.cache()),
                        args,
                        kotlinPluginsOf(spec),
                        J.str(spec, "moduleName"),
                        javaRoots,
                        List.of());
                // Kotlin's incremental state tracks its own sources and the classpath, not a Java
                // declaration it read from source: after such an edit it would compile nothing and
                // leave classes linked against a signature that is gone. As jk's engine does
                // (LangCompile.javaDeclarationsMoved), the state starts over when one moved.
                String javaApi = javaApi(req);
                Path apiFile = ic == null ? null : ic.resolve(JAVA_API_FILE);
                if (apiFile != null && Files.isDirectory(ic) && !javaApi.equals(readOrEmpty(apiFile))) {
                    PathUtil.deleteRecursively(ic);
                    PathUtil.deleteRecursively(work);
                    Files.createDirectories(work);
                }
                Path specFile = KotlincSpec.write(req);
                try {
                    said = run(
                            plugin("jk-kotlin-compiler", "cc.jumpkick.kotlin.compiler.KotlinCompiler", closure),
                            specFile);
                } finally {
                    Files.deleteIfExists(specFile);
                }
                if (apiFile != null && said.exit() == 0 && Files.isDirectory(ic)) {
                    Files.writeString(apiFile, javaApi, StandardCharsets.UTF_8);
                }
            } else {
                // A full compile into a clean tree: Groovy keeps no incremental state.
                PathUtil.deleteRecursively(work);
                Files.createDirectories(work);
                Path groovyWork = (state != null ? state : scratch).resolve("joint");
                PathUtil.deleteRecursively(groovyWork);
                GroovycRequest req = new GroovycRequest(
                        sources,
                        javaRoots,
                        classpath,
                        processors(x, spec, classpath),
                        work,
                        null,
                        target,
                        closure,
                        groovyWork,
                        args,
                        List.of());
                Path specFile = GroovycSpec.write(req);
                try {
                    said = run(
                            plugin("jk-groovy-compiler", "cc.jumpkick.groovy.compiler.GroovyCompiler", closure),
                            specFile);
                } finally {
                    Files.deleteIfExists(specFile);
                }
            }
            ok = true;
        } finally {
            if (!ok && state != null) PathUtil.deleteRecursively(state); // unknown state: the next compile is full
        }
        if (report != null) {
            Files.createDirectories(report.getParent());
            Files.write(report, said.diagnostics(), StandardCharsets.UTF_8);
        }
        boolean success = said.exit() == 0 && "COMPILATION_SUCCESS".equals(said.status());
        x.event(
                "label",
                J.obj(
                        "text",
                        (kotlin ? "kotlinc " : "groovyc ") + J.str(spec, "version", "")
                                + ": "
                                + (sources.isEmpty()
                                        ? "no sources"
                                        : (kotlin
                                                        && !said.compiled().isEmpty()
                                                        && said.compiled().size() < sources.size()
                                                ? "compiled " + said.compiled().size() + " of " + sources.size()
                                                        + " files (incremental)"
                                                : "compiled " + sources.size()
                                                        + (sources.size() == 1 ? " file" : " files")))));
        try {
            if (!success) {
                if (state != null && kotlin) PathUtil.deleteRecursively(state);
                if (said.errors() == 0) {
                    x.event(
                            "diagnostic",
                            J.obj(
                                    "diagnostic",
                                    J.obj(
                                            "severity",
                                            "error",
                                            "message",
                                            (kotlin ? "kotlinc" : "groovyc") + " failed (" + said.status() + ", exit "
                                                    + said.exit()
                                                    + ") without a diagnostic; the worker's log has its output")));
                }
                return new PackWorkerMain.Outcome("failed", 1, List.of(), Math.max(said.errors(), 1));
            }
            PathUtil.deleteRecursively(out);
            Files.createDirectories(out);
            PathUtil.copyTree(work, out);
        } finally {
            if (scratch != null) PathUtil.deleteRecursively(scratch);
        }
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }
}
