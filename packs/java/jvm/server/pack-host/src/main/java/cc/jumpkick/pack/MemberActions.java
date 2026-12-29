// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.compile.JavacDefaults;
import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JavacLevel;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.SourceFilter;
import cc.jumpkick.layout.UnreadableDirectory;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.runtime.base.CompileToolchain;
import cc.jumpkick.runtime.base.KspResolver;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.function.UnaryOperator;
import org.jspecify.annotations.Nullable;

/**
 * One member's actions, in plan order: its plugin steps and the main compile (with a Kotlin,
 * Groovy or Scala compile ahead of or in place of javac), what it packages ({@link
 * PackageActions}), the test-fixtures compile, the test compile, and its test runs ({@link
 * CaseLaunches}). {@code toolchain} is the member's JDK, which names every compile and jar
 * softly; {@code jdk} the one its program and plugin workers run on, {@code testJdk} the one its
 * tests run on (the member's own), each named exactly.
 */
final class MemberActions {

    /**
     * What every member of one plan request shares: the host's model, the sibling graph, the
     * request's selection, and how many of its members run their tests ({@code testWidth}).
     */
    record Seams(
            Members members,
            Resolutions resolutions,
            SiblingGraph graph,
            String code,
            Planner.Picked picked,
            List<Object> diags,
            List<Map<String, Object>> upstream,
            int testWidth,
            boolean judged) {}

    final Seams seams;
    final Members.Member m;
    final Resolutions.Resolved r;
    final String toolchain;
    final Planner.Jdk jdk;
    /** The JDK of the compiles above this host's level ({@link CompilePools}): the member's, or a newer one. */
    private final Planner.Jdk newest;

    final Planner.Jdk testJdk;
    final Planner.Want want;
    final @Nullable Profile profile;
    final JkBuild b;
    final Planner.Layout l;
    final String prefix;
    final String code;
    final String compile;
    /**
     * The action whose {@code classes} output the member runs and ships from: a plugin step that
     * replaces the compiled classes ({@link ClassesTransform}) when one is planned, else {@link
     * #compile}.
     */
    String classes;

    final String compileFixtures;
    final String compileTest;
    final List<Object> diags;
    /** What plugin steps generate for the test compile alone (test protos), from {@link #pluginSteps}. */
    private final List<Object> testGenerated = new ArrayList<>();

    /** Where those lie below the member's outputs. */
    private final List<Object> testGeneratedDirs = new ArrayList<>();

    /** The directories of the suites the selection compiles beside the default one ({@link #allSuiteRoots}). */
    List<String> suiteRoots = List.of();

    /** Those the test compile takes Kotlin, Groovy and Scala from ({@link #suiteLanguages}). */
    private List<String> suiteLanguages = List.of();

    /** What the member's plugin steps hand every test JVM ({@link Plugins#ROLE_TEST_JVM_ARGS} inputs). */
    final List<Object> testJvmInputs = new ArrayList<>();

    /** The tools of the steps those inputs come from. */
    StepJvmArgs.Tools testJvmTools = new StepJvmArgs.Tools();

    /** Whether a plugin step asks for the member's tests in one JVM (Quarkus's test application). */
    boolean oneTestJvm;

    /** The jars the member's carried plugins provide to its compiles and test JVMs ({@link PluginProvided}). */
    PluginProvided.Jars provided = PluginProvided.Jars.NONE;

    MemberActions(
            Seams seams,
            Members.Member m,
            Resolutions.Resolved r,
            String toolchain,
            Planner.Jdk jdk,
            Planner.Jdk newest,
            Planner.Jdk testJdk,
            Planner.Want want,
            @Nullable Profile profile) {
        this.seams = seams;
        this.m = m;
        this.r = r;
        this.toolchain = toolchain;
        this.jdk = jdk;
        this.newest = newest;
        this.testJdk = testJdk;
        this.want = want;
        this.profile = profile;
        this.b = m.build();
        this.l = Planner.Layout.of(m);
        this.prefix = Planner.prefix(m);
        this.code = seams.code();
        this.compile = prefix + "java:compile";
        this.classes = compile;
        this.compileFixtures = prefix + "java:compile-fixtures";
        this.compileTest = prefix + "java:compile-test";
        this.diags = seams.diags();
    }

    /** The JDK a compile of {@code level} reads and, above this host's level, runs on. */
    private Planner.Jdk jdk(int level) {
        return CompilePools.above(level) ? newest : jdk;
    }

    /** The toolchain a compile of {@code level} names. */
    private String toolchain(int level) {
        return CompilePools.above(level) ? newest.toolchain() : toolchain;
    }

    /** The javac arguments of the main and the test compiles, and whether build plugins are on. */
    private record JavacArgs(List<String> main, List<String> test, boolean plugged) {}

    List<Object> plan() throws IOException {
        JavacConfig javac = b.javac();
        int release = m.release();
        int testRelease = javac.testRelease(release);
        JavacArgs args = javacArgs(javac);
        // [java.javac] source-target: -source/-target against the build JDK, as Maven's <source>/<target>.
        if (javac.sourceTarget()) {
            args = new JavacArgs(
                    JavacLevel.againstJdk(release, args.main()),
                    JavacLevel.againstJdk(testRelease, args.test()),
                    args.plugged());
        }
        List<Object> out = new ArrayList<>();
        // The suite directories beside the default suite's that the selection compiles (jk's
        // TestSuites.compiled); none for the default suite alone.
        List<String> javaSuites = want.tests() ? extraSuiteRoots(m) : List.of();
        suiteRoots = want.tests() ? allSuiteRoots(m) : List.of();
        suiteLanguages = suiteLanguages(suiteRoots);
        boolean testsHere = want.tests() && compilesTests(m, javaSuites, suiteLanguages);
        if (want.tests()) sayUncompiledTests(javaSuites);
        boolean fixtures = want.tests() && hasFixtures(m);
        if (want.tests() && !fixtures) missingFixtures();
        // A module without main sources still compiles (to an empty tree) when a sibling or its
        // own tests read its classes; it is cheap and keeps every edge uniform.
        Plugins.Packaging packaging = compileMain(args, release, out);

        if (want.jar()) PackageActions.jar(this, packaging, out);
        PackageActions.program(this, packaging, out);

        if (!want.tests()) return out;
        // Tests that declare a module compile, as they run, against the siblings' jars: a module
        // whose descriptor is a multi-release entry is one only inside its jar (TestModules).
        boolean modular = l.modularTests(m);
        List<Planner.SiblingOutput> testSiblings =
                withCompiledTests(seams.graph().siblings(m, ClasspathResolver.COMPILE_TEST, modular, modular));
        if (fixtures) compileFixtures(args.main(), release, testSiblings, out);
        if (!testsHere) return out;
        compileTests(args.test(), testRelease, javaSuites, fixtures, testSiblings, out);
        if (!want.runTests()) return out;
        CaseLaunches.plan(this, fixtures, out);
        return out;
    }

