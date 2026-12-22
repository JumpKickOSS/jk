// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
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

    /**
     * Without the {@code spring-aot} step, which the pack does not run, a Spring Boot image links
     * for minutes and dies as it starts: it is refused, naming the step, and no image is planned.
     */
    @Test
    void anImageThatCouldNotStartIsRefused() throws Exception {
        read("svc", BOOT);
        assertThat(refusal("svc"))
                .contains(
                        "severity=error", "svc: no native image: it cannot start without the output of the spring-aot");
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
        Natives.plan(context(id), J.obj("offline", true), diags, out);
        assertThat(diags).isEmpty();
        assertThat(out).isNotEmpty();
        return (Map<?, ?>) out.getLast();
    }

    /** What {@code id}'s native executable is refused with; nothing is planned for it. */
    private String refusal(String id) throws Exception {
        List<Object> out = new ArrayList<>();
        List<Object> diags = new ArrayList<>();
        Natives.plan(context(id), J.obj("offline", true), diags, out);
        assertThat(out).isEmpty();
        assertThat(diags).hasSize(1);
        return diags.getFirst().toString();
    }

    private Members.Member member(String id) {
        Members.Member m = members.get(id);
        assertThat(m).isNotNull();
        return m;
    }

    /** {@code id}'s shipping context, on a GraalVM that is only a file. */
    private Shipping.Context context(String id) throws Exception {
        Path graal = dir.resolve("graal");
        Files.createDirectories(graal.resolve("bin"));
        Files.writeString(graal.resolve("bin").resolve(GraalLauncher.filenames().getFirst()), "");
        Members.Member m = member(id);
        Lockfile lock = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.74.0"
                resolution-algorithm = "pubgrub-v1"
                """);
        return new Shipping.Context(
                m,
                m.build(),
                new Resolutions.Resolved(
                        lock, "", List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false),
                "toolchain:jdk:x",
                new Planner.Jdk("toolchain:jdk:x", graal.toString()),
                "code",
                Planner.prefix(m) + "java:compile",
                Planner.prefix(m) + "java:jar",
                List.of(),
                Planner.mainClass(m),
                Set.of(),
                Map.of(),
                List.of(),
                List.of(),
                Map.of(),
                new TreeSet<>());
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
