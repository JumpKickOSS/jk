// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.TaskDecl;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Which members {@code jk native} builds an executable of, what each image is made of, and what is refused. */
class NativesTest {

    private static final String MAIN = "[java.application]\nmain = \"demo.Main\"\n";
    private static final String BOOT = MAIN + "[java.spring-boot]\nversion = \"4.1.2\"\n";

    @TempDir
    Path dir;

    private Members members = new Members(() -> "s");

    @BeforeEach
    void workspace() {
        members = new Members(() -> "s");
    }

    /** The verb is the request: a program needs no table, and the libraries beside it are left out. */
    @Test
    void everyProgramIsBuiltWithATableOrWithout() throws Exception {
        read("core", "");
        read("plain", MAIN);
        read("tabled", MAIN + "[java.native]\n");
        read("named", "[java.native]\nmain = \"demo.Main\"\n");
        read("off", MAIN + "[java.native]\nenabled = false\n");
        Programs.Choice c = choose("core", "named", "off", "plain", "tabled");
        assertThat(c.members()).containsExactly("named", "plain", "tabled");
        assertThat(c.refusal()).isNull();
    }

    @Test
    void aWorkspaceWithNoProgramIsRefusedOnceNamingWhatToSet() throws Exception {
        read("core", "");
        read("util", "");
        Programs.Choice c = choose("core", "util");
        assertThat(c.members()).isEmpty();
        assertThat(String.valueOf(c.refusal()))
                .contains(
                        "severity=error",
                        "no native executable to build: none of core, util has a main class; set"
                                + " [java.application] main or [java.native] main in the one to build");
        read("off", MAIN + "[java.native]\nenabled = false\n");
        assertThat(String.valueOf(choose("core", "off").refusal()))
                .contains("[java.native] enabled = false leaves out off, and none of core has a main class");
    }

    /** A library asked for alone (or by -m) is an error, not a jar and success. */
    @Test
    void aSingleLibraryIsChosenForItsOwnRefusal() throws Exception {
        read("core", "");
        assertThat(choose("core").members()).containsExactly("core");
        assertThat(refusal("core"))
                .contains("severity=error", "core: no main class; set [java.application] main or [java.native] main");
    }

    @Test
    void aProgramThatTurnsItsImageOffIsRefusedAskedForAlone() throws Exception {
        read("off", MAIN + "[java.native]\nenabled = false\n");
        assertThat(choose("off").members()).containsExactly("off");
        assertThat(refusal("off")).contains("severity=error", "[java.native] enabled = false turns it off");
    }

    /**
     * What a member's framework needs of native-image reaches the image, with a table or without,
     * ahead of the manifest's own arguments.
     */
    @Test
    void anImageTakesThePluginsArgumentsThenTheManifests() throws Exception {
        String micronaut = MAIN + "[java.micronaut]\nversion = \"5.2.5\"\n";
        read("plain", micronaut);
        assertThat(Natives.nativeArgs(Natives.asked(member("plain")))).containsExactly("-H:+SharedArenaSupport");
        read("tabled", micronaut + "[java.native]\nargs = [\"-O1\"]\n");
        assertThat(Natives.nativeArgs(Natives.asked(member("tabled"))))
                .containsExactly("-H:+SharedArenaSupport", "-O1");
    }

    @Test
    void anImageIsMadeOfTheMembersJar() throws Exception {
        read("plain", MAIN);
        assertThat(image("plain").get("inputs"))
                .isEqualTo(List.of(J.obj("role", "jar", "action", "plain:java:jar", "output", "jar")));
    }

    /** Two releases of the metadata may differ in no name and no size: which one an image read is in its key. */
    @Test
    void anImageIsKeyedOnTheReachabilityMetadataItReads() throws Exception {
        read("plain", MAIN);
        assertThat(metadata("98.1", "[\"demo.A\"]")).isNotEqualTo(metadata("98.2", "[\"demo.B\"]"));
    }