    private JavacArgs javacArgs(JavacConfig javac) {
        // The active profile's javac arguments, then the member's own.
        List<String> profiled = profile == null ? List.of() : profile.javacArgs();
        List<String> mainArgs = Planner.javacOptions(profiled, javac);
        // What the module's carried plugins add to javac ([[contribute.compiler-args]]: Spring
        // Boot's -parameters).
        boolean plugged = Plugins.anyActive(b, m.dir());
        if (plugged) {
            mainArgs = new ArrayList<>(mainArgs);
            for (String a : PluginContributions.javacArgs(
                    b, m.dir(), r.lock().on(LockView.TEST).modules())) {
                if (!mainArgs.contains(a)) mainArgs.add(a);
            }
        }
        return new JavacArgs(
                withDefaults(mainArgs), withDefaults(Planner.javacOptions(profiled, javac.forTests())), plugged);
    }

    /** {@code args}, all a compile has beside jk's own, after jk's defaults: what those are depends on them. */
    private List<String> withDefaults(List<String> args) {
        return JavacDefaults.effectiveArgs(b.build().lint(), b.build().debug(), args);
    }

    /**
     * The output of a compile that holds the sources annotation processors generated in it, absent
     * when they generated none: the guard reads what the build generated from it ({@link
     * Quality#generated}), a failed test's location its file ({@link TestSites}).
     */
    static final String PROCESSED = "processed-sources";

    private static Map<String, Object> processed(String path) {
        return J.obj("name", PROCESSED, "path", path, "kind", "dir", "optional", true);
    }

    /** The directories of sources the build generates for the test compile, below the member's outputs. */
    List<Object> generatedTestSources() {
        List<Object> out = new ArrayList<>(testGeneratedDirs);
        out.add(PROCESSED_TESTS);
        return out;
    }

    private static final String PROCESSED_TESTS = "processed-test-sources";

    static final String MODULE_INFO = "module-info.java";

    /** The input role of a {@code [java.multi-release]} entry's sources: {@code versions-<release>}. */
    static String versionsRole(int release) {
        return "versions-" + release;
    }

    /**
     * The main roots' Java as inputs ({@link JavaSources}: the declared {@code [java.build]
     * include-src} and {@code exclude-src} applied), less a main root's {@code module-info.java}
     * when a {@code [java.multi-release]} entry compiles it (its root is that main one, and its includes,
     * if any, take the descriptor). The descriptor is then that entry's, in {@code
     * META-INF/versions/}, as guava's POM excludes it from its default compile; the main compile
     * and the javadoc leave it out.
     */
    static List<Map<String, Object>> mainSourceInputs(Members.Member m) {
        String descriptor = versionedDescriptor(m);
        SourceFilter filter = SourceFilter.of(m.build().build(), false);
        List<Map<String, Object>> out = new ArrayList<>();
        for (String root : Planner.Layout.of(m).mainJava()) {
            out.addAll(
                    JavaSources.inputs("source", root, filter, descriptor == null ? List.of() : List.of(descriptor)));
        }
        return out;
    }

    /** A main root's {@code module-info.java}, member-relative, when a [java.multi-release] entry takes it ({@link #mainSourceInputs}); else null. */
    static @Nullable String versionedDescriptor(Members.Member m) {
        List<String> roots = Planner.Layout.of(m).mainJava();
        for (ReleaseSources e : m.build().build().multiRelease()) {
            boolean takes = e.include().isEmpty()
                    || e.include().stream()
                            .anyMatch(g -> FileSystems.getDefault()
                                    .getPathMatcher("glob:" + g)
                                    .matches(Path.of(MODULE_INFO)));
            if (!takes) continue;
            for (String src : e.src()) {
                for (String root : roots) {
                    if (Path.of(src).normalize().equals(Path.of(root))) return root + "/" + MODULE_INFO;
                }
            }
        }
        return null;
    }

    /** Where a module descriptor of the main classes may be: the main roots and the versioned ones. */
    private List<String> descriptorRoots() {
        List<String> out = new ArrayList<>(l.mainJava());
        for (ReleaseSources e : b.build().multiRelease()) out.addAll(e.src());
        return out;
    }

    /**
     * The member's {@code [java.multi-release]} entries, as the main compile's spec carries them (each
     * release, the {@code --release} it compiles at: its own raised to the module's, as jk's
     * PlannerVersions does), their sources added to {@code ins} under {@link #versionsRole}. The
     * compile writes each into {@code META-INF/versions/<release>/} of its classes, so the jar,
     * the tests and the siblings read them where a multi-release jar has them.
     */
    private List<Map<String, Object>> versions(int release, List<Object> ins) {
        List<Map<String, Object>> out = new ArrayList<>();
        for (ReleaseSources e : b.build().multiRelease()) {
            List<String> globs = e.include().isEmpty() ? List.of("**/*.java") : e.include();
            for (String root : e.src()) {
                String r = root.replace('\\', '/');
                while (r.endsWith("/")) r = r.substring(0, r.length() - 1);
                if (r.isEmpty() || r.equals(".") || r.startsWith("/") || r.startsWith("../") || r.contains("/../")) {
                    throw new Rpc.Failure(
                            Rpc.REQUEST_FAILED,
                            m.name() + ": [java.multi-release] " + e.release() + " names " + root
                                    + ", which is not a directory inside the module");
                }
                for (String g : globs) ins.add(J.obj("role", versionsRole(e.release()), "glob", r + "/" + g));
            }
            out.add(J.obj("release", e.release(), "compileRelease", Math.max(e.release(), release)));
        }
        return out;
    }

