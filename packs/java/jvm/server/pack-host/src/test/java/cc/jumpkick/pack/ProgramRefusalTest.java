// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.lock.Lockfile;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@code jk run} of a member in a directory {@code java} cannot read plans no program and says why. */
class ProgramRefusalTest {

    private final String saved = System.getProperty("sun.jnu.encoding");

    @TempDir
    Path tmp;

    @BeforeEach
    void theSystemsEncodingIsAWindowsCodePage() {
        System.setProperty("sun.jnu.encoding", "Cp1252");
    }

    @AfterEach
    void restore() {
        System.setProperty("sun.jnu.encoding", saved);
    }

    @Test
    void a_member_whose_directory_java_cannot_read_has_no_program() throws Exception {
        List<Object> diags = new ArrayList<>();
        assertThat(program("\u65e5\u672c", diags)).isEmpty();
        assertThat(diags)
                .singleElement()
                .satisfies(d -> assertThat(String.valueOf(d))
                        .contains("java:run", "\u65e5\u672c: java cannot read it in the system encoding windows-1252"));
    }

    @Test
    void letters_of_the_encoding_are_planned() throws Exception {
        List<Object> diags = new ArrayList<>();
        assertThat(program("J\u00f6rg", diags)).hasSize(1);
        assertThat(diags).isEmpty();
    }

    private List<Object> program(String name, List<Object> diags) throws Exception {
        Path dir = Files.createDirectories(tmp.resolve(name));
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.application]\nmain = \"g.Main\"\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "app", "dir", dir.toString(), "version", "1.0", "workspace", List.of()));
        Resolutions.Resolved none = new Resolutions.Resolved(
                null, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                false, false);
        Planner.Jdk jdk = new Planner.Jdk("toolchain:jdk:x", "25");
        MemberActions actions = new MemberActions(
                new MemberActions.Seams(
                        members, null, new SiblingGraph(members), "code", null, diags, List.of(), 1, false),
                members.require("app", dir),
                none,
                "toolchain:jdk:x",
                jdk,
                jdk,
                jdk,
                Planner.Want.of("run", Map.of()),
                null);
        List<Object> out = new ArrayList<>();
        PackageActions.program(actions, null, out);
        return out;
    }

    /** Maven's exec:java and Gradle's run leave out what is provided too; the failure says what is not there. */
    @Test
    void whatIsProvidedIsNamedWhereTheProgramFails() {
        String head = "name = \"app\"\nversion = \"1\"\n[java]\ngroup = \"g\"\nversion = 21\n";
        String provided = head + "[java.provided-dependencies]\n";
        Resolutions.Pkg there =
                new Resolutions.Pkg("maven:org.x:there", "1", "c", "a.jar", null, null, "sha256:0", 1, null);
        List<Resolutions.Pkg> none = List.of();
        Resolutions.Resolved r = new Resolutions.Resolved(
                Lockfile.EMPTY, none, none, none, none, none, none, none, List.of(there), none, false, false);

        assertThat(PackageActions.notThere(JkBuildParser.parse(head), r)).isNull();
        assertThat(PackageActions.notThere(
                        JkBuildParser.parse(provided
                                + "servlet = \"org.x:servlet:1\"\nthere = \"org.x:there:1\"\n"
                                + "lombok = { group = \"org.x\", version = \"1\", optional = true }\n"),
                        r))
                .isEqualTo("provided, so not on its class path: servlet");
        StringBuilder many = new StringBuilder(provided);
        for (int i = 0; i < 12; i++) many.append("library-" + i + " = \"org.x:library-" + i + ":1\"\n");
        assertThat(PackageActions.notThere(JkBuildParser.parse(many.toString()), r))
                .hasSizeLessThanOrEqualTo(70)
                .isEqualTo("provided, so not on its class path: library-0 and 11 more");
    }
}