    /** The key's word on the metadata of an image whose lock pins {@code release}, which says {@code config} of its one package. */
    private Object metadata(String release, String config) throws Exception {
        String sha = "a".repeat(64);
        var pin = new Lockfile.NativeMetadata(
                release, "sha256:" + Hashing.sha256Hex(config.getBytes(StandardCharsets.UTF_8)));
        Path root = ReachabilityMetadata.repositoryRoot(JkStores.store(), pin);
        Path lib = Files.createDirectories(root.resolve("demo").resolve("lib"));
        Files.writeString(lib.resolve("index.json"), "[{\"latest\":true,\"metadata-version\":\"1\"}]");
        Files.writeString(Files.createDirectories(lib.resolve("1")).resolve("reflect-config.json"), config);
        Files.writeString(root.resolve(".complete"), release);
        Lockfile lock =
                LockRows.lock(LockRows.jar("demo:lib", "1.0", sha, Scope.MAIN)).withNativeMetadata(pin);
        var pkg =
                new Resolutions.Pkg("maven:demo:lib", "1.0", "central", "l.jar", null, null, "sha256:" + sha, 1, null);
        Shipping.Context c = context("plain", List.of(), 25, lock, List.of(pkg));
        List<Object> out = new ArrayList<>();
        Natives.image(c, tool(c), "demo.Main", List.of(), J.obj("offline", true), new ArrayList<>(), out);
        @SuppressWarnings("unchecked")
        Map<String, Object> key = J.map((Map<String, Object>) out.getLast(), "key");
        for (Map<String, Object> item : J.maps(key, "material")) {
            if ("metadata".equals(item.get("name"))) return Objects.requireNonNull(item.get("value"));
        }
        throw new AssertionError(key);
    }

    /** Spring's step as its plugin declares it. */
    private static final TaskDecl AOT = new TaskDecl(
            "spring-aot",
            List.of(),
            List.of("classes", "runtime-classpath", "config", "project:application.yml"),
            List.of("classes", "resources", "sources"),
            List.of("classes"),
            List.of("resources"),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            null,
            false,
            null,
            false,
            null);

    /**
     * The step runs on the member's classes and the very class path the image is built of; its
     * generated classes, then its resources, lead that class path. The boot jar, which no class
     * path reads, is no part of either.
     */
    @Test
    void aFrameworksStepRunsOnTheImagesClassPathAndLeadsIt() throws Exception {
        read("svc", BOOT);
        Object dep = J.obj("role", "dependency", "action", "lib:java:jar", "output", "jar");
        Shipping.Context c = context("svc", List.of(dep)).withMember(Natives.asked(member("svc")));
        Plugins.NativeStep planned = step(c, "demo.Main");
        assertThat(planned.action()).containsEntry("id", "svc:java:plugin:spring-aot");
        assertThat(J.maps(planned.action(), "inputs"))
                .contains(
                        J.obj("role", "classes", "action", "svc:java:compile", "output", "classes"),
                        J.obj("role", "runtime-classpath", "action", "lib:java:jar", "output", "jar"));

        List<Object> out = new ArrayList<>();
        Natives.image(c, tool(c), "demo.Main", planned.classpath(), J.obj("offline", true), new ArrayList<>(), out);
        assertThat(((Map<?, ?>) out.getLast()).get("inputs"))
                .isEqualTo(List.of(
                        J.obj("role", "added", "action", "svc:java:plugin:spring-aot", "output", "classes"),
                        J.obj("role", "added", "action", "svc:java:plugin:spring-aot", "output", "resources"),
                        J.obj("role", "jar", "action", "svc:java:compile", "output", "classes"),
                        dep));
    }

    /** The step reads the program the image starts, whichever table names it; another program is another step. */
    @Test
    void aFrameworksStepIsOfTheImagesMain() throws Exception {
        read("svc", BOOT + "[java.native]\nmain = \"demo.Admin\"\n");
        Shipping.Context c = context("svc", List.of()).withMember(Natives.asked(member("svc")));
        Map<String, Object> admin = step(c, "demo.Admin").action();
        assertThat(spec(admin).get("head").toString())
                .contains("\"mainClass\":\"demo.Admin\"")
                .doesNotContain("demo.Main");
        assertThat(admin.get("key")).isNotEqualTo(step(c, "demo.Main").action().get("key"));
    }

    /** What a framework decides ahead of time may ask for the Java it runs on, so the JDK is keyed. */
    @Test
    void aFrameworksStepIsKeyedOnTheJdkThatRunsIt() throws Exception {
        read("svc", BOOT);
        Shipping.Context c = context("svc", List.of()).withMember(Natives.asked(member("svc")));
        assertThat(step(c, "demo.Main").action())
                .containsEntry("toolchain", "toolchain:jdk:x")
                .containsEntry("toolchainExact", true);
    }

    /** With no main class named, step and image find it where the boot jar does, after it said it can be found. */
    @Test
    void aBootProgramWithoutAMainIsLinkedFromTheOneCompiled() throws Exception {
        read("svc", "[java.spring-boot]\nversion = \"4.1.2\"\n");
        assertThat(choose("svc").members()).containsExactly("svc");
        Shipping.Context c = context("svc", List.of()).withMember(Natives.asked(member("svc")));
        Object after = J.obj("role", "after", "action", "svc:java:jar", "output", "jar");
        Map<String, Object> aot = step(c, null).action();
        assertThat(spec(aot)).containsEntry("scanMain", true);
        assertThat(J.maps(aot, "inputs")).contains(J.map(J.obj("x", after), "x"));

        List<Object> out = new ArrayList<>();
        Natives.image(c, tool(c), null, List.of(), J.obj("offline", true), new ArrayList<>(), out);
        @SuppressWarnings("unchecked")
        Map<String, Object> image = (Map<String, Object>) out.getLast();
        assertThat(spec(image)).containsEntry("scanMain", true).doesNotContainKey("mainClass");
        assertThat(J.maps(image, "inputs")).contains(J.map(J.obj("x", after), "x"));
    }