    /**
     * The main compile and what it reads (sources, resources, siblings' classes, packages,
     * processors), the plugin steps that generate sources for it and the compiles ahead of it,
     * added to {@code out}; the plugin packager of the main artifact, when one packages it.
     */
    private Plugins.@Nullable Packaging compileMain(JavacArgs args, int release, List<Object> out) throws IOException {
        List<Object> ins = new ArrayList<>();
        List<Map<String, Object>> versions = versions(release, ins);
        ins.addAll(0, mainSourceInputs(m));
        List<String> extraMain = new ArrayList<>(b.build().extraSrc());
        extraMain.addAll(PluginRoots.of(m, false));
        List<Object> outsideMain = extraSources("source", ins, extraMain, false);
        sayNoneTaken(l.mainJava(), extraMain, false);
        List<String> javaMain = new ArrayList<>(l.mainJava());
        javaMain.addAll(extraMain);
        for (ReleaseSources e : b.build().multiRelease()) javaMain.addAll(e.src());
        sayUncompiled(Part.MAIN, javaMain, List.of(), "src/main/", "[java.build] extra-src");
        Resources mainRes = Resources.main(m, l, BuildInfoFiles.of(m, seams.picked(), diags));
        mainRes.addInputs(ins);
        List<Object> siblingClasspath = new ArrayList<>();
        for (Planner.SiblingOutput s : seams.graph().siblings(m, ClasspathResolver.COMPILE_MAIN, false)) {
            Planner.classpath(ins, s.action(), s.output(), s.classes());
            siblingClasspath.add(J.obj("role", "classpath", "action", s.action(), "output", s.output()));
        }
        Planner.addPackages(ins, r.compileMain(), "classpath");
        processors(ins, r.processors(), false);
        frontEnds(ins);
        Plugins.Packaging packaging = pluginSteps(args.plugged(), siblingClasspath, ins, out);
        ins.addAll(provided.compile().inputs());
        SourceTemplates.plan(m, prefix, code, toolchain, ins, out);
        BuildLogic.plan(m, prefix, code, toolchain, seams.picked(), ins, out);
        // Kotlin, Groovy or Scala sources beside the Java (Langs): a compile ahead of javac, or a
        // joint Scala compile in its place.
        Langs.Tool scalaMain = langs(Part.MAIN, release, ins, null, out);
        String moduleVersion = Versions.moduleVersion(m, descriptorRoots(), args.main(), seams.picked());
        Map<String, Object> compileAction = J.obj(
                "id",
                compile,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                "compile",
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj(
                                "name",
                                "classes",
                                "path",
                                "classes",
                                "kind",
                                "dir",
                                "interface",
                                J.obj("from", "reported")),
                        J.obj("name", "diagnostics", "path", "compile-diagnostics.jsonl", "kind", "file"),
                        processed(PROCESSED),
                        GraphFacts.output("compile-graph.jsonl")),
                "toolchain",
                toolchain(CompilePools.newestMain(m)),
                "key",
                Planner.key(
                        code,
                        "release",
                        Integer.toString(release),
                        "args",
                        MiniJson.write(args.main()),
                        "discoverProcessors",
                        Boolean.toString(!r.declaredProcessors()),
                        Versions.MODULE_VERSION,
                        moduleVersion,
                        "resources",
                        mainRes.keyText(),
                        "versions",
                        versions.isEmpty() ? null : MiniJson.write(new ArrayList<Object>(versions))),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                CompilePools.javac(CompilePools.newestMain(m)),
                                "spec",
                                mainRes.into(J.obj(
                                        "op",
                                        "compile",
                                        "release",
                                        release,
                                        "args",
                                        new ArrayList<Object>(args.main()),
                                        Versions.MODULE_VERSION,
                                        moduleVersion,
                                        "discoverProcessors",
                                        !r.declaredProcessors(),
                                        "extraSources",
                                        outsideMain.isEmpty() ? null : outsideMain,
                                        PluginProvided.SPEC,
                                        provided.compile().spec(),
                                        "versions",
                                        versions.isEmpty() ? null : new ArrayList<Object>(versions))))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", Planner.DIAGNOSTICS_FORMAT), GraphFacts.REPORT),
                "cost",
                J.obj("weight", Weights.compileMain(m)),
                "state",
                true);
        if (scalaMain != null)
            Langs.scalaCompile(
                    compileAction,
                    m,
                    Part.MAIN,
                    languageRoots(Part.MAIN),
                    CompilePools.newestMain(m),
                    scalaMain,
                    seams.picked());
        out.add(compileAction);
        return packaging;
    }

    /** The input role of a front end's static files, which the compile lays below its classes. */
    static final String ROLE_ASSETS = "assets";

    /** Where a JVM member carries a front end's static files: Spring Boot and most servers serve classpath:static. */
    static final String ASSETS_ROOT = "static";

    /**
     * The static files of the front ends the member carries (its asset siblings, members of the
     * node pack), as compile inputs named for where they land below the classes. A front end that
     * builds no static files (a server of its own) is an error: the jar would claim a front end it
     * does not hold.
     */
    private void frontEnds(List<Object> ins) {
        for (String sib : m.assetSiblings()) {
            boolean found = false;
            boolean server = false;
            for (Map<String, Object> u : seams.upstream()) {
                if (!sib.equals(J.str(u, "member"))) continue;
                if (ASSETS_ROOT.equals(J.str(u, "output"))) {
                    ins.add(J.obj(
                            "role",
                            ROLE_ASSETS,
                            "name",
                            ASSETS_ROOT,
                            "action",
                            J.str(u, "action"),
                            "output",
                            ASSETS_ROOT));
                    found = true;
                } else if ("server".equals(J.str(u, "output"))) {
                    server = true;
                }
            }
            if (found) continue;
            seams.diags()
                    .add(J.obj(
                            "severity", "error",
                            "code", "java:front-end",
                            "message",
                                    m.name() + " depends on the front end " + sib + ", which "
                                            + (server
                                                    ? "builds a server of its own, not static files a JVM member can serve"
                                                    : "builds no static files (no build script, or not planned)")));
        }
    }

    /**
     * The steps of the jk build plugins the member's tables turn on ({@link Plugins}), added to
     * {@code out}, with the generated sources the compile reads added to {@code compileInputs} and
     * their errors and gaps to the diagnostics; the plugin's packager when one packages the jar.
     */
    private Plugins.@Nullable Packaging pluginSteps(
            boolean plugged, List<Object> siblingClasspath, List<Object> compileInputs, List<Object> out)
            throws IOException {
        Plugins.Planned steps;
        Plugins.Packaging packaging = null;
        try {
            if (plugged && want.jar()) {
                packaging = Plugins.packager(m, b, r, jdk.home(), seams.members(), repositories(), seams.picked());
            }
            steps = plugged
                    ? Plugins.plan(
                            m,
                            b,
                            r,
                            toolchain,
                            jdk.home(),
                            code,
                            seams.members(),
                            repositories(),
                            seams.picked(),
                            siblingClasspath,
                            want.tests(),
                            want.runTests(),
                            packaging != null,
                            new LintVerb.Checks(want.jar() && !want.program(), seams.judged()),
                            want.jar())
                    : Plugins.Planned.NONE;
            if (plugged) {
                try {
                    provided = PluginProvided.plan(
                            m, b, r, repositories(), seams.picked(), want.tests() && want.runTests());
                } catch (IOException | RuntimeException e) {
                    diags.add(diagnostic("error", "java:plugin", m.name() + ": " + e.getMessage()));
                }
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("planning " + m.name() + "'s plugin steps");
        }
        out.addAll(CheckBesideTests.locked(steps.actions(), want.tests() && want.runTests()));
        compileInputs.addAll(steps.compileInputs());
        testGenerated.addAll(steps.testCompileInputs());
        testGeneratedDirs.addAll(steps.testSourceDirs());
        testJvmInputs.addAll(steps.testJvmInputs());
        testJvmTools = steps.testJvmTools();
        oneTestJvm |= steps.oneTestJvm();
        if (steps.classesAction() != null) classes = steps.classesAction();
        for (String error : steps.errors()) {
            diags.add(diagnostic("error", "java:plugin", m.name() + ": " + error));
        }
        List<String> without = new ArrayList<>(steps.problems());
        if (!seams.picked().natives.contains(m.id())) without.addAll(steps.nativeOnly());
        for (String problem : without) {
            diags.add(diagnostic("warning", "java:unsupported", m.name() + ": built without " + problem));
        }
        return packaging;
    }

    private RepoGroup repositories() {
        return seams.resolutions().repositories(m);
    }

    /** A diagnostic about the member, located at its manifest. */
    Map<String, Object> diagnostic(String severity, String code, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                code,
                "message",
                message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }

    /**
     * compile-test-fixtures: main classes and the test compile classpath; the main [java.javac] plugins
     * (fixtures are production code for the suites that take them). Kotlin, Groovy and Scala fixtures
     * compile as the main sources of those languages do. Added to {@code out}.
     */
    private void compileFixtures(
            List<String> mainArgs, int release, List<Planner.SiblingOutput> testSiblings, List<Object> out)
            throws IOException {
        List<Object> ins = new ArrayList<>();
        FixtureRoots roots = Objects.requireNonNull(fixtureRoots(m), "fixtures planned without roots");
        String fixturesHome = roots.sources().endsWith("java")
                ? roots.sources().substring(0, roots.sources().length() - "java".length())
                : roots.sources() + "/";
        sayUncompiled(Part.FIXTURES, roots.java(), List.of(), fixturesHome, null);
        for (String root : roots.java()) ins.add(J.obj("role", "source", "glob", Planner.sourceGlob(root)));
        Resources resources = Resources.fixtures(roots);
        resources.addInputs(ins);
        Planner.classpath(ins, compile, "classes", true);
        for (Planner.SiblingOutput s : testSiblings) Planner.classpath(ins, s.action(), s.output(), s.classes());
        Planner.addPackages(ins, r.compileTest(), "classpath");
        processors(ins, r.processors(), false);
        Langs.Tool scala = langs(Part.FIXTURES, release, ins, compile, out);
        Map<String, Object> action = J.obj(
                "id",
                compileFixtures,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                "compile-fixtures",
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj(
                                "name",
                                "classes",
                                "path",
                                "test-fixtures",
                                "kind",
                                "dir",
                                "interface",
                                J.obj("from", "reported")),
                        J.obj("name", "diagnostics", "path", "compile-fixtures-diagnostics.jsonl", "kind", "file"),
                        GraphFacts.output("compile-fixtures-graph.jsonl")),
                "toolchain",
                toolchain(release),
                "key",
                Planner.key(
                        code,
                        "release",
                        Integer.toString(release),
                        "args",
                        MiniJson.write(mainArgs),
                        "discoverProcessors",
                        Boolean.toString(!r.declaredProcessors()),
                        "resources",
                        resources.keyText()),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                CompilePools.javac(release),
                                "spec",
                                resources.into(J.obj(
                                        "op",
                                        "compile",
                                        "release",
                                        release,
                                        "args",
                                        new ArrayList<Object>(mainArgs),
                                        "discoverProcessors",
                                        !r.declaredProcessors())))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", Planner.DIAGNOSTICS_FORMAT), GraphFacts.REPORT),
                "state",
                true);
        if (scala != null)
            Langs.scalaCompile(action, m, Part.FIXTURES, languageRoots(Part.FIXTURES), release, scala, seams.picked());
        out.add(action);
    }

    /** The test compile (and a Kotlin, Groovy or Scala test compile ahead of or in place of it), added to {@code out}. */
    private void compileTests(
            List<String> testArgs,
            int testRelease,
            List<String> javaSuites,
            boolean fixtures,
            List<Planner.SiblingOutput> testSiblings,
            List<Object> out)
            throws IOException {
        List<Object> ins = new ArrayList<>();
        SourceFilter testFilter = SourceFilter.of(b.build(), true);
        for (String root : l.testJava()) ins.addAll(JavaSources.inputs("source", root, testFilter));
        for (String root : javaSuites) ins.addAll(JavaSources.inputs("source", root, testFilter));
        ins.addAll(testGenerated);
        List<Object> outsideTest = extraSources("source", ins, b.build().testExtraSrc(), true);
        List<String> beside = new ArrayList<>(javaSuites);
        beside.addAll(b.build().testExtraSrc());
        sayNoneTaken(l.testJava(), beside, true);
        Resources testRes = Resources.test(m, l);
        testRes.addInputs(ins);
        Planner.classpath(ins, compile, "classes", true);
        for (Planner.SiblingOutput s : testSiblings) Planner.classpath(ins, s.action(), s.output(), s.classes());
        if (fixtures) Planner.classpath(ins, compileFixtures, "classes", true);
        Planner.addPackages(ins, r.compileTest(), "classpath");
        ins.addAll(provided.testCompile().inputs());
        processors(ins, r.testProcessors(), true);
        Langs.Tool scalaTest = langs(Part.TESTS, testRelease, ins, compile, out);
        String moduleVersion = Versions.moduleVersion(m, l.testJava(), testArgs, seams.picked());
        Map<String, Object> compileTestAction = J.obj(
                "id",
                compileTest,
                "member",
                m.id(),
                "kind",
                Planner.KIND_COMPILE,
                "label",
                TaskNames.COMPILE_TEST,
                "stage",
                "compile",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", "test-classes", "path", "test-classes", "kind", "dir"),
                        J.obj("name", "diagnostics", "path", "compile-test-diagnostics.jsonl", "kind", "file"),
                        processed(PROCESSED_TESTS),
                        GraphFacts.output("compile-test-graph.jsonl")),
                "toolchain",
                toolchain(testRelease),
                "key",
                Planner.key(
                        code,
                        "release",
                        Integer.toString(testRelease),
                        "args",
                        MiniJson.write(testArgs),
                        "discoverProcessors",
                        Boolean.toString(!r.declaredTestProcessors()),
                        Versions.MODULE_VERSION,
                        moduleVersion,
                        "resources",
                        testRes.keyText()),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                CompilePools.javac(testRelease),
                                "spec",
                                testRes.into(J.obj(
                                        "op",
                                        "compile",
                                        "release",
                                        testRelease,
                                        "args",
                                        new ArrayList<Object>(testArgs),
                                        Versions.MODULE_VERSION,
                                        moduleVersion,
                                        "discoverProcessors",
                                        !r.declaredTestProcessors(),
                                        "extraSources",
                                        outsideTest.isEmpty() ? null : outsideTest,
                                        PluginProvided.SPEC,
                                        provided.testCompile().spec())))),
                "reports",
                J.list(J.obj("output", "diagnostics", "format", Planner.DIAGNOSTICS_FORMAT), GraphFacts.REPORT),
                "cost",
                J.obj("weight", Weights.compileTest(CaseLaunches.testSources(m))),
                "state",
                true);
        if (scalaTest != null)
            Langs.scalaCompile(
                    compileTestAction,
                    m,
                    Part.TESTS,
                    languageRoots(Part.TESTS),
                    testRelease,
                    scalaTest,
                    seams.picked());
        out.add(compileTestAction);
    }

    /**
     * Whether {@code s} has tests to compile (its test compile is planned when tests are wanted):
     * Java under its test roots or the selection's suite roots ({@code javaSuites}), or Kotlin,
     * Groovy or Scala test sources, {@code languages} the suites' folders of those. Its {@code
     * [java.test] extra-src} roots are reported as read,
     * empty and absent ones too: the first source there is a test to compile.
     */
    private boolean compilesTests(Members.Member s, List<String> javaSuites, List<String> languages) {
        for (String root : s.build().build().testExtraSrc()) seams.picked().readRoot(s.dir(), root);
        for (String root : Planner.Layout.of(s).testJava()) {
            if (Planner.hasFiles(s.dir(), root, ".java")) return true;
        }
        for (String root : javaSuites) {
            if (Planner.hasFiles(s.dir(), root, ".java")) return true;
        }
        // guava-tests' tests are all in [java.test] extra-src (its <testSourceDirectory>)
        for (String root : s.build().build().testExtraSrc()) {
            if (Planner.hasFiles(s.dir(), root, ".java")) return true;
        }
        List<String> roots = new ArrayList<>(Langs.roots(s, Part.TESTS));
        roots.addAll(languages);
        return Langs.mix(s, roots).any();
    }

    /** The roots of {@code part}'s compile that hold its Kotlin, Groovy and Scala. */
    private List<String> languageRoots(Part part) {
        List<String> roots = new ArrayList<>(Langs.roots(m, part));
        if (part == Part.TESTS) for (String r : suiteLanguages) if (!roots.contains(r)) roots.add(r);
        return roots;
    }

    /**
     * Those of {@code suites}, the folders of the suites compiled beside the default one, whose Kotlin,
     * Groovy and Scala the test compile takes: all. Kotlin and Groovy do not compile together, and a
     * suite this run is not asked for does not fail the build by it: then none, and they are said
     * ({@link UncompiledSources}).
     */
    private List<String> suiteLanguages(List<String> suites) {
        if (suites.isEmpty() || seams.picked().pick().asksForSuites()) return suites;
        List<String> own = Langs.roots(m, Part.TESTS);
        List<String> all = new ArrayList<>(own);
        all.addAll(suites);
        Langs.Mix both = Langs.mix(m, all);
        if (!both.kotlin() || !both.groovy()) return suites;
        Langs.Mix alone = Langs.mix(m, own);
        return alone.kotlin() && alone.groovy() ? suites : List.of();
    }

    /**
     * {@code siblings} without the test classes of a sibling that has no tests to compile, or the
     * fixtures of one with no fixtures: that compile is never planned, and what it would hold is
     * nothing ({@code kind = "tests"} or {@code fixtures = true} on such a member).
     */
    List<Planner.SiblingOutput> withCompiledTests(List<Planner.SiblingOutput> siblings) {
        List<Planner.SiblingOutput> out = new ArrayList<>(siblings.size());
        for (Planner.SiblingOutput o : siblings) {
            Members.Member s =
                    o.action().endsWith(":java:compile-test") ? ownerOf(o.action(), "java:compile-test") : null;
            if (s != null && !compilesTests(s, extraSuiteRoots(s), allSuiteRoots(s))) continue;
            Members.Member f =
                    o.action().endsWith(":java:compile-fixtures") ? ownerOf(o.action(), "java:compile-fixtures") : null;
            if (f != null && !hasFixtures(f)) continue;
            out.add(o);
        }
        return out;
    }

    private static @Nullable FixtureRoots fixtureRoots(Members.Member s) {
        return FixtureRoots.of(s.build().build(), s.simpleLayout());
    }

    /**
     * Whether {@code s} has test fixtures to compile or copy ({@link FixtureRoots}: sources of any
     * language, or resources alone); their roots are reported as read.
     */
    private boolean hasFixtures(Members.Member s) {
        FixtureRoots roots = fixtureRoots(s);
        if (roots == null) return false;
        for (String root : roots.languages()) seams.picked().readRoot(s.dir(), root);
        seams.picked().readRoot(s.dir(), roots.resources());
        return roots.java().stream().anyMatch(r -> Planner.hasFiles(s.dir(), r, ".java"))
                || Planner.hasFiles(s.dir(), roots.resources(), "")
                || Langs.mix(s, Part.FIXTURES).any();
    }

    /** Says that {@code [java.test] fixtures} names a root that is not there: the tests miss what it was to hold. */
    private void missingFixtures() {
        FixtureRoots roots = fixtureRoots(m);
        if (roots == null || !roots.declared() || Files.exists(m.dir().resolve(roots.sources()))) return;
        diags.add(diagnostic(
                "warning",
                "java:fixtures",
                m.name() + ": [java.test] fixtures names " + roots.sources()
                        + ", which is not there: the module has no test fixtures"));
    }

    /**
     * What a compile runs as annotation processors, in the order the processor tables name them
     * ({@link ProcessorTables#order}): a workspace member as its classes and what those need of the
     * workspace, a resolved package as itself. The members' own runtime packages come last.
     */
    private void processors(List<Object> ins, List<Resolutions.Pkg> packages, boolean tests) {
        Map<String, String> siblings = new LinkedHashMap<>();
        for (String id : m.processorSiblings(tests)) {
            Members.Member s = seams.members().get(id);
            if (s != null) siblings.put(s.name(), id);
        }
        Workspace shared = seams.members().root(m).workspace();
        Map<String, Workspace.WorkspaceDependency> catalog = shared == null ? Map.of() : shared.dependencies();
        List<Resolutions.Pkg> late = new ArrayList<>();
        Set<String> seen = new LinkedHashSet<>();
        Set<String> placed = new LinkedHashSet<>();
        for (ProcessorTables.Entry e : ProcessorTables.order(b, tests, siblings, catalog, packages)) {
            if (e.pkg() != null) {
                Planner.addPackages(ins, List.of(e.pkg()), "processorpath");
                placed.add(e.pkg().id() + "@" + e.pkg().version());
                continue;
            }
            String id = Objects.requireNonNull(e.member());
            List<Members.Member> trees = new ArrayList<>(
                    List.of(Objects.requireNonNull(seams.members().get(id))));
            trees.addAll(seams.members().closure(id, ClasspathResolver.RUNTIME));
            for (Members.Member t : trees) {
                String action = ClassesTransform.classesAction(t);
                if (seen.add(action)) {
                    ins.add(J.obj("role", "processorpath", "action", action, "output", "classes"));
                }
            }
            Resolutions.Resolved its = seams.resolutions().get(id);
            if (its != null) late.addAll(its.runtime());
        }
        late.removeIf(p -> placed.contains(p.id() + "@" + p.version()));
        Planner.addPackages(ins, late, "processorpath");
    }

    /** {@link TestPick#extraSuiteRoots}, and what it read reported. */
    private List<String> extraSuiteRoots(Members.Member s) {
        return seams.picked().suiteRoots(s, seams.picked().pick()::extraSuiteRoots);
    }

    /** {@link TestPick#suiteRoots}, and what it read reported. */
    private List<String> allSuiteRoots(Members.Member s) {
        return seams.picked().suiteRoots(s, seams.picked().pick()::suiteRoots);
    }

    /** The member whose action {@code action} is ({@code <prefix>kind}), or null. */
    private Members.@Nullable Member ownerOf(String action, String kind) {
        for (Members.Member s : seams.members().all().values()) {
            if (action.equals(Planner.prefix(s) + kind)) return s;
        }
        return null;
    }

    /** Warns when the declared source globs leave out every Java source there is ({@link JavaSources#noneTaken}). */
    private void sayNoneTaken(List<String> layout, List<String> extras, boolean test) {
        SourceFilter filter = SourceFilter.of(b.build(), test);
        if (filter.isAll()) return;
        Set<String> roots = new LinkedHashSet<>(layout);
        roots.addAll(extras);
        for (String r : roots) seams.picked().readRoot(m.dir(), r);
        String said = JavaSources.noneTaken(m.dir(), roots, filter, test ? null : versionedDescriptor(m), test);
        if (said != null) diags.add(diagnostic("warning", "java:no-sources", m.name() + ": " + said));
    }

    /** Warns of each source in the folders of the test compile that it does not take ({@link UncompiledSources}). */
    private void sayUncompiledTests(List<String> javaSuites) {
        List<String> java = new ArrayList<>(l.testJava());
        java.addAll(javaSuites);
        java.addAll(b.build().testExtraSrc());
        sayUncompiled(Part.TESTS, java, suiteRoots, "src/test/", "[java.test] extra-src");
        for (UnrunTests.Said said : UnrunTests.said(m, seams.picked())) {
            diags.add(diagnostic(said.act() ? "warning" : "info", "java:not-compiled", m.name() + ": " + said.text()));
        }
    }

    /**
     * Warns of each source in {@code part}'s folders that no compile takes ({@link UncompiledSources});
     * {@code base} is where the languages' folders of the traditional layout lie.
     */
    private void sayUncompiled(Part part, List<String> java, List<String> beside, String base, @Nullable String extra) {
        List<String> others = languageRoots(part);
        UnaryOperator<String> home = l -> !m.simpleLayout() ? base + l : part == Part.TESTS ? "test/src" : "src";
        for (String said : UncompiledSources.said(m.dir(), java, others, beside, home, extra)) {
            diags.add(diagnostic("warning", "java:not-compiled", m.name() + ": " + said));
        }
    }

    /**
     * {@code [java.build] extra-src} or {@code [java.test] extra-src} entries as inputs of {@code role}: a glob for
     * one under the member; for one outside it (jkd takes inputs under the member only), each Java
     * file by digest, its path returned for the spec, which the worker compiles with the rest.
     */
    private List<Object> extraSources(String role, List<Object> ins, List<String> extras, boolean test)
            throws IOException {
        List<Object> outside = new ArrayList<>();
        Path dir = SiblingGraph.norm(m.dir());
        SourceFilter filter = SourceFilter.of(b.build(), test);
        for (String extra : extras) {
            Path p = SiblingGraph.norm(dir.resolve(extra));
            if (p.startsWith(dir)) {
                String glob = Planner.sourceGlob(extra);
                if (glob.endsWith("/**/*.java")) {
                    ins.addAll(
                            JavaSources.inputs(role, glob.substring(0, glob.length() - "/**/*.java".length()), filter));
                } else {
                    ins.add(J.obj("role", role, "glob", glob)); // one file, named
                }
                continue;
            }
            List<Path> files = new ArrayList<>();
            // Read here, by digest: jkd's plan cache keeps this plan only while they are as read
            // (the tree for a file added or removed, each file below for its content).
            seams.picked().readRoot(dir, extra);
            if (Files.isRegularFile(p)) {
                files.add(p);
            } else if (Files.isDirectory(p)) {
                try {
                    PathUtil.forEachRegularFile(p, MemberFolders.skip(p), (f, a) -> {
                        if (f.toString().endsWith(".java")
                                && filter.takes(p.relativize(f).toString().replace('\\', '/'))) files.add(f);
                    });
                } catch (IOException e) {
                    throw UnreadableDirectory.of(p, e);
                }
            }
            if (files.isEmpty()) UnreadableDirectory.requireKnown(p);
            files.sort(null);
            for (Path f : files) {
                ins.add(J.obj(
                        "role",
                        role,
                        "name",
                        "outside:" + dir.relativize(f).toString().replace('\\', '/'),
                        "digest",
                        "sha256:" + Hashing.sha256Hex(f)));
                outside.add(f.toString());
                seams.picked().readFiles.add(f.toString());
            }
        }
        return outside;
    }

    /** The Java of {@code part}'s {@code extra-src} that {@code roots} do not hold, for a compile ahead of javac. */
    private Langs.ExtraJava extraJava(Part part, List<String> roots) throws IOException {
        List<String> extra = switch (part) {
            case MAIN -> b.build().extraSrc();
            case TESTS -> b.build().testExtraSrc();
            case FIXTURES -> List.of();
        };
        List<String> beside = Langs.beside(m, roots, extra);
        if (beside.isEmpty()) return Langs.ExtraJava.NONE;
        List<Object> inputs = new ArrayList<>();
        extraSources(Langs.ROLE_JAVA_SOURCE, inputs, beside, part == Part.TESTS);
        return new Langs.ExtraJava(beside, inputs);
    }

    /**
     * The Kotlin or Groovy compile ahead of a javac compile, added to {@code out} with its classes
     * as an input of the javac compile ({@code javacInputs}); the Scala compiler when the javac
     * compile is to be a joint Scala compile; null otherwise. A language the pack cannot compile
     * here (its compiler does not resolve, Kotlin compiler plugins) is an error in the diagnostics.
     */
    private Langs.@Nullable Tool langs(
            Part part, int release, List<Object> javacInputs, @Nullable String friend, List<Object> out)
            throws IOException {
        // Offline by the pack's setting (JK_PACK_JAVA_OFFLINE), a closure whose POMs name soft
        // versions with no version listing in the stores asked for one the gate refused (KSP's,
        // Scala's): planned again under an offline session, it resolves as jk resolves offline,
        // from the versions the stores hold. Online first: the cached listings serve the rest.
        List<Object> outHere = new ArrayList<>();
        List<Object> diagsHere = new ArrayList<>();
        List<Object> inputsBefore = new ArrayList<>(javacInputs);
        Langs.Tool tool = langsHere(part, release, javacInputs, friend, outHere, diagsHere);
        if (Resolutions.offlineByEnv()
                && !SessionContext.current().config().offlineOr(false)
                && diagsHere.stream().anyMatch(d -> String.valueOf(d).contains(Errors.OFFLINE))) {
            javacInputs.clear();
            javacInputs.addAll(inputsBefore);
            Session s = SessionContext.current();
            try {
                return SessionContext.where(
                        s.withConfig(s.config().withOffline(true)),
                        () -> langsHere(part, release, javacInputs, friend, out, diags));
            } catch (IOException | RuntimeException e) {
                throw e;
            } catch (Exception e) {
                throw new IOException(e);
            }
        }
        out.addAll(outHere);
        diags.addAll(diagsHere);
        return tool;
    }

    /** The compilers a compile of {@code mix} loads, by the names {@link CompilerPins#compilers} gives them. */
    private Map<String, Langs.Tool> compilers(Langs.Mix mix, boolean ksp, RepoGroup repos)
            throws IOException, InterruptedException {
        Map<String, Langs.Tool> tools = new LinkedHashMap<>();
        String lang = mix.kotlin() ? "Kotlin" : mix.groovy() ? "Groovy" : "Scala";
        tools.put(lang, compiler(lang, repos));
        if (ksp) tools.put("KSP", compiler("KSP", repos));
        return tools;
    }

    /** The compiler {@code name} ({@link CompilerPins.Compiler#name}) this member compiles with. */
    private Langs.Tool compiler(String name, RepoGroup repos) throws IOException, InterruptedException {
        return switch (name) {
            case "Kotlin" -> Langs.kotlin(Langs.kotlinVersion(m, r), repos);
            case "Groovy" -> groovy(repos);
            case "Scala" -> Langs.scala(m, r, repos);
            case "KSP" -> Langs.ksp(KspResolver.versionFor(m.build()), repos);
            default -> throw new IllegalArgumentException(name);
        };
    }

    /**
     * The Groovy compiler, saying once a request when it is newer than the Groovy the member runs
     * on: no manifest named that one, so only here can the person learn that jk went past it.
     */
    private Langs.Tool groovy(RepoGroup repos) throws IOException, InterruptedException {
        String runtime = CompileToolchain.groovyRuntime(r.lock());
        String raised = runtime == null ? null : Langs.groovyRaised(runtime);
        if (raised != null) RunNotices.warnOnce("groovy-version:" + runtime, () -> raised);
        return Langs.groovy(Langs.groovyVersion(m, r), repos);
    }

    /**
     * Holds {@code tools} to the lock ({@link CompilerPins#check}). The store and this host keep one
     * closure per version, and another project's repositories may have served it: a compiler the lock
     * pins other bytes for is resolved once past what they remember, from this member's, before it is
     * refused. Offline there is nobody to ask, and the refusal stands.
     */
    private List<String> held(Map<String, Langs.Tool> tools, RepoGroup repos) throws IOException, InterruptedException {
        Set<String> again = new HashSet<>();
        while (true) {
            try {
                return CompilerPins.check(m, r.lock(), tools);
            } catch (CompilerPins.Unpinned other) {
                boolean offline = Resolutions.offlineByEnv()
                        || SessionContext.current().config().offlineOr(false);
                if (offline || !again.add(other.compiler())) throw other;
                tools.put(other.compiler(), afresh(() -> compiler(other.compiler(), repos)));
            }
        }
    }

    /** A compiler resolved past what the store and this host remember of its closure. */
    private static Langs.Tool afresh(Callable<Langs.Tool> tool) throws IOException, InterruptedException {
        Session s = SessionContext.current();
        try {
            return SessionContext.where(s.withConfig(s.config().withForce(true)), tool::call);
        } catch (IOException | InterruptedException | RuntimeException e) {
            throw e;
        } catch (Exception e) {
            throw new IOException(e);
        }
    }

    private Langs.@Nullable Tool langsHere(
            Part part,
            int release,
            List<Object> javacInputs,
            @Nullable String friend,
            List<Object> out,
            List<Object> diags)
            throws IOException {
        List<String> roots = languageRoots(part);
        Langs.Mix mix = Langs.mix(m, roots);
        if (!mix.any()) return null;
        String what = mix.kotlin() ? "Kotlin" : mix.groovy() ? "Groovy" : "Scala";
        try {
            if (mix.kotlin() && mix.groovy()) {
                throw new IllegalStateException(
                        "Kotlin and Groovy sources in one compile are not built by the Java pack");
            }
            RepoGroup repos = repositories();
            // The compiler this compile loads, held to the jars the lock pins for it (CompilerPins).
            boolean tests = part == Part.TESTS;
            boolean ksp = mix.kotlin()
                    && !((tests ? r.testProcessors() : r.processors()).isEmpty()
                            && m.processorSiblings(tests).isEmpty());
            Map<String, Langs.Tool> tools = compilers(mix, ksp, repos);
            for (String warning : held(tools, repos)) diags.add(diagnostic("warning", "java:lock", warning));
            String lang = mix.kotlin() ? "kotlin" : "groovy";
            // The jars the member's plugins provide, as the javac compile after them gets them.
            PluginProvided.Lane providedHere = switch (part) {
                case MAIN -> provided.compile();
                case TESTS -> provided.testCompile();
                case FIXTURES -> PluginProvided.Lane.NONE;
            };
            KotlinArgs kotlin = KotlinArgs.of(b, profile, part);
            Langs.ExtraJava extra = extraJava(part, roots);
            // KSP ahead of the Kotlin compile when the member declares processors (Langs.ksp).
            Map<String, Object> kspRound = ksp
                    ? Langs.ksp(
                            m,
                            r,
                            Objects.requireNonNull(tools.get("Kotlin")),
                            Objects.requireNonNull(tools.get("KSP")),
                            part,
                            roots,
                            prefix + "java:ksp" + part.after(),
                            code,
                            toolchain(release),
                            jdk(release),
                            release,
                            javacInputs,
                            providedHere,
                            kotlin,
                            extra,
                            seams.picked())
                    : null;
            Map<String, Object> ahead = Langs.ahead(
                    m,
                    r,
                    tools,
                    repos,
                    mix,
                    part,
                    roots,
                    prefix + "java:compile-" + part.before() + lang,
                    code,
                    toolchain(release),
                    jdk(release),
                    release,
                    javacInputs,
                    providedHere,
                    friend,
                    kotlin,
                    extra,
                    seams.picked());
            if (kspRound != null && ahead != null) {
                out.add(kspRound);
                Object kid = kspRound.get("id");
                @SuppressWarnings("unchecked")
                List<Object> aheadInputs = (List<Object>) ahead.get("inputs");
                aheadInputs.add(J.obj("role", Langs.ROLE_KSP_KOTLIN, "action", kid, "output", "kotlin"));
                aheadInputs.add(J.obj("role", Langs.ROLE_KSP_JAVA, "action", kid, "output", "java"));
                aheadInputs.add(J.obj("role", "classpath", "action", kid, "output", "classes"));
                javacInputs.add(J.obj("role", Plugins.ROLE_GENERATED_SOURCES, "action", kid, "output", "java"));
                javacInputs.add(J.obj("role", Plugins.ROLE_GENERATED_RESOURCES, "action", kid, "output", "resources"));
                // Says to the javac compile that the processors KSP ran are not its own to run again.
                javacInputs.add(J.obj("role", Langs.ROLE_KSP_JAVA, "action", kid, "output", "java"));
                javacInputs.add(J.obj("role", Langs.ROLE_CLASSES, "action", kid, "output", "classes"));
            }
            if (ahead != null) {
                out.add(ahead);
                javacInputs.add(J.obj("role", Langs.ROLE_CLASSES, "action", ahead.get("id"), "output", "classes"));
                // Their sources, read (not compiled) for the graph facts the javac compile reports (LangFacts).
                javacInputs.addAll(
                        Langs.globs(m, part, roots, LangFacts.ROLE_SOURCE, mix.kotlin() ? ".kt" : ".groovy"));
            }
            if (mix.scala()) {
                what = "Scala";
                return tools.get("Scala");
            }
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("planning " + m.name() + "'s " + what + " compile");
        } catch (IOException | RuntimeException e) {
            diags.add(diagnostic(
                    "error",
                    "java:unsupported",
                    m.name() + ": not built: " + what
                            + (switch (part) {
                                case MAIN -> "";
                                case TESTS -> " tests";
                                case FIXTURES -> " test fixtures";
                            })
                            + ": " + e.getMessage()));
            return null;
        }
    }
}
