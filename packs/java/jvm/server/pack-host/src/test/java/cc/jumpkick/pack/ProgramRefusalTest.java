// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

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
                null, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false,
                false);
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
}