    @Test
    void aGraalvmOlderThanTheCodeIsRefusedNamingBoth() throws Exception {
        read("plain", MAIN);
        assertThat(refusal("plain", 21))
                .contains(
                        "severity=error",
                        "plain: no GraalVM to link with: the JDK the module builds with, " + dir.resolve("graal")
                                + ", is Java 21, and the code is compiled for Java 25");
    }

    /** A graal line that cannot read the member's classes is the manifest's mistake: nothing is asked of jkd. */
    @Test
    void aGraalLineBelowTheCodeIsRefused() throws Exception {
        read("plain", MAIN + "[java.native]\ngraal = { version = \"21\" }\n");
        assertThat(refusal("plain"))
                .contains("[java.native] graal version = \"21\" is Java 21, and the code is compiled for Java 25");
    }

    /** With none that serves the plan says so and asks jkd for one, once: what jkd could not bind stays an error. */
    @Test
    void aPlanWithoutAGraalvmAsksForTheManifestsOne() throws Exception {
        read("plain", MAIN + "[java.native]\ngraal = { vendor = \"graalce\", version = \"25\", required = true }\n");
        Shipping.Context c = context("plain", List.of());
        List<Object> diags = new ArrayList<>();
        Natives.plan(c, members, repos(), J.obj("offline", true), diags, new ArrayList<>());
        assertThat(diags.toString()).contains("severity=error", "graal requires graalvm-ce-25");
        assertThat(c.picked().needs)
                .containsExactly(J.obj(
                        "member",
                        "plain",
                        "request",
                        J.obj(
                                "kind", "jdk",
                                "role", "native",
                                "request", "=graalvm-ce-25",
                                "level", "25",
                                "features", List.of("native-image"))));

        Path bound = dir.resolve("bound");
        Files.createDirectories(bound.resolve("bin"));
        Files.writeString(bound.resolve("bin").resolve(GraalLauncher.filenames().getFirst()), "");
        Files.writeString(
                bound.resolve("release"),
                "IMPLEMENTOR=\"GraalVM Community\"\nJAVA_VERSION=\"25.0.2\"\nJAVA_RUNTIME_VERSION=\"25.0.2+10\"\n");
        c = context("plain", List.of());
        c.picked().graals.put("plain", bound);
        List<Object> out = new ArrayList<>();
        Natives.plan(c, members, repos(), J.obj("offline", true), new ArrayList<>(), out);
        assertThat(c.picked().needs).isEmpty();
        @SuppressWarnings("unchecked")
        Map<String, Object> image = (Map<String, Object>) out.getLast();
        assertThat(String.valueOf(spec(image).get("launcher"))).startsWith(bound.toString());
        assertThat(image).as("the member stays on its own JDK").containsEntry("toolchain", "toolchain:jdk:x");
    }

    /** What a step may do ahead of an image, which no build of the jar takes from a plugin. */
    @Test
    void aStepTheImageCannotTakeIsNamed() {
        assertThat(Plugins.nativeUnsupported(AOT)).isNull();
        assertThat(Plugins.unsupported(AOT, new PluginDeclarations(List.of(AOT), null, List.of())))
                .contains("contributes classes");
        assertThat(Plugins.nativeUnsupported(new TaskDecl(
                        "s",
                        List.of(),
                        List.of("classes"),
                        List.of("out"),
                        List.of("elsewhere"),
                        List.of(),
                        List.of(),
                        List.of(),
                        List.of(),
                        List.of(),
                        null,
                        false,
                        null,
                        false,
                        null)))
                .contains("contributes elsewhere, which is none of its outputs");
    }

    @Test
    void theApplicationsOwnJarsAreTheMembersAndItsSiblings() {
        assertThat(Natives.ownJars(List.of(
                        J.obj("role", "dependency", "package", "maven:g:a", "version", "1"),
                        J.obj("role", "dependency", "action", "lib:java:jar", "output", "jar"))))
                .containsExactly(0, 2);
    }

    private Programs.Choice choose(String... ids) {
        List<Object> asked = new ArrayList<>();
        for (String id : ids)
            asked.add(J.obj("member", id, "dir", dir.resolve(id).toString()));
        return Natives.choose(J.obj("members", asked, "request", J.obj()), members);
    }

