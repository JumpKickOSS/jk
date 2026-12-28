// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
                assertThat(d.get("manifestKey")).isEqualTo("java.dependencies.lib");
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
            assertThat(ids(m)).isEqualTo(Map.of(Scope.MAIN, List.of("@lib")));
            assertThat(main).singleElement().satisfies(d -> {
                assertThat(d.isWorkspace()).isTrue();
                assertThat(d.workspaceName()).isEqualTo("lib");
                assertThat(d.kind()).isEqualTo(DependencyKind.MAIN);
            });
        }
    }

    /** {@code lib = <dep>} of a git repository: asked for as an include, then an edge onto @lib. */
    static Stream<Arguments> gitCases() {
        return Stream.of(
                Arguments.of("{ git = \"file:///r/lib\", tag = \"v1.0.0\" }", "tag:v1.0.0", null),
                Arguments.of("{ git = \"file:///r/lib\", branch = \"main\" }", "branch:main", null),
                Arguments.of(
                        "{ git = \"file:///r/lib\", rev = \"0123abcd\", path = \"core\" }", "rev:0123abcd", "core"));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("gitCases")
    void aGitDependency(String dep, String ref, @Nullable String path, @TempDir Path base) throws Exception {
        Path app = base.resolve("app");
        Path lib = base.resolve("co");
        Files.createDirectories(app);
        Files.createDirectories(lib);
        Files.writeString(lib.resolve("jk.toml"), "name = \"lib\"\nversion = \"2.0.0\"\n");
        Files.writeString(
                app.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.dependencies]\nlib = " + dep + "\n");
        Object own = J.obj("member", "app", "name", "app", "dir", app.toString(), "packs", List.of("java"));

        Members first = new Members(() -> "s");
        Map<String, Object> r =
                first.read(J.obj("member", "app", "dir", app.toString(), "version", "1.0", "workspace", List.of(own)));
        assertThat(J.maps(r, "diagnostics")).noneMatch(d -> "error".equals(d.get("severity")));
        assertThat(J.maps(r, "includes"))
                .containsExactly(J.obj("name", "lib", "git", "file:///r/lib", "ref", ref, "path", path));
        assertThat(first.get("app").build().dependencies().of(Scope.MAIN)).isEmpty();

        Members then = new Members(() -> "s");
        Object included = J.obj(
                "member", "@lib", "name", "lib", "dir", lib.toString(), "packs", List.of("java"), "included", true);
        r = then.read(
                J.obj("member", "app", "dir", app.toString(), "version", "1.0", "workspace", List.of(own, included)));
        assertThat(J.maps(r, "includes")).isEmpty();
        assertThat(J.strs(r, "dependsOn")).containsExactly("@lib");
        assertThat(then.get("app").build().dependencies().of(Scope.MAIN))
                .singleElement()
                .satisfies(d -> assertThat(d.workspaceName()).isEqualTo("lib"));

        // One the graph reaches is a sibling in the scopes that reach it.
        SourceDeps.Provider provider = new SourceDeps.Provider("org.lib:other", "@other", "other", "1.0");
        assertThat(ids(then.reach("app", Map.of(provider, Set.of(Scope.PROVIDED)))))
                .isEqualTo(Map.of(Scope.MAIN, List.of("@lib"), Scope.PROVIDED, List.of("@other")));
        assertThat(then.reach("app", Map.of(provider, Set.of(Scope.MAIN))).siblings(Set.of(Scope.MAIN)))
                .containsExactly("@lib", "@other");
    }

    @Test
    void aSignedGitDependencyIsRefused(@TempDir Path base) throws Exception {
        Path app = base.resolve("app");
        Files.createDirectories(app);
        Files.writeString(
                app.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.dependencies]\n"
                        + "lib = { git = \"file:///r/lib\", tag = \"v1\", verify-signed = true }\n");
        Map<String, Object> r = new Members(() -> "s")
                .read(J.obj(
                        "member",
                        "app",
                        "dir",
                        app.toString(),
                        "version",
                        "1.0",
                        "workspace",
                        List.of(J.obj(
                                "member", "app", "name", "app", "dir", app.toString(), "packs", List.of("java")))));
        assertThat(J.maps(r, "diagnostics"))
                .filteredOn(d -> "error".equals(d.get("severity")))
                .singleElement()
                .satisfies(d -> assertThat((String) d.get("message")).contains("verify-signed is not built"));
        assertThat(J.maps(r, "includes")).isEmpty();
    }

    /**
     * {@code [java.includes] plat = "../plat"}: asked for as an include, then {@code org.lib:lib}
     * becomes an edge onto {@code @plat/lib}, with a warning that the version written is not the
     * source's.
     */
    @Test
    void anIncludedWorkspaceServesItsCoordinates(@TempDir Path base) throws Exception {
        Path app = base.resolve("app");
        Path plat = base.resolve("plat");
        Path lib = plat.resolve("lib");
        Files.createDirectories(app);
        Files.createDirectories(lib);
        Files.writeString(
                plat.resolve("jk.toml"), "name = \"plat\"\nversion = \"2.0.0\"\n[java]\ngroup = \"org.lib\"\n");
        Files.writeString(lib.resolve("jk.toml"), "name = \"lib\"\n");
        Files.writeString(
                app.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.includes]\nplat = \"../plat\"\n"
                        + "[java.dependencies]\nlib = \"org.lib:lib:1.0.0\"\nother = \"org.other:other:1.0.0\"\n");
        Object tables = J.obj("java", J.obj("includes", J.obj("plat", "../plat")));
        Object own = J.obj("member", "app", "name", "app", "dir", app.toString(), "packs", List.of("java"));

        Members first = new Members(() -> "s");
        Map<String, Object> r = first.read(J.obj(
                "member", "app", "dir", app.toString(), "version", "1.0", "tables", tables, "workspace", List.of(own)));
        assertThat(J.maps(r, "diagnostics")).noneMatch(d -> "error".equals(d.get("severity")));
        assertThat(J.maps(r, "includes")).containsExactly(J.obj("name", "plat", "dir", plat.toString()));

        Members then = new Members(() -> "s");
        Object included = J.obj(
                "member",
                "@plat/lib",
                "name",
                "lib",
                "dir",
                lib.toString(),
                "packs",
                List.of("java"),
                "included",
                true);
        r = then.read(J.obj(
                "member",
                "app",
                "dir",
                app.toString(),
                "version",
                "1.0",
                "tables",
                tables,
                "workspace",
                List.of(own, included)));
        assertThat(J.maps(r, "includes")).isEmpty();
        assertThat(J.strs(r, "dependsOn")).containsExactly("@plat/lib");
        assertThat(J.maps(r, "diagnostics")).singleElement().satisfies(d -> {
            assertThat(d.get("severity")).isEqualTo("warning");
            assertThat((String) d.get("message"))
                    .contains("org.lib:lib 1.0.0 is built from source by @plat/lib, which is version 2.0.0");
        });
        assertThat(then.get("app").build().dependencies().of(Scope.MAIN))
                .extracting(d -> d.isWorkspace() ? "workspace:" + d.workspaceName() : d.module())
                .containsExactly("workspace:lib", "org.other:other");
    }

    @Test
    void aGitUrlJkDoesNotFetchIsRefusedWithoutRepeatingIt() {
        for (String bad : List.of(
                "https://user:SECRET@example.com/r.git",
                "https://SECRET@example.com/r.git",
                "ssh://u:SECRET@example.com/r.git",
                "https://example.com/r.git?access_token=SECRET",
                "https://example.com/r.git#SECRET",
                "../../../SECRET",
                "/srv/SECRET",
                "C:\\SECRET",
                "file://../SECRET")) {
            assertThat(SourceDeps.urlProblem(bad)).as(bad).isNotNull().doesNotContain("SECRET");
        }
        for (String good : List.of(
                "ssh://git@example.com/r.git",
                "git@example.com:org/r.git",
                "https://example.com/a@b/r.git",
                "file:///r/lib")) {
            assertThat(SourceDeps.urlProblem(good)).as(good).isNull();
        }
        assertThat(SourceDeps.urlProblem("../x")).contains("path dependency").contains("file://");
    }

    /** An included project's path onto the member that includes it is an edge (jkd names the cycle), not a refusal. */
    @Test
    void anIncludedProjectsPathOntoAMemberIsAnEdge(@TempDir Path base) throws Exception {
        Path app = base.resolve("app");
        Path lib = base.resolve("lib");
        Files.createDirectories(app);
        Files.createDirectories(lib);
        Files.writeString(app.resolve("jk.toml"), "name = \"app\"\n");
        Files.writeString(
                lib.resolve("jk.toml"),
                "name = \"lib\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.dependencies]\napp = { path = \"../app\" }\n");
        List<Object> workspace = List.of(
                J.obj("member", ".", "name", "app", "dir", app.toString(), "packs", List.of("java")),
                J.obj(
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
        Map<String, Object> r = new Members(() -> "s")
                .read(J.obj("member", "@lib", "dir", lib.toString(), "version", "1.0", "workspace", workspace));
        assertThat(J.maps(r, "diagnostics")).noneMatch(d -> "error".equals(d.get("severity")));
        assertThat(J.strs(r, "dependsOn")).containsExactly(".");
    }

    @Test
    void anIncludedMemberReadsAsItsOwnProjectsRoot() {
        assertThat(SourceDeps.ownId("@lib")).isEqualTo(".");
        assertThat(SourceDeps.ownId("@plat/core")).isEqualTo("core");
        assertThat(SourceDeps.ownId("@plat/x/y")).isEqualTo("x/y");
        assertThat(SourceDeps.ownId("app")).isEqualTo("app");
        assertThat(SourceDeps.ownId(".")).isEqualTo(".");
    }

    /** The siblings of {@code m} by the scope that names them. */
    private static Map<Scope, List<String>> ids(Members.Member m) {
        Map<Scope, List<String>> out = new EnumMap<>(Scope.class);
        m.siblings()
                .forEach((scope, siblings) -> out.put(
                        scope, siblings.stream().map(Members.Sibling::id).toList()));
        return out;
    }
}
