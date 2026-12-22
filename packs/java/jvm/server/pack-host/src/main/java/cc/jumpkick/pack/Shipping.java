// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.JavadocTool;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JavacLevel;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.ReleasePlatform;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JavadocMode;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Jlink;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.SourcesMode;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.runtime.PackagingKeys;
import cc.jumpkick.runtime.PlannerTails;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * What a member ships beside its jar, planned as actions the {@code javac} worker runs with jk's
 * own builders ({@link ShipOps}): the {@code -sources} and {@code -javadoc} jars of a library, the
 * POM of a member outside a jk workspace, the distribution archives of the lib-dir layout and the
 * jlink runtime image, the image itself, a native image when the manifest asks for one in every
 * build, and the two verbs that send it away: {@code jk install} (into the Maven local repository)
 * and {@code jk publish} (to a Maven repository through jkd, which holds the login, or as the
 * Central Portal's bundle).
 *
 * <p>Each artifact is cached on its inputs and what the builder reads ({@code key}); an install
 * or a publish writes outside the build and is never cached.
 */
final class Shipping {

    static final String KIND_PACKAGE = "java:package";
    static final String KIND_INSTALL = "java:install";
    static final String KIND_PUBLISH = "java:publish";
    /** Where Maven Central's Portal is; {@code JK_CENTRAL_PORTAL_URL} moves it (a test's fake Portal). */
    static final URI CENTRAL_PORTAL = URI.create("https://central.sonatype.com/");

    static final String PORTAL_ENV = "JK_CENTRAL_PORTAL_URL";

    /** What a native image's builder process holds (jk's CLI: 2,925 MiB resident), leased by jkd. */
    static final long NATIVE_CHILD_BYTES = 4L << 30;

    /** What jdeps, jlink and the image's training start hold at most at once, leased by jkd. */
    static final long JLINK_CHILD_BYTES = 1L << 30;

    private Shipping() {}

    /** What the verb asks of shipping: the docs pair, an install, a publish, the native image. */
    record Ask(boolean docs, boolean install, boolean publish, boolean nativeImage) {
        static Ask of(String verb) {
            return switch (verb) {
                case "install" -> new Ask(false, true, false, false);
                case "publish" -> new Ask(true, false, true, false);
                case "native" -> new Ask(false, false, false, true);
                // jk javadoc: the docs pair of every library, as jk publish makes it, no tests.
                case "docs" -> new Ask(true, false, false, false);
                default -> new Ask(false, false, false, false);
            };
        }
    }

    /** Whether a member's shipping actions read its runtime classpath (the jlink and native images). */
    static boolean readsRuntime(JkBuild b, String verb) {
        return b.build().jlink() != null || (verb.equals("native") && b.nativeMode() != JkBuild.NativeMode.DISABLED);
    }

    /**
     * The parts of one member's plan the shipping actions read. {@code env} is the caller's
     * environment; the files a plan looks at in the machine's own places (a GraalVM) go to {@code
     * reads}, so a kept plan is made again when one moves.
     */
    record Context(
            Members.Member m,
            JkBuild shipped,
            Resolutions.Resolved r,
            String toolchain,
            Planner.Jdk jdk,
            String code,
            String compile,
            String jar,
            List<Object> runtimeDeps,
            String mainClass,
            Set<String> siblingCoordinates,
            Map<String, String> skippedSiblings,
            List<Object> testGates,
            List<Object> siblingClasspath,
            Map<String, String> env,
            Set<String> reads) {

        /**
         * What stands for the member itself on a class path that starts its main class, as an
         * input of {@code role}: its jar, or its compiled classes where the packager's jar is a
         * program of its own that no class path can read ({@link PluginShapes#nestsClasses}).
         */
        Map<String, Object> onClasspath(String role) {
            return PluginShapes.nestsClasses(m.build(), m.dir())
                    ? J.obj("role", role, "action", compile, "output", "classes")
                    : J.obj("role", role, "action", jar, "output", "jar");
        }
    }

    /**
     * The shipping actions of {@code c.m()} for {@code verb}, after its jar (and fat jar, lib dir)
     * are planned. {@code diags} takes what is refused (a publish with nowhere to go).
     */
    static List<Object> actions(Context c, String verb, Map<String, Object> request, List<Object> diags)
            throws IOException {
        Members.Member m = c.m();
        JkBuild b = m.build();
        Ask ask = Ask.of(verb);
        String prefix = Planner.prefix(m);
        BuildLayout layout = BuildLayout.of(m.dir(), b);
        // Named as the planner names the jar: the version the request ships (Member.version).
        String stem = m.name() + "-" + m.version();
        List<Object> out = new ArrayList<>();
        String pomAction = pom(c, prefix, stem, out);

        // The library pair (PackagingKeys.libraryArtifacts): a module with main sources and no
        // [application]; `sources = "always"` forces it. javadoc when the manifest opts in, or
        // when the verb asks for docs (publish) and the manifest left it to the verb.
        boolean library = PackagingKeys.libraryArtifacts(b, m.dir());
        JavadocMode docMode = b.project().javadocMode();
        // The sources jar of a library comes with every build, as jk's (PackagingKeys); `sources =
        // "always"` forces it for an application too. On jk's tree its 62 jars on the shared javac
        // worker cost the cold build 27 MiB at the median of three A/B runs (e2e/BENCH.md, "After
        // wave A, integrated").
        boolean sources = library || b.project().sourcesMode() == SourcesMode.ALWAYS;
        boolean javadoc = library && (docMode.enabled() || (ask.docs() && docMode.whenAsked()));
        if (ask.publish() && !library && b.project().sourcesMode() != SourcesMode.ALWAYS) sources = false;
        List<Path> roots = PlannerTails.sourceJarRoots(b, m.dir(), m.simpleLayout());
        String sourcesAction = sources ? sourcesJar(c, prefix, stem, roots, out) : null;
        String javadocAction = javadoc ? javadocJar(c, prefix, stem, roots, docMode, out) : null;
        libDirArchive(c, prefix, stem, out);
        jlink(c, prefix, stem, layout, out);
        AotCaches.plan(c, prefix, request, diags, out);
        // A native image only for `jk native`, for a member with a [java.native] table (or
        // `[java.application] native-image`): it takes minutes and gigabytes, so no other verb plans
        // one, even where jk's `enabled = "always"` put it in every build.
        String missingStep = ask.nativeImage() && b.nativeMode() != JkBuild.NativeMode.DISABLED
                ? PluginShapes.nativeImageStep(b, m.dir())
                : null;
        String ownNative = ask.nativeImage() ? PluginShapes.ownNativeImage(b, m.dir()) : null;
        if (ownNative != null) {
            // A framework that computes its own native-image invocation (Quarkus: its augmentation
            // for the closed world writes the runner jar and the argument list): a plain image of
            // the classpath would not be the application, so none is planned, and the job fails.
            diags.add(J.obj(
                    "severity", "error",
                    "code", "java:unsupported",
                    "message",
                            m.name() + ": not built: the native image of a [" + ownNative + "] application is the"
                                    + " framework's own (its augmentation's native sources), which the Java pack"
                                    + " does not run yet"));
        } else if (missingStep != null) {
            // A step that contributes classes is not run yet (Plugins.unsupported), so its output is
            // never there: an image without it takes minutes to link and cannot start.
            diags.add(J.obj(
                    "severity", "error",
                    "code", "java:unsupported",
                    "message",
                            m.name() + ": no native image: it cannot start without the output of the " + missingStep
                                    + " step, which the Java pack does not run yet; jk image ships the application"
                                    + " on a JVM"));
        } else if (ask.nativeImage()
                && b.nativeMode() != JkBuild.NativeMode.DISABLED
                && !c.mainClass().isEmpty()
                && !JvmModules.refused(m, "native image", diags)) {
            nativeImage(c, prefix, layout, request, diags, out);
        }

        if (!ask.install() && !ask.publish()) return out;
        List<Object> ship = new ArrayList<>();
        ship.add(J.obj("role", "jar", "action", c.jar(), "output", "jar"));
        ship.add(J.obj("role", "pom", "action", pomAction, "output", "pom"));
        if (sourcesAction != null) ship.add(J.obj("role", "sources", "action", sourcesAction, "output", "jar"));
        if (javadocAction != null) ship.add(J.obj("role", "javadoc", "action", javadocAction, "output", "jar"));
        ship.addAll(c.testGates());
        PomMetadata meta = b.pomMetadata();
        if (meta.skip()) {
            diags.add(J.obj(
                    "severity", "info",
                    "code", "java:publish-skip",
                    "message",
                            m.name() + ": [publish] skip = true; not " + (ask.install() ? "installed" : "published")));
            return out;
        }
        List<String> refused = unshippable(m.name(), c.shipped(), c.skippedSiblings(), verb);
        if (!refused.isEmpty()) {
            for (String message : refused) diags.add(J.obj("severity", "error", "message", message));
            return out;
        }
        Map<String, Object> coord = J.obj("group", m.group(), "name", m.name(), "version", m.version());
        if (ask.install()) out.add(install(c, prefix, coord, ship));
        if (ask.publish()) publish(c, prefix, stem, meta, coord, ship, request, diags, out);
        return out;
    }

    /**
     * Why member {@code name} cannot be shipped by {@code verb}: one line for each sibling its
     * export, main or runtime edges name ({@code shipped}, the model its POM is written from) that
     * {@code [publish] skip = true} keeps out ({@code skipped}, {@code group:artifact} to name). A
     * consumer resolving its POM would look for an artifact never installed or published. A test
     * or provided edge is no consumer's to resolve.
     */
    static List<String> unshippable(String name, JkBuild shipped, Map<String, String> skipped, String verb) {
        if (skipped.isEmpty()) return List.of();
        Set<String> named = new TreeSet<>();
        for (Scope scope : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)) {
            for (Dependency d : shipped.dependencies().of(scope)) {
                String other = skipped.get(d.module());
                if (other != null) named.add(other);
            }
        }
        List<String> out = new ArrayList<>();
        for (String other : named) {
            out.add(name + " depends on " + other + ", which [publish] skip keeps out of jk " + verb
                    + ", so nothing that uses " + name + " could resolve it; remove skip from " + other
                    + "'s jk.toml, or make " + other + " a [java.test-dependencies] entry of " + name);
        }
        return out;
    }

    /** The POM rendered from the member's model, its action added to {@code out}; returns the action's id. */
    private static String pom(Context c, String prefix, String stem, List<Object> out) {
        Members.Member m = c.m();
        // The POM: jk's sidecar beside the jar (planned by the jar in a jk workspace), else rendered
        // here from the member's model and its lock: pins, the runtime closure as managed versions,
        // BOMs as imports (PublishablePom).
        String pomAction = prefix + "java:pom";
        String pom = pom(c.shipped(), c.r(), c.siblingCoordinates());
        out.add(J.obj(
                "id", pomAction,
                "member", m.id(),
                "kind", KIND_PACKAGE,
                "label", "pom",
                "stage", "package",
                "inputs", J.list(),
                "outputs", J.list(J.obj("name", "pom", "path", stem + ".pom", "kind", "file")),
                "key", key(c.code(), "op", "pom", "pom", Hashing.sha256Hex(pom)),
                "run", worker(J.obj("op", "write", "text", pom))));
        return pomAction;
    }

    /** The sources jar over {@code roots} (those under the member), added to {@code out}; returns its id. */
    private static String sourcesJar(Context c, String prefix, String stem, List<Path> roots, List<Object> out) {
        Members.Member m = c.m();
        String sourcesAction;
        sourcesAction = prefix + "java:sources";
        List<Object> ins = new ArrayList<>();
        List<String> rel = new ArrayList<>();
        for (Path root : roots) {
            String r = relative(m.dir(), root);
            if (r == null) continue; // outside the member: jkd takes inputs under it only
            rel.add(r);
            ins.add(J.obj("role", "source", "glob", r.isEmpty() ? "**" : r + "/**"));
        }
        out.add(J.obj(
                "id",
                sourcesAction,
                "member",
                m.id(),
                "kind",
                KIND_PACKAGE,
                "label",
                "sources jar",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "jar", "path", stem + "-sources.jar", "kind", "file")),
                "key",
                key(c.code(), "op", "sources", "roots", String.join(",", rel)),
                "run",
                worker(J.obj("op", "sources", "roots", absolute(roots)))));
        return sourcesAction;
    }

    /** The javadoc jar of the main sources against the compile classpath, added to {@code out}; returns its id. */
    private static String javadocJar(
            Context c, String prefix, String stem, List<Path> roots, JavadocMode docMode, List<Object> out) {
        Members.Member m = c.m();
        JkBuild b = m.build();
        String javadocAction;
        javadocAction = prefix + "java:javadoc";
        List<Object> ins = new ArrayList<>();
        ins.addAll(MemberActions.mainSourceInputs(m));
        ins.add(J.obj("role", "classes", "action", c.compile(), "output", "classes"));
        // The siblings' classes the main compile read: a member's javadoc resolves its types too.
        ins.addAll(c.siblingClasspath());
        Planner.addPackages(ins, c.r().compileMain(), "classpath");
        List<String> options = JavadocTool.options(
                docMode,
                m.release(),
                b.javac().sourceTarget()
                        ? JavacLevel.againstJdk(m.release(), b.javac().args())
                        : b.javac().args());
        out.add(J.obj(
                "id",
                javadocAction,
                "member",
                m.id(),
                "kind",
                KIND_PACKAGE,
                "label",
                "javadoc",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "jar", "path", stem + "-javadoc.jar", "kind", "file")),
                "toolchain",
                c.jdk().toolchain(),
                "toolchainExact",
                true,
                "key",
                key(c.code(), "op", "javadoc", "options", String.join("\u0000", options)),
                "run",
                worker(J.obj(
                        "op",
                        "javadoc",
                        "javaHome",
                        c.jdk().home(),
                        "roots",
                        absolute(roots),
                        // The sources the main compile takes from each root ([build] include-src,
                        // exclude-src: JavaSources), and none a [multi-release] entry compiles.
                        "include",
                        b.build().sourceGlobs().include().isEmpty()
                                ? null
                                : new ArrayList<Object>(b.build().sourceGlobs().include()),
                        "exclude",
                        b.build().sourceGlobs().exclude().isEmpty()
                                ? null
                                : new ArrayList<Object>(b.build().sourceGlobs().exclude()),
                        // A module descriptor a [multi-release] entry compiles is not the main sources'.
                        "skip",
                        MemberActions.versionedDescriptor(m) == null
                                ? null
                                : J.list(m.dir()
                                        .resolve(MemberActions.versionedDescriptor(m))
                                        .normalize()
                                        .toString()),
                        "options",
                        options,
                        "strict",
                        docMode == JavadocMode.STRICT))));
        return javadocAction;
    }

    private static void libDirArchive(Context c, String prefix, String stem, List<Object> out) {
        Members.Member m = c.m();
        JkBuild.Application app = m.build().application();
        // The lib-dir layout's archive (jk's PlannerArchive): the runnable jar and its lib/ under
        // <artifact>-<version>/, a zip at jk's fixed time.
        if (app != null && app.libDir() != null) {
            out.add(J.obj(
                    "id", prefix + "java:lib-dir-archive",
                    "member", m.id(),
                    "kind", KIND_PACKAGE,
                    "label", "lib-dir archive",
                    "stage", "package",
                    "inputs",
                            J.list(
                                    J.obj("role", "jar", "action", prefix + "java:lib-dir", "output", "jar"),
                                    J.obj("role", "lib", "action", prefix + "java:lib-dir", "output", "lib")),
                    "outputs", J.list(J.obj("name", "archive", "path", stem + ".zip", "kind", "file")),
                    "key",
                            key(
                                    c.code(),
                                    "op",
                                    "lib-dir-archive",
                                    "dir",
                                    app.libDir().dir()),
                    "run",
                            worker(J.obj(
                                    "op",
                                    "lib-dir-archive",
                                    "top",
                                    stem,
                                    "jarName",
                                    m.name() + ".jar",
                                    "dir",
                                    app.libDir().dir()))));
        }
    }

    private static void jlink(Context c, String prefix, String stem, BuildLayout layout, List<Object> out) {
        Members.Member m = c.m();
        // The jlink runtime image (jk's JlinkImage: the linked JDK modules jdeps finds, the app
        // and its libs, bin/start, an AOT cache trained by starting it) and its archive. It holds
        // the JDK itself, so it is keyed on the exact install.
        Jlink jlink = m.build().build().jlink();
        if (jlink == null) return;
        String jlinkArchive = stem + "-" + ReleasePlatform.current() + (Os.isWindows() ? ".zip" : ".tar.gz");
        String image = layout.jlinkImage().getFileName().toString();
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "jar", "action", c.jar(), "output", "jar"));
        ins.addAll(c.runtimeDeps());
        out.add(J.obj(
                "id",
                prefix + "java:jlink",
                "member",
                m.id(),
                "kind",
                KIND_PACKAGE,
                "label",
                "jlink image",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                // Every file of the image carries JlinkImage.STAMP, which its AOT cache checks: the
                // restore keeps the times (keepTimes, in one archive), so a cached image starts
                // on its cache.
                J.list(J.obj("name", "image", "path", image, "kind", "dir", "store", "packed", "keepTimes", true)),
                "toolchain",
                c.jdk().toolchain(),
                "toolchainExact",
                true,
                "key",
                key(c.code(), "op", "jlink", "main", c.mainClass(), "config", String.valueOf(jlink)),
                "jobEnv",
                true,
                // jdeps, jlink and the image's training start are processes of their own: jkd
                // leases them for the execution (worker/lease's ledger), apart from the worker.
                "cost",
                J.obj("childBytes", JLINK_CHILD_BYTES),
                "run",
                worker(J.obj(
                        "op", "jlink",
                        "javaHome", c.jdk().home(),
                        "release", m.release(),
                        "appName", layout.artifact(),
                        "mainClass", c.mainClass(),
                        "modules", jlink.modules(),
                        "stripDebug", jlink.stripDebug(),
                        "aotCache", jlink.aotCache().name(),
                        "jvmArgs", jlink.jvmArgs(),
                        "args", jlink.args(),
                        "startTimeoutSeconds", jlink.startTimeoutSeconds(),
                        "testStart", jlink.testStart(),
                        "trainingEnv", new LinkedHashMap<String, Object>(jlink.trainingEnv())))));
        out.add(J.obj(
                "id", prefix + "java:jlink-archive",
                "member", m.id(),
                "kind", KIND_PACKAGE,
                "label", "jlink archive",
                "stage", "package",
                "inputs", J.list(J.obj("role", "image", "action", prefix + "java:jlink", "output", "image")),
                "outputs", J.list(J.obj("name", "archive", "path", jlinkArchive, "kind", "file")),
                "key", key(c.code(), "op", "jlink-archive"),
                "run", worker(J.obj("op", "jlink-archive", "top", stem))));
    }

    /** The native image of the main class, with GraalVM's reachability metadata for its packages. */
    static void nativeImage(
            Context c,
            String prefix,
            BuildLayout layout,
            Map<String, Object> request,
            List<Object> diags,
            List<Object> out)
            throws IOException {
        Members.Member m = c.m();
        JkBuild b = m.build();
        NativeTool.Found tool;
        try {
            tool = NativeTool.find(Path.of(c.jdk().home()), c.env(), c.reads());
        } catch (IOException none) {
            diags.add(J.obj(
                    "severity", "error",
                    "code", "java:native",
                    "message", m.name() + ": " + none.getMessage()));
            return;
        }
        JkBuild.NativeConfig nc = b.nativeConfigOpt().orElse(null);
        String exe = layout.nativeBinary().getFileName().toString();
        List<Object> ins = new ArrayList<>();
        ins.add(c.onClasspath("jar"));
        ins.addAll(c.runtimeDeps());
        // GraalVM's reachability metadata for the runtime packages, ahead of the plugins' and the
        // [native] args.
        Reachability.Planned reach = Reachability.plan(
                c, nativeArgs(m, nc), J.bool(request, "offline") || Resolutions.offlineByEnv(), diags);
        List<String> args = reach.args();
        String main = nc != null && nc.mainClass() != null ? nc.mainClass() : c.mainClass();
        List<Object> resourceJars =
                PluginContributions.nativeApplicationResources(b, m.dir()) ? ownJars(c.runtimeDeps()) : J.list();
        out.add(J.obj(
                "id",
                prefix + "java:native",
                "member",
                m.id(),
                "kind",
                KIND_PACKAGE,
                "label",
                "native image",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "binary", "path", exe, "kind", "file")),
                "toolchain",
                c.jdk().toolchain(),
                "toolchainExact",
                true,
                "key",
                key(
                        c.code(),
                        "op",
                        "native",
                        "main",
                        main,
                        "args",
                        String.join("\u0000", args),
                        "resourceJars",
                        resourceJars.toString(),
                        "metadata",
                        reach.digest(),
                        "graal",
                        tool.identity()),
                // native-image is a process of its own (2.9 GiB resident linking jk's CLI): jkd
                // leases it for the execution as cost.childBytes, apart from the worker.
                "cost",
                J.obj(
                        "childBytes",
                        NATIVE_CHILD_BYTES,
                        "threads",
                        Math.max(1, Runtime.getRuntime().availableProcessors() / 2)),
                "run",
                worker(J.obj(
                        "op",
                        "native",
                        "launcher",
                        tool.launcher().toString(),
                        "mainClass",
                        main,
                        "args",
                        args,
                        "resourceJars",
                        resourceJars))));
    }

    /**
     * Where the application's own jars stand on the image's class path: the member's first, then
     * the siblings among {@code runtimeDeps}, which are the ones another action builds.
     */
    static List<Object> ownJars(List<Object> runtimeDeps) {
        List<Object> out = J.list(0);
        for (int i = 0; i < runtimeDeps.size(); i++) {
            if (runtimeDeps.get(i) instanceof Map<?, ?> in && in.get("action") != null) out.add(i + 1);
        }
        return out;
    }

    /**
     * The arguments {@code m}'s image takes: what its active plugins' frameworks need ({@code
     * [[contribute.native-args]]}, what the framework's own build plugin passes), then {@code
     * [java.native] args}, so the manifest's win.
     */
    static List<String> nativeArgs(Members.Member m, JkBuild.@Nullable NativeConfig nc) {
        Plugins.bundled();
        List<String> args = new ArrayList<>(PluginContributions.nativeArgs(m.build(), m.dir()));
        if (nc != null) args.addAll(nc.args());
        return args;
    }

    /** The install into this machine's Maven repository: never cached, it writes outside the build. */
    private static Map<String, Object> install(Context c, String prefix, Map<String, Object> coord, List<Object> ship) {
        Members.Member m = c.m();
        Path m2 = M2Dirs.localRepository();
        return J.obj(
                "id",
                prefix + "java:install",
                "member",
                m.id(),
                "kind",
                KIND_INSTALL,
                "label",
                "install " + m.group() + ":" + m.name() + ":" + m.version(),
                "stage",
                "publish",
                "inputs",
                ship,
                "outputs",
                J.list(),
                "key",
                key(c.code(), "op", "install", "m2", m2.toString()),
                "cacheable",
                false,
                "run",
                worker(J.obj("op", "install", "coordinate", coord, "m2", m2.toString())));
    }

    /**
     * The publish to the member's target, after its SBOM and provenance; a target that refuses (or
     * a snapshot without {@code allowSnapshot}) is a diagnostic instead.
     */
    private static void publish(
            Context c,
            String prefix,
            String stem,
            PomMetadata meta,
            Map<String, Object> coord,
            List<Object> ship,
            Map<String, Object> request,
            List<Object> diags,
            List<Object> out)
            throws IOException {
        Members.Member m = c.m();
        Map<String, Object> pub = J.map(request, "publish");
        Target t = target(m, meta, J.str(pub, "repository"), J.bool(pub, "dryRun"));
        if (t.refusal() != null) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:publish",
                    "message",
                    m.name() + ": " + t.refusal(),
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            return;
        }
        if (m.version().endsWith("-SNAPSHOT") && !J.bool(pub, "allowSnapshot")) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:publish",
                    "message",
                    m.name() + ": " + m.version() + " is a snapshot; pass --allow-snapshot to publish it",
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            return;
        }
        // The SBOM and provenance beside the jar (ShipEvidence), as jk's Publisher.
        Map<String, Object> provenance = ShipEvidence.plan(c, meta.sbom(), meta.provenance(), out, ship, stem);
        List<Object> outs = new ArrayList<>();
        if (t.central()) outs.add(J.obj("name", "bundle", "path", "publish/" + stem + "-bundle.zip", "kind", "file"));
        out.add(J.obj(
                "id",
                prefix + "java:publish",
                "member",
                m.id(),
                "kind",
                KIND_PUBLISH,
                "label",
                "publish " + m.group() + ":" + m.name() + ":" + m.version()
                        + (t.url() == null ? "" : " to " + (t.central() ? RepositorySpec.CENTRAL : t.url())),
                "stage",
                "publish",
                "inputs",
                ship,
                "outputs",
                outs,
                "key",
                key(c.code(), "op", "publish"),
                "cacheable",
                false,
                // The signing key's passphrase is the caller's JK_GPG_PASSPHRASE, as under jk: the one
                // of jk's own secrets jkd leaves in this step's jobEnv, and only for a publish.
                "jobEnv",
                true,
                "secrets",
                J.list("JK_GPG_PASSPHRASE"),
                "run",
                worker(J.obj(
                        "op",
                        "publish",
                        "coordinate",
                        coord,
                        "url",
                        t.url() == null ? null : t.url().toString(),
                        "realm",
                        t.realm(),
                        ShipOps.SPEC_PORTAL,
                        t.central(),
                        "dryRun",
                        J.bool(pub, "dryRun"),
                        "sign",
                        meta.sign(),
                        "keyFile",
                        t.keyFile() == null ? null : t.keyFile().toString(),
                        "hold",
                        meta.hold(),
                        "provenance",
                        provenance))));
    }

    /**
     * The runtime packages the lib directory ships: {@code deps} less what {@code [java.application]
     * lib-exclude} names (an artifact, {@code group:artifact} or {@code group:*}, as jk's {@code
     * LibDirLayout}); siblings' jars always ship.
     */
    static List<Object> libDirDeps(List<Object> deps, LibDir cfg) {
        if (cfg.exclude().isEmpty()) return deps;
        List<Object> out = new ArrayList<>();
        for (Object o : deps) {
            if (o instanceof Map<?, ?> d && d.get("package") instanceof String id && id.startsWith("maven:")) {
                String[] ga = id.substring("maven:".length()).split(":");
                if (ga.length >= 2 && cfg.excludes(ga[0], ga[1])) continue;
            }
            out.add(o);
        }
        return out;
    }

    /**
     * A member's POM: jk's install POM over its shipped model ({@link Members#shipped}: workspace
     * catalog and sibling edges resolved, qualified as the request ships it) and the lock in hand.
     */
    static String pom(JkBuild shipped, Resolutions.Resolved r, Set<String> siblingCoordinates) {
        return new String(InstallPlans.renderedPomBytes(shipped, r.lock(), siblingCoordinates), StandardCharsets.UTF_8);
    }

    /** Where a publish goes, the login's realm, and the signing key; or why it cannot go. */
    record Target(
            @Nullable URI url,
            @Nullable String realm,
            boolean central,
            @Nullable Path keyFile,
            @Nullable String refusal) {
        static Target refused(String why) {
            return new Target(null, null, false, null, why);
        }
    }

    /**
     * jk's publish target ({@code PublishTarget.resolve}): {@code --repository}, else {@code
     * [java.publish] repository}: {@code central} (the Portal), a URL, or a {@code
     * [java.repositories]} entry's {@code publish-url}, else its {@code url}. The realm jkd finds the
     * login by is the repository's name ({@code central} for the Portal). A dry run may name no
     * repository; Central needs every file signed.
     */
    static Target target(Members.Member m, PomMetadata meta, @Nullable String override, boolean dryRun) {
        String repository = override != null && !override.isBlank() ? override : meta.repository();
        String source = override != null && !override.isBlank() ? "--repository" : "[java.publish] repository";
        // The member's repositories as jk's model read them ([java.repositories], with root
        // inheritance in a jk workspace).
        List<RepositorySpec> repos = m.build().repositories();
        boolean central = false;
        URI url = null;
        String realm = null;
        if (repository != null && !repository.isBlank()) {
            if (repository.equals(RepositorySpec.CENTRAL)) {
                central = true;
                String portal = ProcessEnv.get(PORTAL_ENV);
                url = portal == null || portal.isBlank() ? CENTRAL_PORTAL : URI.create(portal);
                realm = RepositorySpec.CENTRAL;
            } else if (repository.contains("://")) {
                url = URI.create(repository);
                for (RepositorySpec r : repos) {
                    if (under(repository, r.url().toString())
                            || (r.publishUrl() != null
                                    && under(repository, r.publishUrl().toString()))) realm = r.name();
                }
            } else {
                RepositorySpec named = null;
                for (RepositorySpec r : repos) {
                    if (r.name().equals(repository)) named = r;
                }
                if (named == null) {
                    return Target.refused(source + " `" + repository
                            + "` is not `central`, a URL or declared under [java.repositories]");
                }
                url = named.publishTarget();
                realm = named.name();
            }
        } else if (!dryRun) {
            return Target.refused("no repository to publish to; set [java.publish] repository in jk.toml"
                    + " or pass --repository <name|url>");
        }
        Path keyFile = null;
        if (meta.sign() && meta.keyFile() != null && !meta.keyFile().isEmpty()) {
            String configured = meta.keyFile();
            Path home = Path.of(System.getProperty("user.home", "."));
            keyFile = configured.startsWith("~/")
                    ? home.resolve(configured.substring(2))
                    : m.dir().resolve(configured).normalize();
            if (!Files.isRegularFile(keyFile)) {
                return Target.refused("[publish] key-file " + configured + " is not a file");
            }
        }
        if (central) {
            if (!meta.sign()) {
                return Target.refused("Maven Central needs every file signed; remove `sign = false` from [publish]"
                        + " and set key-file");
            }
            if (keyFile == null) {
                return Target.refused("Maven Central needs every file signed: set [publish] key-file to an armored"
                        + " secret key (its passphrase in JK_GPG_PASSPHRASE)");
            }
        }
        return new Target(url, realm, central, keyFile, null);
    }

    private static boolean under(String target, String base) {
        return target.equals(base) || target.startsWith(base.endsWith("/") ? base : base + "/");
    }

    private static @Nullable String relative(Path dir, Path root) {
        Path abs = root.isAbsolute() ? root.normalize() : dir.resolve(root).normalize();
        Path base = dir.toAbsolutePath().normalize();
        if (!abs.startsWith(base)) return null;
        return base.relativize(abs).toString().replace('\\', '/');
    }

    private static List<Object> absolute(List<Path> roots) {
        List<Object> out = new ArrayList<>();
        for (Path p : roots) out.add(p.toAbsolutePath().normalize().toString());
        return out;
    }

    private static Map<String, Object> worker(Map<String, Object> spec) {
        return J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec));
    }

    private static Map<String, Object> key(String code, @Nullable String... nameValues) {
        return Planner.key(code, nameValues);
    }
}