    /** The native action planned for {@code id}. */
    private Map<?, ?> image(String id) throws Exception {
        List<Object> out = new ArrayList<>();
        List<Object> diags = new ArrayList<>();
        Natives.plan(context(id, List.of()), members, repos(), J.obj("offline", true), diags, out);
        assertThat(diags).singleElement().asString().contains("severity=info", "linked with 25 at ");
        assertThat(out).isNotEmpty();
        return (Map<?, ?>) out.getLast();
    }

    private Plugins.NativeStep step(Shipping.Context c, @Nullable String main) throws Exception {
        ActivePlugin boot = ActivePlugins.packager(c.m().build(), c.m().dir()).orElseThrow();
        assertThat(Plugins.nativeImageStep(boot)).isEqualTo("spring-aot");
        return Plugins.nativeStep(
                c,
                main,
                boot,
                new PluginCode(List.of(), "digest", null),
                new PluginDeclarations(List.of(AOT), null, List.of()),
                AOT,
                members,
                repos());
    }

    private static NativeTool.Found tool(Shipping.Context c) throws Exception {
        return NativeTool.find(Path.of(c.jdk().home()), c.env(), null, Natives.ask(c.m()), c.picked().readFiles);
    }

    /** The worker's spec of {@code action}. */
    private static Map<String, Object> spec(Map<String, Object> action) {
        return J.map(J.map(J.map(action, "run"), "worker"), "spec");
    }

    private String refusal(String id) throws Exception {
        return refusal(id, 25);
    }

    /** What {@code id}'s native executable is refused with on a GraalVM of {@code java}; nothing is planned for it. */
    private String refusal(String id, int java) throws Exception {
        List<Object> out = new ArrayList<>();
        List<Object> diags = new ArrayList<>();
        Natives.plan(context(id, List.of(), java), members, repos(), J.obj("offline", true), diags, out);
        assertThat(out).isEmpty();
        assertThat(diags).hasSize(1);
        return diags.getFirst().toString();
    }

    /** An empty repository of the test's own: what is planned here fetches nothing. */
    private RepoGroup repos() {
        return RepoGroup.of(
                new MavenRepo("local", dir.resolve("repo").toUri(), new Http(), new Cas(dir.resolve("cas"))));
    }

    private Members.Member member(String id) {
        Members.Member m = members.get(id);
        assertThat(m).isNotNull();
        return m;
    }

    /** {@code id}'s shipping context, on a GraalVM that is only a file. */
    private Shipping.Context context(String id, List<Object> runtimeDeps) throws Exception {
        return context(id, runtimeDeps, 25);
    }

    private Shipping.Context context(String id, List<Object> runtimeDeps, int java) throws Exception {
        return context(id, runtimeDeps, java, Lockfile.EMPTY, List.of());
    }

    private Shipping.Context context(
            String id, List<Object> runtimeDeps, int java, Lockfile lock, List<Resolutions.Pkg> runtime)
            throws Exception {
        Path graal = dir.resolve("graal");
        Files.createDirectories(graal.resolve("bin"));
        Files.writeString(graal.resolve("bin").resolve(GraalLauncher.filenames().getFirst()), "");
        Files.writeString(graal.resolve("release"), "JAVA_VERSION=\"" + java + "\"\n");
        Members.Member m = member(id);
        return new Shipping.Context(
                m,
                new Resolutions(members),
                m.build(),
                new Resolutions.Resolved(
                        lock, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), runtime, List.of(),
                        false, false),
                "toolchain:jdk:x",
                new Planner.Jdk("toolchain:jdk:x", graal.toString()),
                "code",
                Planner.prefix(m) + "java:compile",
                Planner.prefix(m) + "java:jar",
                runtimeDeps,
                Planner.mainClass(m),
                Set.of(),
                Map.of(),
                List.of(),
                List.of(),
                PluginProvided.Lane.NONE,
                Map.of(),
                new Planner.Picked(TestPick.of(Map.of()), new ArrayList<>()));
    }

    private void read(String name, String body) throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n" + body);
        Map<String, Object> r = members.read(J.obj(
                "member",
                name,
                "dir",
                d.toString(),
                "version",
                "1.0.0",
                "workspace",
                List.of(J.obj("member", name, "name", name, "packs", List.of("java"))),
                "tables",
                J.obj("java", body.contains("[java.native]") ? J.obj("native", J.obj("x", "y")) : J.obj()),
                "rootTables",
                J.obj("java", J.obj("group", "demo"))));
        assertThat(J.maps(r, "diagnostics")).as("%s", r.get("diagnostics")).isEmpty();
    }
}
