// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.atomic.AtomicReference;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

class MembersTest {

    @Test
    void aMemberInJkdsFormatReadsWithTheRootsJavaTable(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                        + "[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n[java.test]\nfixtures = true\n");
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        Members.Member m = members.get(".");
        assertThat(m.release()).isEqualTo(21);
        assertThat(m.group()).isEqualTo("g");
        assertThat(m.build().build().fixtures()).isNotNull();
    }

    /**
     * Every build but a release is the next release's snapshot: a member's outputs carry its declared
     * version plus {@code -SNAPSHOT} unless the request ships a release (jkd's verdict, bound for the
     * request by {@link Rpc#scoped}); member/read answers the declared version either way.
     */
    @Test
    void aMembersOutputsCarryTheSnapshotVersionUnlessTheRequestShipsARelease(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\n");
        Members members = new Members(() -> "s");
        Map<String, Object> read = J.obj("member", ".", "dir", dir.toString(), "version", "1.4.7");
        Map<String, Object> r = Rpc.scoped(J.obj("request", J.obj("release", true)), () -> members.read(read));
        assertThat(r.get("version")).isEqualTo("1.4.7");
        Members.Member m = members.get(".");
        assertThat(m.declaredVersion()).isEqualTo("1.4.7");
        assertThat(m.version()).isEqualTo("1.4.7-SNAPSHOT");
        Map<String, Object> release = J.obj("request", J.obj("release", true));
        assertThat(Rpc.release(release)).isTrue();
        assertThat(Rpc.scoped(release, m::version)).isEqualTo("1.4.7");
        assertThat(Rpc.scoped(J.obj("request", J.obj("offline", true)), m::version))
                .isEqualTo("1.4.7-SNAPSHOT");
        assertThat(m.withBuild(m.build()).version()).isEqualTo("1.4.7-SNAPSHOT");
    }

    @Test
    void aDeclaredSnapshotIsNotQualifiedTwice(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", ".", "dir", dir.toString(), "version", "2.0.0-SNAPSHOT"));
        Members.Member m = members.get(".");
        assertThat(m.version()).isEqualTo("2.0.0-SNAPSHOT");
        assertThat(Rpc.scoped(J.obj("request", J.obj("release", true)), m::version))
                .isEqualTo("2.0.0-SNAPSHOT");
    }

    /**
     * A kept answer holds only while the member's layout reads as it did: tests moved from an
     * {@code extra-src} root into {@code src/test/java} make an {@code auto} layout traditional, under
     * the same manifests' stamp. The host once kept the simple layout, and {@code jk test -S}
     * answered No Tests Matched until jkd restarted.
     */
    @Test
    void anAnswerIsReadAgainWhenTheLayoutMoved(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\n[java.test]\nextra-src = [\"qa\"]\n");
        Files.createDirectories(dir.resolve("qa/com/example"));
        Members members = new Members(() -> "s");
        Map<String, Object> p = J.obj("member", ".", "dir", dir.toString());
        members.read(p);
        assertThat(members.get(".").simpleLayout()).isTrue();
        Files.createDirectories(dir.resolve("src/test/java/com/example"));
        members.read(p);
        assertThat(members.get(".").simpleLayout()).as("src/test/java appeared").isFalse();
        assertThat(Planner.Layout.of(members.get(".")).testJava())
                .containsExactly("src/test/java", "src/test/groovy", "src/test/scala");
    }

    @Test
    void anAnswerIsKeptWhileTheStampHolds(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\n");
        AtomicReference<String> stamp = new AtomicReference<>("a");
        Members members = new Members(stamp::get);
        Map<String, Object> p = J.obj("member", ".", "dir", dir.toString());
        Map<String, Object> first = members.read(p);
        assertThat(members.read(p)).isSameAs(first);
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 21\n");
        stamp.set("b");
        assertThat(members.read(p)).isNotSameAs(first);
        assertThat(members.get(".").release()).isEqualTo(21);
    }

    /**
     * gson's import: a member's {@code junit.workspace = true} names no member but the root's
     * {@code [workspace.java.dependencies]} pin (a parent POM's dependencyManagement), which is its
     * coordinate; a name the root does not pin stays a refusal.
     */
    @Test
    void aWorkspaceReferenceTakesTheRootsCatalogPin(@TempDir Path dir) throws Exception {
        Path member = Files.createDirectories(dir.resolve("gson"));
        Files.writeString(
                member.resolve("jk.toml"),
                "name = \"gson\"\n[java]\nversion = 17\n"
                        + "[java.test-dependencies]\njunit.workspace = true\ntruth.workspace = true\n");
        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "1.0"

                [java]
                group = "g"

                [workspace]
                members = ["gson"]

                [workspace.java.dependencies]
                junit = "junit:junit:4.13.2"
                truth = { group = "com.google.truth", version = "1.4.4" }
                """);
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj("member", "gson", "dir", member.toString(), "version", "2.13.2"));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        var pins = requireNonNull(members.root(members.require("gson", member)).workspace())
                .dependencies();
        assertThat(pins).as("the catalog the references are folded with").containsOnlyKeys("junit", "truth");
        assertThat(pins.get("truth").module()).isEqualTo("com.google.truth:truth");

        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "1.0"

                [java]
                group = "g"

                [workspace]
                members = ["gson"]

                [workspace.java.dependencies]
                junit = "junit:junit:4.13.2"
                """);
        Map<String, Object> unpinned =
                new Members(() -> "s").read(J.obj("member", "gson", "dir", member.toString(), "version", "2.13.2"));
        assertThat(J.maps(unpinned, "diagnostics"))
                .extracting(d -> d.get("message"))
                .containsExactly("truth.workspace = true names no Java member of this workspace");
    }

    /**
     * jk's own table form of a catalog entry, {@code { group, name, version, exclude }} with the
     * key as the artifact when {@code name} is absent, is the catalog's pin as the string forms are.
     */
    @Test
    void aWorkspaceReferenceTakesACatalogTable(@TempDir Path dir) throws Exception {
        Path member = Files.createDirectories(dir.resolve("api"));
        Files.writeString(
                member.resolve("jk.toml"),
                "name = \"api\"\n[java]\nversion = 25\n[java.dependencies]\nhamcrest.workspace = true\n"
                        + "[java.test-dependencies]\njupiter.workspace = true\n");
        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "1.0"

                [java]
                group = "g"

                [workspace]
                members = ["api"]

                [workspace.java.dependencies]
                hamcrest = { group = "org.hamcrest", version = "3.0" }
                jupiter = { group = "org.junit.jupiter", name = "junit-jupiter", version = "6.1.3", exclude = ["org.apiguardian:apiguardian-api"] }
                """);
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj("member", "api", "dir", member.toString(), "version", "0.1.0"));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        var pins = requireNonNull(members.root(members.require("api", member)).workspace())
                .dependencies();
        assertThat(pins.get("jupiter").module()).isEqualTo("org.junit.jupiter:junit-jupiter");
        assertThat(pins.get("jupiter").exclusions()).containsExactly("org.apiguardian:apiguardian-api");
        assertThat(pins.get("hamcrest").module()).isEqualTo("org.hamcrest:hamcrest");
    }

    /**
     * A workspace's catalog names libraries by jk's short names
     * ({@code junit-jupiter = "6.1.3"}, {@code { version = … }}), whose module the catalog of
     * libraries gives; a short name no catalog knows stays a refusal.
     */
    @Test
    void aWorkspaceReferenceTakesACatalogShortName(@TempDir Path dir) throws Exception {
        Path member = Files.createDirectories(dir.resolve("api"));
        Files.writeString(
                member.resolve("jk.toml"),
                "name = \"api\"\n[java]\nversion = 25\n[java.dependencies]\njspecify.workspace = true\n"
                        + "[java.test-dependencies]\njunit-jupiter.workspace = true\n");
        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "1.0"

                [java]
                group = "g"

                [workspace]
                members = ["api"]

                [workspace.java.dependencies]
                jspecify = "1.0.1"
                junit-jupiter = { version = "6.1.3" }
                """);
        Map<String, Object> r =
                new Members(() -> "s").read(J.obj("member", "api", "dir", member.toString(), "version", "0.1.0"));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
    }

    /**
     * The root's BOMs and managed pins ({@code [java.platform-dependencies]}, {@code
     * [java.managed-dependencies]}), which jk's model folds into every member's solve: a member's
     * {@code spring-boot-starter = "managed"} is solved under the root's Spring Boot BOM.
     */
    @Test
    void theRootsBomsAreFoldedIntoEveryMember(@TempDir Path dir) throws Exception {
        Path member = Files.createDirectories(dir.resolve("service"));
        Files.writeString(
                member.resolve("jk.toml"),
                "name = \"service\"\n[java]\nversion = 25\n[java.dependencies]\nspring-boot-starter = \"managed\"\n");
        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "1.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["service"]

                [java.platform-dependencies]
                spring-boot-dependencies = "4.1.2"

                [java.managed-dependencies]
                jspecify = "1.0.1"
                """);
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "service", "dir", member.toString(), "version", "0.1.0"));
        JkBuild root = members.root(members.require("service", member));
        assertThat(Members.folds(root)).isTrue();
        assertThat(root.dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::module)
                .containsExactly("org.springframework.boot:spring-boot-dependencies");
        assertThat(root.dependencies().of(Scope.MANAGED))
                .extracting(Dependency::module)
                .containsExactly("org.jspecify:jspecify");
    }

    /**
     * guava-gwt's {@code guava-testlib-tests = { workspace = true, name = "guava-testlib" }}: the
     * reference names its sibling by {@code name}, not by its key, as jk's model reads it.
     */
    @Test
    void aWorkspaceReferenceNamesItsSiblingByItsName(@TempDir Path dir) throws Exception {
        Path gwt = Files.createDirectories(dir.resolve("guava-gwt"));
        Files.writeString(
                gwt.resolve("jk.toml"),
                "name = \"guava-gwt\"\n[java]\nversion = 17\n[java.test-dependencies]\n"
                        + "guava-testlib-tests = { workspace = true, name = \"guava-testlib\" }\n");
        Map<String, Object> r = new Members(() -> "s")
                .read(J.obj(
                        "member",
                        "guava-gwt",
                        "dir",
                        gwt.toString(),
                        "version",
                        "33.5.0",
                        "workspace",
                        List.of(
                                J.obj("member", "guava-gwt", "name", "guava-gwt", "packs", List.of("java")),
                                J.obj("member", "guava-testlib", "name", "guava-testlib", "packs", List.of("java")))));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        assertThat(J.strs(r, "dependsOn")).containsExactly("guava-testlib");
    }

    /** What {@code consumer}, whose one table names lib, has on each class path: [lib, base], or nothing. */
    static Stream<Arguments> scopedMembers() {
        return Stream.of(
                //            table       compile tests' compile, run ships  jk run  the POM's scope
                Arguments.of("", true, true, true, true, true, Scope.MAIN),
                Arguments.of("export-", true, true, true, true, true, Scope.EXPORT),
                Arguments.of("runtime-", false, false, true, true, true, Scope.RUNTIME),
                Arguments.of("provided-", true, true, true, false, false, Scope.PROVIDED),
                Arguments.of("dev-", false, false, false, false, true, null),
                Arguments.of("test-dev-", false, true, true, false, true, null),
                Arguments.of("test-", false, true, true, false, false, null));
    }

    /**
     * A member is on the class paths of its consumer that hold a package of the same table, with the
     * main and runtime members below it, and it is built first whichever they are. What builds on the
     * consumer has it where main and runtime edges are passed on, as Maven has it.
     */
    @ParameterizedTest(name = "[java.{0}dependencies]")
    @MethodSource("scopedMembers")
    void aMemberIsOnTheClassPathsOfItsTable(
            String table,
            boolean compiles,
            boolean compilesTests,
            boolean tests,
            boolean ships,
            boolean runs,
            @Nullable Scope pom,
            @TempDir Path dir)
            throws Exception {
        Map<String, String> tables = new LinkedHashMap<>();
        tables.put("base", "");
        tables.put("extra", "");
        tables.put(
                "lib",
                "[java.dependencies]\nbase.workspace = true\n[java.runtime-dependencies]\nextra.workspace = true\n");
        tables.put("mid", "[java." + table + "dependencies]\nlib.workspace = true\n");
        tables.put("app", "[java.dependencies]\nmid.workspace = true\n");
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"1.0\"\n[java]\ngroup = \"g\"\nversion = 21\n[workspace]\nmembers = [\""
                        + String.join("\", \"", tables.keySet()) + "\"]\n");
        List<Object> listed = new ArrayList<>();
        for (String n : tables.keySet()) listed.add(J.obj("member", n, "name", n, "packs", List.of("java")));
        Members members = new Members(() -> "s");
        Map<String, List<String>> dependsOn = new TreeMap<>();
        for (Map.Entry<String, String> e : tables.entrySet()) {
            String n = e.getKey();
            Path member = Files.createDirectories(dir.resolve(n));
            Files.writeString(
                    member.resolve("jk.toml"),
                    "name = \"" + n + "\"\nversion = \"1.0\"\n[java]\ngroup = \"g\"\nversion = 21\n" + e.getValue());
            Map<String, Object> r =
                    members.read(J.obj("member", n, "dir", member.toString(), "version", "1.0", "workspace", listed));
            assertThat(J.maps(r, "diagnostics")).as(n).isEmpty();
            dependsOn.put(n, J.strs(r, "dependsOn"));
        }
        assertThat(dependsOn.get("mid")).containsExactly("lib");
        assertThat(members.reaches("app", "extra")).isTrue();

        List<String> none = List.of();
        List<String> run = List.of("lib", "base", "extra");
        // Below a provided or test entry a runtime one is as that entry is, a package or a member, as in Maven.
        List<String> compiled =
                List.of("provided-", "test-", "test-dev-").contains(table) ? run : List.of("lib", "base");
        assertThat(closure(members, "mid", ClasspathResolver.COMPILE_MAIN)).isEqualTo(compiles ? compiled : none);
        assertThat(closure(members, "mid", ClasspathResolver.COMPILE_TEST)).isEqualTo(compilesTests ? compiled : none);
        assertThat(closure(members, "mid", ClasspathResolver.TEST)).isEqualTo(tests ? run : none);
        assertThat(closure(members, "mid", ClasspathResolver.RUNTIME)).isEqualTo(ships ? run : none);
        assertThat(closure(members, "mid", ClasspathResolver.RUN)).isEqualTo(runs ? run : none);
        assertThat(closure(members, "app", ClasspathResolver.COMPILE_MAIN))
                .containsExactlyElementsOf(compiles && ships ? List.of("mid", "lib", "base") : List.of("mid"));
        assertThat(closure(members, "app", ClasspathResolver.RUN))
                .containsExactlyElementsOf(ships ? List.of("mid", "lib", "base", "extra") : List.of("mid"));

        SiblingGraph graph = new SiblingGraph(members);
        assertThat(graph.runtimeDeps(requireNonNull(members.get("mid")), solved(), List.of()))
                .hasSize(ships ? 3 : 0);

        JkBuild.Dependencies shipped =
                members.shipped(requireNonNull(members.get("mid"))).dependencies();
        for (Scope scope : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED)) {
            assertThat(shipped.of(scope))
                    .as(scope.toString())
                    .extracting(Dependency::module)
                    .containsExactlyElementsOf(scope == pom ? List.of("g:lib") : List.of());
        }
    }

    /** A member two tables name is on the class paths of both, once. */
    @Test
    void aMemberOfTwoTablesIsOnTheClassPathsOfBoth() {
        Members.Member m = new Members.Member(
                "m",
                Path.of("m"),
                JkBuild.builder(new Project("g", "m", "1.0", 21)).build(),
                false,
                "m",
                "1.0",
                Map.of(Scope.RUNTIME, List.of(edge("lib")), Scope.TEST, List.of(edge("lib"), edge("kit"))),
                List.of(),
                List.of(),
                List.of(),
                null);
        assertThat(m.siblings(ClasspathResolver.COMPILE_MAIN)).isEmpty();
        assertThat(m.siblings(ClasspathResolver.RUNTIME)).containsExactly("lib");
        assertThat(m.siblings(ClasspathResolver.COMPILE_TEST)).containsExactly("lib", "kit");
        assertThat(m.siblings(ClasspathResolver.TEST)).containsExactlyInAnyOrder("lib", "kit");
        assertThat(m.dependsOn()).containsExactlyInAnyOrder("lib", "kit");
    }

    private static Members.Sibling edge(String member) {
        return new Members.Sibling(member, Dependency.workspace(member));
    }

    private static List<String> closure(Members members, String id, Set<Scope> scopes) {
        return members.closure(id, scopes).stream().map(Members.Member::id).toList();
    }

    /**
     * The build's declared source excludes reach jkd beside the roots they narrow (guava-gwt: a
     * simple layout whose main root {@code src} holds only the two files its POM keeps out of the
     * compile), so the graph counts those files as ones no build compiles whoever builds the member.
     * The test root and its {@code extra-src}, with no test excludes, get no filter.
     */
    @Test
    void sourceFiltersNameTheExcludesOfTheRootsTheyNarrow(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"gwt\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                        + "[java.build]\nexclude-src = [\"**/ForceGuavaCompilation*\", \"**/DummyJavadocClass*\", \"gen/\"]\n"
                        + "[java.test]\nextra-src = [\"test\"]\n");
        Files.createDirectories(dir.resolve("src/com/google/common"));
        Map<String, Object> r =
                new Members(() -> "s").read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        assertThat(J.strs(r, "sourceRoots")).contains("src", "test");
        List<Map<String, Object>> filters = J.maps(r, "sourceFilters");
        assertThat(filters).extracting(f -> f.get("root")).containsExactly("src");
        assertThat(J.strs(filters.get(0), "ext")).containsExactly(".java");
        assertThat(J.strs(filters.get(0), "exclude"))
                .containsExactly("**/ForceGuavaCompilation*", "**/DummyJavadocClass*", "gen/**");
        assertThat(J.strs(filters.get(0), "include")).isEmpty();
    }

    /** Java beside Kotlin is compiled by nothing, so the graph counts it as such; not where extra-src names it. */
    @Test
    void sourceFiltersKeepOutTheJavaBesideKotlin(@TempDir Path dir) throws Exception {
        String head = "name = \"m\"\n[java]\nversion = 21\ngroup = \"g\"\n";
        Files.createDirectories(dir.resolve("src/main/kotlin/p"));
        for (String[] c : new String[][] {{"", "**"}, {"[java.build]\nextra-src = [\"src/main/kotlin\"]\n", null}}) {
            Files.writeString(dir.resolve("jk.toml"), head + c[0]);
            Map<String, Object> r =
                    new Members(() -> "s").read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
            List<List<String>> excludes = J.maps(r, "sourceFilters").stream()
                    .filter(f -> "src/main/kotlin".equals(f.get("root")))
                    .map(f -> J.strs(f, "exclude"))
                    .toList();
            assertThat(excludes).isEqualTo(c[1] == null ? List.of() : List.of(List.of(c[1])));
            assertThat(J.maps(r, "sourceFilters"))
                    .extracting(f -> f.get("root"))
                    .doesNotContain("src/main/groovy", "src/main/scala", "src/main/java");
        }
    }

    /** The test fixtures' root is one a build that compiles tests compiles; {@code fixtures = false} has none. */
    @Test
    void fixturesRootIsASourceRoot(@TempDir Path dir) throws Exception {
        String head = "name = \"m\"\n[java]\nversion = 21\ngroup = \"g\"\n[java.test]\nfixtures = ";
        Files.createDirectories(dir.resolve("src/main/java/p"));
        for (String[] c : new String[][] {
            {"true", "src/fixtures/java"}, {"\"src/shared/java\"", "src/shared/java"}, {"false", null}
        }) {
            Files.writeString(dir.resolve("jk.toml"), head + c[0] + "\n");
            List<String> roots = J.strs(
                    new Members(() -> "s").read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0")),
                    "sourceRoots");
            if (c[1] == null) assertThat(roots).noneMatch(r -> r.contains("fixtures"));
            else assertThat(roots).contains(c[1]);
        }
    }

    /**
     * A [java.multi-release] entry's root is one the build compiles: its own directory, and, in the
     * main root, the files it includes though the main compile leaves them out.
     */
    @Test
    void multiReleaseRootsAreSourceRoots(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"mr\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                        + "[java.build]\nexclude-src = [\"module-info.java\"]\n"
                        + "[java.multi-release]\n9 = { src = \"src/main/java\", include = [\"module-info.java\"] }\n"
                        + "11 = \"src/main/java11\"\n");
        Files.createDirectories(dir.resolve("src/main/java/p"));
        Map<String, Object> r =
                new Members(() -> "s").read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        assertThat(J.strs(r, "sourceRoots")).contains("src/main/java", "src/main/java11");
        assertThat(J.maps(r, "sourceFilters"))
                .filteredOn(f -> "src/main/java".equals(f.get("root")))
                .extracting(f -> J.strs(f, "include"))
                .containsExactlyInAnyOrder(List.of("module-info.java"), List.of());
    }

    /** A workspace in jkd's format: a root manifest {@code root} and member {@code lib} with {@code member}; lib read. */
    private static Members.Member readLib(Path dir, String root, String member) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"), "name = \"ws\"\nversion = \"1.0\"\n[workspace]\nmembers = [\"lib\"]\n" + root);
        Path lib = Files.createDirectories(dir.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), "name = \"lib\"\n[java]\nversion = 25\n" + member);
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj("member", "lib", "dir", lib.toString(), "version", "1.0"));
        assertThat(J.maps(r, "diagnostics")).as("%s", r.get("diagnostics")).isEmpty();
        return members.get("lib");
    }

    /**
     * A profile the root declares is every member's (jkd checks {@code -P} against the root): its
     * javac flags, core env and the pack's jvm-args reach a member that declares none, and a
     * member's profile of the same name merges as the Java jk merged it.
     */
    @Test
    void aMemberTakesTheRootsProfiles(@TempDir Path dir) throws Exception {
        Members.Member m = readLib(
                dir,
                "[profiles.ci]\nenv = { CI = \"1\" }\n[profiles.ci.java]\njavac = [\"-Werror\"]\n",
                "[profiles.ci]\nenv = { LIB = \"2\" }\n[profiles.local]\nenv = { L = \"3\" }\n");
        var ci = m.build().profiles().resolve("ci");
        assertThat(ci.javacArgs()).containsExactly("-Werror");
        assertThat(ci.env()).containsEntry("CI", "1").containsEntry("LIB", "2");
        assertThat(m.build().profiles().contains("local")).isTrue();
    }

    /** A suite the root declares is a suite of every member; a member adds settings to it, never claims. */
    @Test
    void aMemberTakesTheRootsSuites(@TempDir Path dir) throws Exception {
        Members.Member m = readLib(
                dir,
                "[test.suites.slow]\ntags = [\"slow\"]\n",
                "[test.suites.slow]\ntimeout = \"5m\"\n[test.suites.own]\ntags = [\"own\"]\n");
        var suites = m.build().build().testSuites();
        assertThat(suites).containsKeys("slow", "own");
        assertThat(suites.get("slow").tags()).containsExactly("slow");
    }

    /** The root's [publish] (both halves) for a member that writes none, the root's skip excepted. */
    @Test
    void aMemberTakesTheRootsPublishTable(@TempDir Path dir) throws Exception {
        Members.Member m = readLib(
                dir, "[publish]\nskip = true\nsbom = true\n[java.publish]\nurl = \"https://example.com/ws\"\n", "");
        assertThat(m.build().publish()).isNotNull();
        assertThat(m.build().publish().url()).isEqualTo("https://example.com/ws");
        assertThat(m.build().publish().sbom()).isTrue();
        assertThat(m.build().publish().skip()).isFalse();
        Members.Member own = readLib(
                Files.createDirectories(dir.resolve("own")),
                "[java.publish]\nurl = \"https://example.com/ws\"\n",
                "[java.publish]\nurl = \"https://example.com/lib\"\n");
        assertThat(own.build().publish().url()).isEqualTo("https://example.com/lib");
    }

    /** The root's image registry facts reach a member; the image's name stays the member's own. */
    @Test
    void aMemberTakesTheRootsImageRegistry(@TempDir Path dir) throws Exception {
        Members.Member m = readLib(
                dir,
                "[image]\nregistry = \"ghcr.io/example\"\nname = \"root-image\"\n",
                "[image]\nname = \"lib-image\"\n");
        assertThat(m.build().image().registry()).isEqualTo("ghcr.io/example");
        assertThat(m.build().image().name()).isEqualTo("lib-image");
    }

    /** The root's [env] scope for a member that names none; the root's vars stay the root's. */
    @Test
    void aMemberTakesTheRootsEnvScope(@TempDir Path dir) throws Exception {
        Members.Member m = readLib(dir, "[env]\nscope = [\"SPRING_*\"]\nrequire = [\"ROOT_ONLY\"]\n", "");
        assertThat(m.build().build().env().scope()).containsExactly("SPRING_*");
        assertThat(m.build().build().env().require()).isEmpty();
        Members.Member own = readLib(
                Files.createDirectories(dir.resolve("own")),
                "[env]\nscope = [\"SPRING_*\"]\n",
                "[env]\nscope = [\"LIB_*\"]\n");
        assertThat(own.build().build().env().scope()).containsExactly("LIB_*");
    }

    /** One case of {@link #aMemberShipsWhatItsPomSays}: the root's tables after {@code [java] group}, its members, and the scopes of one member's shipped model. */
    private record ShipCase(
            String name,
            String root,
            Map<String, String> members,
            String member,
            boolean release,
            Map<Scope, List<String>> want) {}

    /**
     * {@link Members#shipped}, the model a member's POM is written from, case by case: each
     * {@code workspace = true} reference resolved in the scope it is written in (a catalog entry to
     * its coordinate, its own and the edge's exclusions and the edge's optional kept; a sibling to
     * its coordinate at its own version, with {@code -SNAPSHOT} outside a release), the root's BOMs
     * ahead of the member's own, none naming a member and none twice, and a test edge onto a
     * {@code [publish] skip = true} sibling left out while a main edge onto one stays (Shipping
     * refuses that member).
     */
    @Test
    void aMemberShipsWhatItsPomSays(@TempDir Path dir) throws Exception {
        String catalog = """
                [workspace.java.dependencies]
                lang3 = "org.apache.commons:commons-lang3:3.21.0"
                jspecify = "org.jspecify:jspecify:1.0.1"
                lombok = "org.projectlombok:lombok:1.18.48"

                [workspace.java.dependencies.junit]
                group = "org.junit.jupiter"
                name = "junit-jupiter"
                version = "6.1.3"
                exclude = ["org.apiguardian:apiguardian-api"]
                """;
        List<ShipCase> cases = List.of(
                new ShipCase(
                        "a member naming nothing of the workspace ships as read",
                        "",
                        Map.of("app", "[java.dependencies]\nlib = \"x:lib:1.0\"\n"),
                        "app",
                        true,
                        Map.of(Scope.MAIN, List.of("x:lib:1.0"))),
                new ShipCase(
                        "catalog references keep their scope, optional and exclusions",
                        catalog,
                        Map.of(
                                "app",
                                "[java.dependencies]\nlang3 = { workspace = true, exclude = [\"x:y\"] }\n"
                                        + "[java.export-dependencies]\njspecify.workspace = true\n"
                                        + "[java.runtime-dependencies]\njspecify = { workspace = true, optional = true }\n"
                                        + "[java.provided-dependencies]\nlombok.workspace = true\n"
                                        + "[java.test-dependencies]\njunit.workspace = true\n"),
                        "app",
                        false,
                        Map.of(
                                Scope.MAIN, List.of("org.apache.commons:commons-lang3:3.21.0 exclude [x:y]"),
                                Scope.EXPORT, List.of("org.jspecify:jspecify:1.0.1"),
                                Scope.RUNTIME, List.of("org.jspecify:jspecify:1.0.1 optional"),
                                Scope.PROVIDED, List.of("org.projectlombok:lombok:1.18.48"),
                                Scope.TEST,
                                        List.of(
                                                "org.junit.jupiter:junit-jupiter:6.1.3 exclude [org.apiguardian:apiguardian-api]"))),
                new ShipCase(
                        "sibling edges keep their scope and take the sibling's version, a snapshot's outside a release",
                        "",
                        Map.of(
                                "core",
                                "",
                                "ext",
                                "",
                                "rt",
                                "",
                                "kit",
                                "",
                                "app",
                                "[java.dependencies]\ncore.workspace = true\n"
                                        + "[java.runtime-dependencies]\nrt.workspace = true\n"
                                        + "[java.provided-dependencies]\next.workspace = true\n"
                                        + "[java.test-dependencies]\nkit.workspace = true\n"),
                        "app",
                        false,
                        Map.of(
                                Scope.MAIN, List.of("g:core:2.0.0-SNAPSHOT"),
                                Scope.RUNTIME, List.of("g:rt:2.0.0-SNAPSHOT"),
                                Scope.PROVIDED, List.of("g:ext:2.0.0-SNAPSHOT"),
                                Scope.TEST, List.of("g:kit:2.0.0-SNAPSHOT"))),
                new ShipCase(
                        "a release ships the siblings' declared versions",
                        "",
                        Map.of("core", "", "app", "[java.dependencies]\ncore.workspace = true\n"),
                        "app",
                        true,
                        Map.of(Scope.MAIN, List.of("g:core:2.0.0"))),
                new ShipCase(
                        "a test edge onto a skipped sibling is left out, a main one is not",
                        catalog,
                        Map.of(
                                "kit",
                                "[publish]\nskip = true\n",
                                "fixtures",
                                "[publish]\nskip = true\n",
                                "app",
                                "[java.dependencies]\nfixtures.workspace = true\n"
                                        + "[java.test-dependencies]\nkit.workspace = true\njunit.workspace = true\n"),
                        "app",
                        true,
                        Map.of(
                                Scope.MAIN, List.of("g:fixtures:2.0.0"),
                                Scope.TEST,
                                        List.of(
                                                "org.junit.jupiter:junit-jupiter:6.1.3 exclude [org.apiguardian:apiguardian-api]"))),
                new ShipCase(
                        "the root's BOMs come first, never one naming a member, never one twice",
                        """
                                [java.platform-dependencies]
                                a-bom = "org.junit:junit-bom:6.1.3"
                                b-bom = "g:bom:2.0.0"
                                c-bom = "org.mockito:mockito-bom:4.11.0"
                                """,
                        Map.of(
                                "bom",
                                "",
                                "app",
                                "[java.platform-dependencies]\nown = \"com.acme:own-bom:1.0\"\n"
                                        + "again = \"org.mockito:mockito-bom:5.0.0\"\n"),
                        "app",
                        true,
                        Map.of(
                                Scope.PLATFORM,
                                List.of(
                                        "org.junit:junit-bom:6.1.3",
                                        "org.mockito:mockito-bom:4.11.0",
                                        "com.acme:own-bom:1.0"))));
        for (ShipCase c : cases) {
            Path ws = Files.createDirectories(dir.resolve(c.name().replaceAll("[^a-z]+", "-")));
            List<Object> workspace = new ArrayList<>();
            for (String name : c.members().keySet())
                workspace.add(J.obj("member", name, "name", name, "packs", List.of("java")));
            root(ws, c.members().keySet(), c.root());
            Members members = new Members(() -> "s");
            for (Map.Entry<String, String> e : new TreeMap<>(c.members()).entrySet()) {
                Path d = Files.createDirectories(ws.resolve(e.getKey()));
                Files.writeString(
                        d.resolve("jk.toml"), "name = \"" + e.getKey() + "\"\n[java]\nversion = 25\n" + e.getValue());
                Map<String, Object> r = members.read(J.obj(
                        "member",
                        e.getKey(),
                        "dir",
                        d.toString(),
                        "version",
                        e.getKey().equals(c.member()) ? "1.2.0" : "2.0.0",
                        "workspace",
                        workspace));
                assertThat(J.maps(r, "diagnostics"))
                        .as("%s: %s", c.name(), e.getKey())
                        .isEmpty();
            }
            Members.Member m = members.get(c.member());
            JkBuild shipped = c.release()
                    ? Rpc.scoped(J.obj("request", J.obj("release", true)), () -> members.shipped(m))
                    : members.shipped(m);
            Map<Scope, List<String>> got = new EnumMap<>(Scope.class);
            for (Map.Entry<Scope, List<Dependency>> e :
                    shipped.dependencies().byScope().entrySet()) {
                if (e.getValue().isEmpty()) continue;
                List<String> line = new ArrayList<>();
                for (Dependency d : e.getValue()) line.add(described(d));
                got.put(e.getKey(), line);
            }
            assertThat(got).as(c.name()).isEqualTo(c.want());
            assertThat(shipped.project().version()).as(c.name()).isEqualTo(c.release() ? "1.2.0" : "1.2.0-SNAPSHOT");
            if (c.release() && c.root().isEmpty() && c.members().size() == 1) {
                assertThat(shipped).as("%s: the model as read", c.name()).isSameAs(m.build());
            }
        }
    }

    /** Which siblings {@code [publish] skip = true} keeps out, by coordinate, the member itself never among them. */
    @Test
    void theSkippedSiblingsAreNamedByCoordinate(@TempDir Path dir) throws Exception {
        List<Object> workspace = List.of(
                J.obj("member", "kit", "name", "kit", "packs", List.of("java")),
                J.obj("member", "app", "name", "app", "packs", List.of("java")));
        root(dir, List.of("kit", "app"), "");
        Members members = new Members(() -> "s");
        for (String name : List.of("kit", "app")) {
            Path d = Files.createDirectories(dir.resolve(name));
            Files.writeString(
                    d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n[publish]\nskip = true\n");
            members.read(J.obj("member", name, "dir", d.toString(), "version", "1.0", "workspace", workspace));
        }
        assertThat(members.skippedSiblings(members.get("app"))).isEqualTo(Map.of("g:kit", "kit"));
        assertThat(members.skippedSiblings(members.get("kit"))).isEqualTo(Map.of("g:app", "app"));
    }

    /**
     * An included project is read by a host that has read no member of the workspace yet: the
     * workspace root's claims count for what its plugins are fetched through all the same.
     */
    @Test
    void anIncludedProjectsPluginsAreAskedUnderTheWorkspacesClaims(@TempDir Path dir) throws Exception {
        Path ws = Files.createDirectories(dir.resolve("ws"));
        root(ws, List.of("app"), """
                [java.repositories.corp]
                url = "https://corp.example/m2"
                groups = ["com.claimed"]
                """);
        Path lib = Files.createDirectories(dir.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"
                [java]
                [java.repositories.theirs]
                url = "https://theirs.example/m2"
                groups = ["com.claimed"]
                """);
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "@lib", "dir", lib.toString(), "root", ws.toString()));
        RepoGroup asked = Resolutions.whileReading(
                members, "@lib", lib, members.get("@lib").build());
        assertThat(asked.repositoriesFor(Coordinate.of("com.claimed", "plugin", "1.0")))
                .extracting(MavenRepo::name)
                .containsExactly("corp");
    }

    /** The workspace's root manifest: group {@code g}, its {@code members}, then {@code tables}. */
    private static void root(Path dir, Collection<String> members, String tables) throws Exception {
        String listed = members.stream().map(m -> '"' + m + '"').collect(Collectors.joining(", "));
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"root\"\n[java]\ngroup = \"g\"\n[workspace]\nmembers = [" + listed + "]\n" + tables);
    }

    /** A dependency as the cases above spell it: coordinate and version, then optional and exclusions. */
    private static String described(Dependency d) {
        String v = d.version() instanceof VersionSelector.Exact ex
                ? ex.version()
                : d.version().raw();
        return d.module() + ":" + v + (d.optional() ? " optional" : "")
                + (d.exclusions().isEmpty() ? "" : " exclude " + d.exclusions());
    }

    /** The member an earlier manifest described is gone with it: its errors are no answer to this one's. */
    @Test
    void aManifestThatCannotBeReadLeavesNoEarlierMember(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\n");
        AtomicReference<String> stamp = new AtomicReference<>("a");
        Members members = new Members(stamp::get);
        Map<String, Object> p = J.obj("member", ".", "dir", dir.toString());
        members.read(p);
        assertThat(members.get(".")).isNotNull();
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = \"x\"\n");
        stamp.set("b");
        assertThat(J.maps(members.read(p), "diagnostics")).hasSize(1);
        assertThat(members.get(".")).isNull();
    }

    /** What a member without packages resolves to. */
    private static Resolutions.Resolved solved() {
        List<Resolutions.Pkg> none = List.of();
        return new Resolutions.Resolved(
                Lockfile.EMPTY, none, none, none, none, none, none, none, none, none, false, false);
    }
}
