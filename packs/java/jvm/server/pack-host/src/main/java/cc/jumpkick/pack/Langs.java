// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.KeyedLocks;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.layout.SourceFilter;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.layout.UnreadableDirectory;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.runtime.LockPipeline;
import cc.jumpkick.runtime.PlannerKsp;
import cc.jumpkick.runtime.ScalaCompile;
import cc.jumpkick.runtime.base.CompileSupport;
import cc.jumpkick.runtime.base.CompileToolchain;
import cc.jumpkick.runtime.base.GroovyToolResolver;
import cc.jumpkick.runtime.base.KotlinBtaResolver;
import cc.jumpkick.runtime.base.KspResolver;
import cc.jumpkick.version.LanguageCompiler;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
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

    /**
     * The Java that {@code extra-src} names and no root of the compile holds ({@link #roots}): a
     * folder outside the member, or one file. A Kotlin or Groovy compile ahead of javac reads it for
     * its declarations: the entries as declared, and their files as inputs of role {@link
     * #ROLE_JAVA_SOURCE}.
     */
    record ExtraJava(List<String> roots, List<Object> inputs) {
        static final ExtraJava NONE = new ExtraJava(List.of(), List.of());
    }

    /** The languages a compile's source roots hold besides Java. */
    record Mix(boolean kotlin, boolean groovy, boolean scala) {
        boolean any() {
            return kotlin || groovy || scala;
        }
    }

    /**
     * The member-relative source roots of one of its compiles, there or not: the layout's, then the
     * folders {@code extra-src} names in the member, and for the main one what its carried plugins
     * add ({@link PluginRoots}: Grails's {@code grails-app/…}). A test compile takes those of the
     * suites it compiles beside them ({@link TestPick#suiteRoots}).
     */
    static List<String> roots(Members.Member m, Part part) {
        if (part == Part.FIXTURES) {
            FixtureRoots fixtures = FixtureRoots.of(m.build().build(), m.simpleLayout());
            return fixtures == null ? List.of() : fixtures.languages();
        }
        boolean test = part == Part.TESTS;
        List<String> layout;
        if (m.simpleLayout()) {
            // test may be another member's folder: then the tests have none here.
            layout = !test
                    ? List.of("src")
                    : TestSuites.javaRoots(m.dir(), true, TestSuites.DEFAULT).isEmpty()
                            ? List.of()
                            : List.of("test/src");
        } else {
            String base = test ? "src/test/" : "src/main/";
            layout = List.of(base + "java", base + "kotlin", base + "groovy", base + "scala");
        }
        BuildBlock build = m.build().build();
        List<String> out = new ArrayList<>(layout);
        for (String r : test ? build.testExtraSrc() : build.extraSrc()) {
            String folder = folderIn(m.dir(), r);
            if (folder != null && out.stream().noneMatch(o -> folder.equals(o) || folder.startsWith(o + "/"))) {
                out.add(folder);
            }
        }
        if (test) return out;
        for (String r : PluginRoots.of(m, false)) if (!out.contains(r)) out.add(r);
        return out;
    }

    /** Those of {@code extra}, entries of {@code extra-src}, that {@code roots} do not hold. */
    static List<String> beside(Members.Member m, List<String> roots, List<String> extra) {
        Path dir = SiblingGraph.norm(m.dir());
        return extra.stream()
                .filter(e -> roots.stream()
                        .noneMatch(
                                r -> SiblingGraph.norm(dir.resolve(e)).startsWith(SiblingGraph.norm(dir.resolve(r)))))
                .toList();
    }

    /** {@code named}, a folder of the member at {@code dir}, relative to it; null for a file or one elsewhere. */
    private static @Nullable String folderIn(Path dir, String named) {
        Path own = SiblingGraph.norm(dir);
        Path at = SiblingGraph.norm(own.resolve(named));
        if (at.equals(own) || !at.startsWith(own) || Files.isRegularFile(at)) return null;
        return own.relativize(at).toString().replace('\\', '/');
    }

    /**
     * What the sources of {@code m}'s {@code part} hold besides Java, whichever suites a request runs:
     * what its lock pins compilers for.
     */
    static Mix mix(Members.Member m, Part part) {
        List<String> roots = roots(m, part);
        if (part == Part.TESTS) {
            roots = new ArrayList<>(roots);
            for (String suite : TestSuites.discover(m.dir(), m.simpleLayout())) {
                if (!TestSuites.DEFAULT.equals(suite)) roots.addAll(TestPick.rootsOf(m, suite));
            }
        }
        return mix(m, roots);
    }

    /** What {@code roots}, member-relative, hold besides Java: one walk of each. */
    static Mix mix(Members.Member m, List<String> roots) {
        boolean[] seen = new boolean[3];
        for (String r : roots) {
            Path root = m.dir().resolve(r);
            if (!Files.isDirectory(root)) continue;
            try {
                PathUtil.forEachRegularFile(root, MemberFolders.skip(root), (f, attrs) -> {
                    String n = f.getFileName().toString();
                    if (n.endsWith(".kt")) seen[0] = true;
                    else if (n.endsWith(".groovy")) seen[1] = true;
                    else if (n.endsWith(".scala")) seen[2] = true;
                });
            } catch (IOException e) {
                throw UnreadableDirectory.of(root, e);
            }
        }
        return new Mix(seen[0], seen[1], seen[2]);
    }

    /**
     * The language runtimes a member that depends on {@code m} reads its classes with: those of the
     * languages of its main sources (its tests' are its own).
     */
    static LanguageRuntimes handedOut(Members.Member m) {
        boolean groovy = false;
        boolean kotlin = false;
        boolean scala = false;
        for (String r : roots(m, Part.MAIN)) {
            Path root = m.dir().resolve(r);
            groovy |= Languages.anySourceUnder(root, ".groovy");
            kotlin |= Languages.anySourceUnder(root, ".kt");
            scala |= Languages.anySourceUnder(root, ".scala");
        }
        return new LanguageRuntimes(groovy, kotlin, scala);
    }

    /**
     * {@code shipped}, the model of {@code m}'s POM, with the languages' libraries that jk itself puts
     * on the member's class path: a consumer's build tool takes them from nowhere else.
     */
    static JkBuild published(Members.Member m, JkBuild shipped) {
        return LanguageRuntimeInject.withRuntimes(shipped, handedOut(m), LockPipeline.exactTools(m.build()));
    }

    /** Source globs of {@code ext} under {@code roots}, those of the compile of {@code part}. */
    static List<Object> globs(Members.Member m, Part part, List<String> roots, String role, String ext) {
        List<Object> out = new ArrayList<>();
        // The Java beside a Kotlin, Groovy or Scala compile is what javac takes (JavaSources).
        // The fixtures' Java has no filter of its own to read ([java.build], [java.test]).
        SourceFilter java = SourceFilter.of(m.build().build(), part == Part.TESTS);
        for (String r : roots) {
            if (ext.equals(".java") && part != Part.FIXTURES) out.addAll(JavaSources.inputs(role, r, java));
            else out.add(J.obj("role", role, "glob", r + "/**/*" + ext));
        }
        return out;
    }

    /** Whether this pack carries the compiler of {@code language} ({@code kotlin}, {@code groovy}, {@code scala}). */
    static boolean compiles(String language) {
        return switch (language) {
            case "kotlin" -> LangCompilers.pluginJar("jk-kotlin-compiler") != null;
            case "groovy" -> LangCompilers.pluginJar("jk-groovy-compiler") != null;
            case "scala" -> true; // jk's Zinc compiler, on the pack's classpath
            default -> false;
        };
    }

    /** One Kotlin compiler plugin a compile runs: its id, its jar, its options. */
    record KotlinPlugin(String id, Path jar, List<String> options) {}

    /** One Kotlin compiler plugin as the member names it: its id, its coordinate, its options. */
    record KotlinPluginUse(String id, Coordinate coordinate, List<String> options) {}

    /**
     * The Kotlin compiler plugins {@code m} compiles with:
     * the carried build plugins' contributions (Spring's all-open, no-arg) and its own {@code
     * [[java.kotlin-plugins]]}, a plugin without a version taking the compiler's ({@code version}).
     * One both name is the member's, under the options of both: kotlinc loads a plugin once.
     */
    static List<KotlinPluginUse> kotlinPluginUses(Members.Member m, Lockfile lock, String version) {
        JkBuild b = m.build();
        Map<String, KotlinPluginUse> out = new LinkedHashMap<>();
        for (PluginContributions.KotlinPluginUse use : PluginContributions.kotlinPlugins(
                b, m.dir(), version, lock.on(LockView.TEST).modules())) {
            out.put(
                    use.id(),
                    new KotlinPluginUse(
                            use.id(), Coordinate.of(use.group(), use.artifact(), use.version()), use.options()));
        }
        for (var decl : b.build().kotlinPlugins()) {
            String[] parts = decl.coordinate().split(":");
            String v = parts.length == 3 ? parts[2] : version;
            KotlinPluginUse own = new KotlinPluginUse(decl.id(), Coordinate.of(parts[0], parts[1], v), decl.options());
            out.merge(decl.id(), own, (carried, mine) -> {
                Set<String> options = new LinkedHashSet<>(carried.options());
                options.addAll(mine.options());
                return new KotlinPluginUse(mine.id(), mine.coordinate(), List.copyOf(options));
            });
        }
        return List.copyOf(out.values());
    }

    /**
     * The Kotlin compiler plugins {@code m} compiles with ({@link #kotlinPluginUses}), each jar
     * fetched through the member's repositories with the digest the lock's {@code plugin} row
     * pins ({@link CompilerPins}): a jar the compiler loads is code jk runs, so one the lock does not
     * pin is refused, never fetched by its version alone. The jar's digest keys the compile.
     */
    static List<KotlinPlugin> kotlinPlugins(Members.Member m, Resolutions.Resolved r, String version, RepoGroup repos)
            throws IOException, InterruptedException {
        List<KotlinPlugin> out = new ArrayList<>();
        for (KotlinPluginUse use : kotlinPluginUses(m, r.lock(), version)) {
            out.add(new KotlinPlugin(use.id(), fetch(r.lock(), repos, use.coordinate()), use.options()));
        }
        return out;
    }

    private static Path fetch(Lockfile lock, RepoGroup repos, Coordinate c) throws IOException, InterruptedException {
        String pinned = CompilerPins.pinned(lock, c);
        if (pinned == null) {
            throw new IOException("the Kotlin compiler plugin " + c.toGav()
                    + " is not pinned by digest in jk-lock.toml: run `jk lock`, which pins it");
        }
        var hit = repos.tryFetchArtifact(c, pinned);
        if (hit.isEmpty()) {
            throw new IOException("cannot fetch the Kotlin compiler plugin " + c.toGav()
                    + " with the digest jk-lock.toml pins from any repository");
        }
        return hit.get().fetched().cachePath();
    }

    // ---- planning ---------------------------------------------------------------------------

    /** The compiler closures by language and version, resolved once per host. */
    static final Map<String, Tool> TOOLS = new ConcurrentHashMap<>();

    /** Held per key while its tool is resolved: planners that want one compiler resolve it once. */
    private static final KeyedLocks<String> RESOLVING = new KeyedLocks<>();

    /** A compiler's closure (the worker loads it), the jars its users compile against, and their digest. */
    record Tool(
            String version,
            List<Path> closure,
            List<Path> library,
            Map<String, Path> named,
            String digest,
            Map<Path, String> shas) {}

    static String kotlinVersion(Members.Member m, Resolutions.Resolved r) {
        return CompilerPins.kotlinVersion(r.lock(), m);
    }

    /**
     * What the person is told when {@code runtime}, the Groovy of the lock's graph, is older than
     * the compilers jk drives: only a platform or another library brings such a one, since a
     * manifest's own is refused. Null when jk compiles with that Groovy itself.
     */
    static @Nullable String groovyRaised(String runtime) {
        LanguageCompiler groovy = LanguageCompiler.GROOVY;
        if (!groovy.belowFloor(runtime)) return null;
        return "Groovy " + runtime + ", which the dependencies bring, is older than " + groovy.floor()
                + ", the oldest release jk supports here, so " + groovy.advised()
                + " compiles the Groovy sources — set groovy = \"" + groovy.advised() + "\" under [java]";
    }

    static String groovyVersion(Members.Member m, Resolutions.Resolved r) {
        String v = CompileToolchain.groovyVersionFor(r.lock(), m.build());
        return v == null || v.isBlank() ? LanguageCompiler.GROOVY.standard() : v;
    }

    /**
     * The memo's tool under {@code key} while every jar it names is still there, else null (and the
     * entry dropped): a closure gone from the store (a sweep, a person's rm) is resolved again,
     * never handed to a worker that cannot load it.
     */
    static @Nullable Tool held(String key) {
        Tool t = TOOLS.get(key);
        if (t == null || SessionContext.current().config().forceOr(false)) return null;
        for (Path p : t.shas().keySet()) {
            if (!Files.isRegularFile(p)) {
                TOOLS.remove(key, t);
                return null;
            }
        }
        return t;
    }

    /** Resolves a tool from its repositories. */
    interface Resolver {
        Tool resolve() throws IOException, InterruptedException;
    }

    /** The tool under {@code key}, resolved by one of the planners that ask at once while the rest wait. */
    static Tool once(String key, Resolver resolver) throws IOException, InterruptedException {
        Tool t = held(key);
        if (t != null) return t;
        try (KeyedLocks.Held resolving = RESOLVING.hold(key)) {
            t = held(key);
            if (t == null) {
                t = resolver.resolve();
                TOOLS.put(key, t);
            }
            return t;
        }
    }

    /**
     * Records the jars of {@code tool} as read by the plan, with the content it hashed into the
     * compile's key, for jkd's plan cache (PlanReads): a plan whose worker spec names them is kept
     * only while they are there and hold that content, so a daemon that plans from its cache after
     * the closure left the store plans again, and the compiler is resolved afresh.
     */
    static void read(Tool tool, Planner.Picked picked) {
        tool.shas().forEach(picked::read);
    }

    /** {@code version} as the memo names it: under claims, with the name of those. */
    private static String claimed(String version, RepoGroup repos) {
        String claims = repos.claimsName();
        return claims == null ? version : version + "/" + claims;
    }

    static Tool kotlin(String version, RepoGroup repos) throws IOException, InterruptedException {
        return once("kotlin@" + claimed(version, repos), () -> {
            List<Path> closure = KotlinBtaResolver.resolveClasspath(repos, JkStores.storeCas(), version);
            Path stdlib = KotlinBtaResolver.resolveStdlib(repos, JkStores.storeCas(), version);
            return tool(version, closure, List.of(stdlib), Map.of());
        });
    }

    /** KSP's closure at {@code version} ({@link KspResolver#versionFor}). */
    static Tool ksp(String version, RepoGroup repos) throws IOException, InterruptedException {
        return once(
                "ksp@" + claimed(version, repos),
                () -> tool(
                        version,
                        KspResolver.resolveClasspath(repos, JkStores.storeCas(), version),
                        List.of(),
                        Map.of()));
    }

    static Tool groovy(String version, RepoGroup repos) throws IOException, InterruptedException {
        return once("groovy@" + claimed(version, repos), () -> {
            List<Path> closure = GroovyToolResolver.resolveClasspath(repos, JkStores.storeCas(), version);
            Path jar = GroovyToolResolver.resolveGroovyJar(repos, JkStores.storeCas(), version);
            return tool(version, closure, List.of(jar), Map.of());
        });
    }

    static Tool scala(Members.Member m, Resolutions.Resolved r, RepoGroup repos)
            throws IOException, InterruptedException {
        String version = ScalaCompile.version(m.build(), r.lock());
        return once("scala@" + claimed(version, repos), () -> {
            // The member's repositories as the pack routes them (through jkd's fetch, its offline
            // setting and logins), not jk's own: those asked the network directly.
            ScalaCompile.Setup s = ScalaCompile.prepare(m.build(), r.lock(), JkStores.storeCas(), repos);
            Map<String, Path> named = new LinkedHashMap<>();
            named.put("bridge", s.bridgeJar());
            named.put("compiler", s.compilerJar());
            return tool(s.version(), s.compilerClasspath(), s.libraryJars(), named);
        });
    }

    /** A tool keyed by the content of every jar it loads or adds to a compile. */
    private static Tool tool(String version, List<Path> closure, List<Path> library, Map<String, Path> named)
            throws IOException {
        StringBuilder sb = new StringBuilder(version);
        Map<Path, String> shas = new LinkedHashMap<>();
        for (List<Path> part : List.of(closure, library)) {
            sb.append('\n');
            for (Path p : part) {
                String sha = shas.get(p);
                if (sha == null) {
                    sha = Hashing.sha256Hex(p);
                    shas.put(p, sha);
                }
                sb.append(p.getFileName()).append(' ').append(sha).append('\n');
            }
        }
        return new Tool(
                version,
                List.copyOf(closure),
                List.copyOf(library),
                Map.copyOf(named),
                Hashing.sha256Hex(sb.toString()),
                Map.copyOf(shas));
    }

    private static List<Object> paths(List<Path> ps) {
        List<Object> out = new ArrayList<>();
        for (Path p : ps) out.add(p.toString());
        return out;
    }

    /**
     * The classpath inputs of a javac compile, which the Kotlin, Groovy or KSP compile ahead of it
     * reads too: its classpath and the jars the member's plugins provide ({@link PluginProvided}).
     */
    static List<Object> classpathOf(List<Object> javacInputs) {
        return PluginProvided.classpathInputs(javacInputs);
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
     * {@code internal}), null for the main compile; {@code kotlin} what the member gives kotlinc.
     */
    static @Nullable Map<String, Object> ahead(
            Members.Member m,
            Resolutions.Resolved r,
            Map<String, Tool> tools,
            RepoGroup repos,
            Mix mix,
            Part part,
            List<String> roots,
            String id,
            String code,
            String toolchain,
            Planner.Jdk jdk,
            int release,
            List<Object> javacInputs,
            PluginProvided.Lane provided,
            @Nullable String friend,
            KotlinArgs kotlin,
            ExtraJava extra,
            Planner.Picked picked)
            throws IOException, InterruptedException {
        if (!mix.kotlin() && !mix.groovy()) return null;
        String lang = mix.kotlin() ? "kotlin" : "groovy";
        String ext = mix.kotlin() ? ".kt" : ".groovy";
        Tool tool = Objects.requireNonNull(tools.get(mix.kotlin() ? "Kotlin" : "Groovy"));
        read(tool, picked);
        int host = Planner.feature(Path.of(jdk.home()));
        int target = mix.kotlin()
                ? CompileSupport.kotlinJvmTarget(release, host)
                : CompileSupport.effectiveRelease(release, host);
        List<Object> ins = aheadInputs(m, mix, part, roots, ext, javacInputs, extra, friend);
        // The compiler takes the roots' paths; the key takes them as the member names them, so another
        // checkout of the same sources has the same key.
        List<Object> javaRoots = new ArrayList<>();
        List<Object> rootNames = new ArrayList<>();
        List<String> java = new ArrayList<>(roots);
        java.addAll(extra.roots());
        for (String root : java) {
            Path at = m.dir().resolve(root).normalize();
            if (!Files.exists(at)) continue;
            javaRoots.add(at.toString());
            rootNames.add(m.dir().relativize(at).toString().replace('\\', '/'));
        }
        List<String> args = compilerArgs(m, r, mix, tool.version(), kotlin);
        String moduleName = m.name();
        List<Object> plugins = new ArrayList<>();
        StringBuilder pluginKey = new StringBuilder();
        if (mix.kotlin()) kotlinPluginSpecs(m, r, tool, repos, plugins, pluginKey, picked);
        return J.obj(
                "id",
                id,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                "compile-" + part.before() + lang,
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", "classes", "path", part.before() + lang + "-classes", "kind", "dir"),
                        J.obj(
                                "name",
                                "diagnostics",
                                "path",
                                "compile-" + part.before() + lang + "-diagnostics.jsonl",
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
                        MiniJson.write(rootNames)),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                CompilePools.langs(release),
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
                                        mix.groovy()
                                                && !mix.kotlin()
                                                && !PackWorkerMain.processingOff(javacArgs(m, part))
                                                && !(part == Part.TESTS
                                                        ? r.declaredTestProcessors()
                                                        : r.declaredProcessors()),
                                        "moduleName",
                                        moduleName,
                                        "args",
                                        new ArrayList<Object>(args),
                                        "plugins",
                                        plugins,
                                        "javaRoots",
                                        javaRoots,
                                        PluginProvided.SPEC,
                                        provided.spec()))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", Planner.DIAGNOSTICS_FORMAT)),
                // Kotlin's incremental state, and Groovy's scratch, between runs.
                "state",
                true);
    }

    /** What {@code part}'s javac compile is told, whose processors a Groovy joint compile runs too. */
    private static List<String> javacArgs(Members.Member m, Part part) {
        JavacConfig javac = m.build().build().javac();
        return part == Part.TESTS ? javac.forTests().args() : javac.args();
    }

    /**
     * What a Kotlin or Groovy compile reads: its sources, the Java beside them (for their
     * declarations), the javac compile's classpath, for Groovy alone the javac compile's processors,
     * and for a test compile the main classes it is the friend of.
     */
    private static List<Object> aheadInputs(
            Members.Member m,
            Mix mix,
            Part part,
            List<String> roots,
            String ext,
            List<Object> javacInputs,
            ExtraJava extra,
            @Nullable String friend) {
        List<Object> ins = new ArrayList<>(globs(m, part, roots, "source", ext));
        ins.addAll(globs(m, part, roots, ROLE_JAVA_SOURCE, ".java"));
        ins.addAll(extra.inputs());
        ins.addAll(classpathOf(javacInputs));
        // Groovy's joint sweep runs javac over the Java sources: with the processors jk's javac
        // compile runs, or references to what they generate fail resolution (jk's groovyRequest).
        if (mix.groovy() && !mix.kotlin()) ins.addAll(inputsOf(javacInputs, "processorpath"));
        // What the plugin steps ahead generated (protobuf's Kotlin DSL beside its Java): the
        // Kotlin compiled with the member's, the Java read for its declarations, as jk's engine
        // routes a generated tree's files by suffix.
        if (mix.kotlin()) {
            for (Object o : inputsOf(javacInputs, Plugins.ROLE_GENERATED_SOURCES)) {
                @SuppressWarnings("unchecked")
                Map<String, Object> in = new LinkedHashMap<>((Map<String, Object>) o);
                in.put("role", ROLE_GENERATED);
                ins.add(in);
            }
        }
        if (friend != null) ins.add(J.obj("role", "friend", "action", friend, "output", "classes"));
        return ins;
    }

    /**
     * The compiler's arguments: Kotlin's ({@link KotlinArgs#compile}), Groovy's the carried build
     * plugins' contributions.
     */
    private static List<String> compilerArgs(
            Members.Member m, Resolutions.Resolved r, Mix mix, String compiler, KotlinArgs kotlin) throws IOException {
        Set<String> modules = r.lock().on(LockView.TEST).modules();
        if (!mix.kotlin()) {
            return List.copyOf(new LinkedHashSet<>(PluginContributions.groovyArgs(m.build(), m.dir(), modules)));
        }
        String stdlib = CompileToolchain.kotlinLibrary(r.lock());
        String problem = KotlinArgs.libraryProblem(m.build(), m.dir(), compiler, stdlib);
        if (problem != null) throw new IOException(problem);
        return kotlin.compile(compiler, stdlib, PluginContributions.kotlinArgs(m.build(), m.dir(), modules));
    }

    /**
     * The Kotlin compiler plugins as the worker's spec names them ({@code plugins}), and as the key
     * holds them ({@code pluginKey}: each id, its jar's digest and its options, one per line).
     */
    private static void kotlinPluginSpecs(
            Members.Member m,
            Resolutions.Resolved r,
            Tool tool,
            RepoGroup repos,
            List<Object> plugins,
            StringBuilder pluginKey,
            Planner.Picked picked)
            throws IOException, InterruptedException {
        for (KotlinPlugin p : kotlinPlugins(m, r, tool.version(), repos)) {
            plugins.add(J.obj("id", p.id(), "jar", p.jar().toString(), "options", new ArrayList<Object>(p.options())));
            String sha = Hashing.sha256Hex(p.jar());
            picked.read(p.jar(), sha);
            pluginKey
                    .append(p.id())
                    .append(' ')
                    .append(sha)
                    .append(' ')
                    .append(String.join(",", p.options()))
                    .append('\n');
        }
    }

    static final String OP_KSP = "ksp";

    /** The roles of a KSP round's outputs in the Kotlin compile after it: sources it compiles, Java it reads. */
    static final String ROLE_KSP_KOTLIN = "ksp-kotlin";

    /** A Kotlin compile's input: a tree a plugin step generated, its .kt compiled, its .java read. */
    static final String ROLE_GENERATED = "generated";

    static final String ROLE_KSP_JAVA = "ksp-java";

    /**
     * The KSP round ahead of a Kotlin compile ({@code id}): KSP2's {@code KSPJvmMain} forked on this
     * JVM's runtime with the member's processor path, over its Kotlin and Java sources and its
     * compile classpath. What the processors write joins the compiles after it: generated Kotlin the
     * Kotlin compile, generated Java the javac compile, classes (Micronaut writes its bean
     * definitions as classes) and resources the member's classes. A processor path with no KSP
     * provider runs nothing: javac's processors see the Java sources only, as in jk (kapt is not run,
     * and the round says so).
     */
    static Map<String, Object> ksp(
            Members.Member m,
            Resolutions.Resolved r,
            Tool kotlin,
            Tool tool,
            Part part,
            List<String> sourceRoots,
            String id,
            String code,
            String toolchain,
            Planner.Jdk jdk,
            int release,
            List<Object> javacInputs,
            PluginProvided.Lane provided,
            KotlinArgs args,
            ExtraJava extra,
            Planner.Picked picked)
            throws IOException, InterruptedException {
        String kotlinVersion = kotlinVersion(m, r);
        String kspVersion = tool.version();
        read(tool, picked);
        read(kotlin, picked);
        int target = CompileSupport.kotlinJvmTarget(release, Planner.feature(Path.of(jdk.home())));
        List<Object> ins = new ArrayList<>(globs(m, part, sourceRoots, "source", ".kt"));
        ins.addAll(globs(m, part, sourceRoots, "source", ".java"));
        ins.addAll(extra.inputs());
        ins.addAll(classpathOf(javacInputs));
        ins.addAll(inputsOf(javacInputs, "processorpath"));
        List<Object> language = new ArrayList<>(PlannerKsp.language(kotlinVersion, args.own()));
        String base = "ksp" + part.after() + "/";
        List<Object> roots = new ArrayList<>(sourceRoots);
        roots.addAll(extra.roots());
        return J.obj(
                "id",
                id,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                "ksp" + part.after(),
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
                        "language",
                        MiniJson.write(language),
                        "jdk",
                        jdk.toolchain()),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                CompilePools.langs(release),
                                "spec",
                                J.obj(
                                        "op",
                                        OP_KSP,
                                        "version",
                                        kspVersion,
                                        "language",
                                        language,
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
                                        roots,
                                        PluginProvided.SPEC,
                                        provided.spec()))));
    }

    /**
     * Turns a member's javac compile into a joint Java and Scala compile of {@code level}: the
     * Scala sources join the compile's sources, the Scala compiler closure and library its spec, and
     * the graph facts (a javac listener) are not collected for it.
     */
    static void scalaCompile(
            Map<String, Object> compile,
            Members.Member m,
            Part part,
            List<String> roots,
            int level,
            Tool scala,
            Planner.Picked picked) {
        read(scala, picked);
        @SuppressWarnings("unchecked")
        List<Object> ins = (List<Object>) compile.get("inputs");
        ins.addAll(globs(m, part, roots, "source", ".scala"));
        @SuppressWarnings("unchecked")
        List<Object> outs = (List<Object>) compile.get("outputs");
        outs.removeIf(o -> o instanceof Map<?, ?> d && "graph".equals(d.get("name")));
        @SuppressWarnings("unchecked")
        List<Object> reports = (List<Object>) compile.get("reports");
        reports.removeIf(o -> o instanceof Map<?, ?> d && "graph".equals(d.get("output")));
        Map<String, Object> worker = J.map(J.map(compile, "run"), "worker");
        worker.put("pool", CompilePools.langs(level));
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
            "src/test/scala",
            "src/fixtures/java",
            "src/fixtures/kotlin",
            "src/fixtures/groovy",
            "src/fixtures/scala");
}
