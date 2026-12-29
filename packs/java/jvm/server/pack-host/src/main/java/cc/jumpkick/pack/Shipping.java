// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.CycloneDxSbom;
import cc.jumpkick.compile.JavadocTool;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JavacLevel;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.ReleasePlatform;
import cc.jumpkick.host.SafeUri;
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
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.transport.RepoTransports;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.runtime.PackagingKeys;
import cc.jumpkick.runtime.PlannerTails;
import cc.jumpkick.runtime.RepoGroupBuilder;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * What a member ships beside its jar, planned as actions the {@code javac} worker runs with jk's
 * own builders ({@link ShipOps}): the {@code -sources} and {@code -javadoc} jars of a library, the
 * POM of a member outside a jk workspace, the distribution archives of the lib-dir layout and the
 * jlink runtime image, the image itself, and the two verbs that send it away: {@code jk install} (into the Maven local repository)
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

    /** What jdeps, jlink and the image's training start hold at most at once, leased by jkd. */
    static final long JLINK_CHILD_BYTES = 1L << 30;

    private Shipping() {}

    /** What the verb asks of shipping: the docs pair, an install, a publish. */
    record Ask(boolean docs, boolean install, boolean publish) {
        static Ask of(String verb) {
            return switch (verb) {
                case "install" -> new Ask(false, true, false);
                case "publish" -> new Ask(true, false, true);
                // jk javadoc: the docs pair of every library, as jk publish makes it, no tests.
                case "docs" -> new Ask(true, false, false);
                default -> new Ask(false, false, false);
            };
        }
    }

    /** Whether a member's shipping actions read its runtime classpath (the jlink image). */
    static boolean readsRuntime(JkBuild b) {
        return b.build().jlink() != null;
    }

    /**
     * The parts of one member's plan the shipping actions read. {@code env} is the caller's
     * environment; what a plan looks at in the machine's own places (a GraalVM, jk's store) goes to
     * {@code picked}, so a kept plan is made again when one moves. {@code runtimeDeps} is the runtime class
     * path that ships, the member itself apart; {@code provided} the jars its plugins gave the main
     * compile.
     */
    record Context(
            Members.Member m,
            Resolutions resolutions,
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
            PluginProvided.Lane provided,
            Map<String, String> env,
            Planner.Picked picked) {

        /** This context planning {@code other}, the same member under another model. */
        Context withMember(Members.Member other) {
            return new Context(
                    other,
                    resolutions,
                    shipped,
                    r,
                    toolchain,
                    jdk,
                    code,
                    compile,
                    jar,
                    runtimeDeps,
                    mainClass,
                    siblingCoordinates,
                    skippedSiblings,
                    testGates,
                    siblingClasspath,
                    provided,
                    env,
                    picked);
        }

        /** The packages of the member's runtime class path that ship ({@link Unshipped}). */
        List<Resolutions.Pkg> packages() {
            return Unshipped.of(m.build(), m.dir(), r.lock()).packages(r.runtime());
        }

        /** What the member ships, as its bill of materials names it. */
        CycloneDxSbom.Closure shippedClosure() {
            JkBuild b = m.build();
            return CycloneDxSbom.closure(
                    r.lock(), Unshipped.of(b, m.dir(), r.lock()).ships(), b, m.dir());
        }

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
        // [java.application]; `sources = "always"` forces it. javadoc when the manifest opts in, or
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
        // Not the Java beside Kotlin, which no compile takes.
        Set<String> java = Members.javaRoots(m);
        List<String> others = Langs.roots(m, Part.MAIN);
        List<Path> documented = roots.stream()
                .filter(root -> {
                    String r = relative(m.dir(), root);
                    return r == null || java.contains(r) || !others.contains(r);
                })
                .toList();
        ins.add(J.obj("role", "classes", "action", c.compile(), "output", "classes"));
        // The siblings' classes the main compile read: a member's javadoc resolves its types too.
        ins.addAll(c.siblingClasspath());
        Planner.addPackages(ins, c.r().compileMain(), "classpath");
        ins.addAll(c.provided().inputs());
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
                        PluginProvided.SPEC,
                        c.provided().spec(),
                        "roots",
                        absolute(documented),
                        // The sources the main compile takes from each root ([java.build] include-src,
                        // exclude-src: JavaSources), and none a [java.multi-release] entry compiles.
                        "include",
                        b.build().sourceGlobs().include().isEmpty()
                                ? null
                                : new ArrayList<Object>(b.build().sourceGlobs().include()),
                        "exclude",
                        b.build().sourceGlobs().exclude().isEmpty()
                                ? null
                                : new ArrayList<Object>(b.build().sourceGlobs().exclude()),
                        // A module descriptor a [java.multi-release] entry compiles is not the main sources'.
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
        // The lib-dir layout's archive: the runnable jar and its lib/ under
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
        Target t = target(m, publishTo(m), meta, J.str(pub, "repository"), J.bool(pub, "dryRun"));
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
                        + (t.url() == null
                                ? ""
                                : " to " + (t.central() ? RepositorySpec.CENTRAL : SafeUri.forMessage(t.url()))),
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
                        "member",
                        m.id(),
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
     * The repositories {@code m} publishes to by name: those of its own table, then its workspace
     * root's; a sibling's are none. A name both declare is one repository, whose {@code publish-url}
     * is the member's, else the root's.
     */
    static List<RepositorySpec> publishTo(Members.Member m) throws IOException {
        return publishTo(m.build().repositories(), m.id(), m.dir());
    }

    /** As above, of member {@code id} in {@code dir}, whose own table is {@code own}. */
    static List<RepositorySpec> publishTo(List<RepositorySpec> own, String id, Path dir) throws IOException {
        Map<String, RepositorySpec> byName = new LinkedHashMap<>();
        for (RepositorySpec r : own) byName.put(r.name(), r);
        JkBuild root = RootInheritance.shared(id, dir);
        if (root != null) {
            for (RepositorySpec r : root.repositories()) {
                byName.merge(r.name(), r, (its, roots) -> its.publishUrl() != null ? its : roots);
            }
        }
        return List.copyOf(byName.values());
    }

    private static URI bare(URI url) {
        return Objects.requireNonNull(SafeUri.withoutUserInfo(url));
    }

    /**
     * jk's publish target ({@code PublishTarget.resolve}): {@code --repository}, else {@code
     * [java.publish] repository}: {@code central} (the Portal), a URL, or a {@code
     * [java.repositories]} entry's ({@code repos}: {@link #publishTo}) {@code
     * publish-url}, else its {@code url}. The realm jkd finds the
     * login by is the repository's name ({@code central} for the Portal); one written into the URL is
     * ignored and said to be, as a resolution does. A dry run may name no
     * repository; Central needs every file signed.
     */
    static Target target(
            Members.Member m, List<RepositorySpec> repos, PomMetadata meta, @Nullable String override, boolean dryRun) {
        String repository = override != null && !override.isBlank() ? override : meta.repository();
        String source = override != null && !override.isBlank() ? "--repository" : "[java.publish] repository";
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
                URI given = URI.create(repository);
                url = bare(given);
                repository = url.toString();
                for (RepositorySpec r : repos) {
                    if (under(repository, bare(r.url()).toString())
                            || (r.publishUrl() != null
                                    && under(repository, bare(r.publishUrl()).toString()))) realm = r.name();
                }
                RepoGroupBuilder.warnUrlUserInfo(realm != null ? realm : given.getHost(), given);
            } else {
                RepositorySpec named = null;
                for (RepositorySpec r : repos) {
                    if (r.name().equals(repository)) named = r;
                }
                if (named == null) {
                    return Target.refused(
                            source + " `" + SafeUri.forMessage(repository)
                                    + "` is not `central`, a URL or declared under [java.repositories] here or at the workspace root");
                }
                url = bare(named.publishTarget());
                realm = named.name();
                RepoGroupBuilder.warnUrlUserInfo(realm, named.publishTarget());
            }
        } else if (!dryRun) {
            return Target.refused("no repository to publish to; set [java.publish] repository in jk.toml"
                    + " or pass --repository <name|url>");
        }
        if (url != null
                && !"https".equalsIgnoreCase(url.getScheme())
                && !"http".equalsIgnoreCase(url.getScheme())
                && !RepoTransports.objectStore(url)) {
            return Target.refused(source + " `" + SafeUri.forMessage(repository) + "` publishes to "
                    + SafeUri.forMessage(url)
                    + ", and jk publishes to http(s), s3 and gs URLs only");
        }
        // What stands below a URL replaces its last segment, and the query is dropped.
        if (url != null && (url.getRawQuery() != null || url.getRawFragment() != null)) {
            return Target.refused(source + " `" + SafeUri.forMessage(repository)
                    + "` has a query or a fragment, which no file below it can have: give the URL without it"
                    + (SafeUri.hasLogin(url.toString()) ? "; jk repo login stores a login" : ""));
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

    static Map<String, Object> worker(Map<String, Object> spec) {
        return J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec));
    }

    static Map<String, Object> key(String code, @Nullable String... nameValues) {
        return Planner.key(code, nameValues);
    }
}
