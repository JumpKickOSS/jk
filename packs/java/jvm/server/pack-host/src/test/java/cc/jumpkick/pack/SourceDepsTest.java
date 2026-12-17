// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

/** A path dependency: asked for as an include, an edge onto the included member once it is, or refused. */
class SourceDepsTest {

    /** What member/read answers for {@code app} with {@code lib = <dep>} beside the members listed. */
    record Case(
            String name,
            String dep,
            boolean libIncluded,
            @Nullable String include,
            @Nullable String error) {
        @Override
        public String toString() {
            return name;
        }
    }

    static Stream<Arguments> cases() {
        return Stream.of(
                        new Case("not yet included", "{ path = \"../lib\" }", false, "lib", null),
                        new Case("included", "{ path = \"../lib\" }", true, null, null),
                        new Case("no directory", "{ path = \"../gone\" }", false, null, "is no directory"),
                        new Case("no jk.toml", "{ path = \"../bare\" }", false, null, "holds no jk.toml"),
                        new Case(
                                "a member of the workspace",
                                "{ path = \"../core\" }",
                                false,
                                null,
                                "names member core of this workspace: write lib.workspace = true"))
                .map(Arguments::of);
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("cases")
    void aPathDependency(Case c, @TempDir Path base) throws Exception {
        Path app = base.resolve("app");
        Path lib = base.resolve("lib");
        Path core = base.resolve("core");
        Files.createDirectories(app);
        Files.createDirectories(lib);
        Files.createDirectories(core);
        Files.createDirectories(base.resolve("bare"));
        Files.writeString(lib.resolve("jk.toml"), "name = \"lib\"\nversion = \"2.0.0\"\n[java]\ngroup = \"org.lib\"\n");
        Files.writeString(core.resolve("jk.toml"), "name = \"core\"\n");
        Files.writeString(
                app.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.dependencies]\nlib = " + c.dep() + "\n");
        List<Object> workspace = new ArrayList<>(List.of(
                J.obj("member", "app", "name", "app", "dir", app.toString(), "packs", List.of("java")),
                J.obj("member", "core", "name", "core", "dir", core.toString(), "packs", List.of("java"))));
        if (c.libIncluded()) {
            workspace.add(J.obj(
                    "member",
                    "@lib",
                    "name",
                    "lib",
                    "dir",
                    lib.toString(),
                    "packs",
                    List.of("java"),
                    "included",
                    true));
        }
        Members members = new Members(() -> "s");
        Map<String, Object> r =
                members.read(J.obj("member", "app", "dir", app.toString(), "version", "1.0", "workspace", workspace));

        List<Map<String, Object>> errors = J.maps(r, "diagnostics").stream()
                .filter(d -> "error".equals(d.get("severity")))
                .toList();
        if (c.error() != null) {
            assertThat(errors).singleElement().satisfies(d -> {
                assertThat((String) d.get("message")).contains(c.error());
                assertThat(d.get("manifestKey")).isEqualTo("dependencies.lib");
            });
            assertThat(J.maps(r, "includes")).isEmpty();
            return;
        }
        assertThat(errors).isEmpty();
        // Whatever the answer, it says it read the project's manifest: jkd reads the member again
        // when the project appears, moves away or changes.
        assertThat(J.strs(J.map(r, "reads"), "files"))
                .contains(lib.resolve("jk.toml").toString());
        Members.Member m = members.get("app");
        List<Dependency> main = m.build().dependencies().of(Scope.MAIN);
        if (c.include() != null) {
            assertThat(J.maps(r, "includes")).containsExactly(J.obj("name", c.include(), "dir", lib.toString()));
            assertThat(J.strs(r, "dependsOn")).isEmpty();
            assertThat(main).noneMatch(Dependency::isPath);
        } else {
            assertThat(J.maps(r, "includes")).isEmpty();
            assertThat(J.strs(r, "dependsOn")).containsExactly("@lib");
            assertThat(m.mainSiblings()).containsExactly("@lib");
            assertThat(main).singleElement().satisfies(d -> {
                assertThat(d.isWorkspace()).isTrue();
                assertThat(d.workspaceName()).isEqualTo("lib");
                assertThat(d.kind()).isEqualTo(DependencyKind.MAIN);
            });
        }
    }

    @Test
    void anIncludedMemberReadsAsItsOwnProjectsRoot() {
        assertThat(SourceDeps.ownId("@lib")).isEqualTo(".");
        assertThat(SourceDeps.ownId("@plat/core")).isEqualTo("core");
        assertThat(SourceDeps.ownId("@plat/x/y")).isEqualTo("x/y");
        assertThat(SourceDeps.ownId("app")).isEqualTo("app");
        assertThat(SourceDeps.ownId(".")).isEqualTo(".");
    }
}
