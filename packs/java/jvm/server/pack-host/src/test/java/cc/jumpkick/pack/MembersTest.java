// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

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
        assertThat(Planner.Layout.of(members.get(".")).testRoot()).isEqualTo("src/test/java");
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
        Map<String, Object> catalog = J.obj(
                "junit", "junit:junit:4.13.2", "truth", J.obj("module", "com.google.truth:truth", "version", "1.4.4"));
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj(
                "member",
                "gson",
                "dir",
                member.toString(),
                "version",
                "2.13.2",
                "rootTables",
                J.obj("workspace.java", J.obj("dependencies", catalog))));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        assertThat(members.catalogToml("gson"))
                .as("the catalog jk's model folds the references with (Resolutions.effective)")
                .isEqualTo("[workspace.dependencies]\njunit = \"junit:junit:4.13.2\"\n"
                        + "truth = { module = \"com.google.truth:truth\", version = \"1.4.4\" }\n");

        Map<String, Object> unpinned = new Members(() -> "s")
                .read(J.obj(
                        "member",
                        "gson",
                        "dir",
                        member.toString(),
                        "version",
                        "2.13.2",
                        "rootTables",
                        J.obj("workspace.java", J.obj("dependencies", J.obj("junit", "junit:junit:4.13.2")))));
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
        Map<String, Object> catalog = J.obj(
                "hamcrest", J.obj("group", "org.hamcrest", "version", "3.0"),
                "jupiter",
                        J.obj(
                                "group", "org.junit.jupiter",
                                "name", "junit-jupiter",
                                "version", "6.1.3",
                                "exclude", List.of("org.apiguardian:apiguardian-api")));
        Map<String, Object> r = new Members(() -> "s")
                .read(J.obj(
                        "member",
                        "api",
                        "dir",
                        member.toString(),
                        "version",
                        "0.1.0",
                        "rootTables",
                        J.obj("workspace.java", J.obj("dependencies", catalog))));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        Map<String, Object> params = J.obj("rootTables", J.obj("workspace.java", J.obj("dependencies", catalog)));
        assertThat(Members.catalogEntry(params, "jupiter", member))
                .containsExactly("org.junit.jupiter:junit-jupiter", "6.1.3");
        assertThat(Members.catalogEntry(params, "hamcrest", member)).containsExactly("org.hamcrest:hamcrest", "3.0");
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
        Map<String, Object> r = new Members(() -> "s")
                .read(J.obj(
                        "member",
                        "api",
                        "dir",
                        member.toString(),
                        "version",
                        "0.1.0",
                        "rootTables",
                        J.obj(
                                "workspace.java",
                                J.obj(
                                        "dependencies",
                                        J.obj("jspecify", "1.0.1", "junit-jupiter", J.obj("version", "6.1.3"))))));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
    }

    /**
     * The root's BOMs and managed pins ({@code [java.platform-dependencies]}, {@code
     * [java.managed-dependencies]}), which jk's model folds into every member's solve: a member's
     * {@code spring-context = "managed"} is solved under the root's Spring Boot BOM.
     */
    @Test
    void theRootsBomsAreFoldedIntoEveryMember(@TempDir Path dir) throws Exception {
        Path member = Files.createDirectories(dir.resolve("service"));
        Files.writeString(
                member.resolve("jk.toml"),
                "name = \"service\"\n[java]\nversion = 25\n[java.dependencies]\nspring-context = \"managed\"\n");
        Members members = new Members(() -> "s");
        members.read(J.obj(
                "member",
                "service",
                "dir",
                member.toString(),
                "version",
                "0.1.0",
                "rootTables",
                J.obj(
                        "java",
                        J.obj(
                                "group",
                                "com.example",
                                "platform-dependencies",
                                J.obj("spring-boot-dependencies", "4.1.2"),
                                "managed-dependencies",
                                J.obj("jspecify", "1.0.1")))));
        assertThat(members.rootFoldedToml("service"))
                .isEqualTo("[platform-dependencies]\nspring-boot-dependencies = \"4.1.2\"\n"
                        + "[managed-dependencies]\njspecify = \"1.0.1\"\n");
        assertThat(new Members(() -> "s").rootFoldedToml("service")).isEmpty();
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
                "[java.image]\nregistry = \"ghcr.io/example\"\nname = \"root-image\"\n",
                "[java.image]\nname = \"lib-image\"\n");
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

    /** One case of {@link #aMemberShipsWhatItsPomSays}: the workspace, and the scopes of one member's shipped model. */
    private record ShipCase(
            String name,
            Map<String, Object> rootJava,
            Map<String, Object> catalog,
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
        Map<String, Object> catalog = J.obj(
                "lang3",
                "org.apache.commons:commons-lang3:3.21.0",
                "jspecify",
                "org.jspecify:jspecify:1.0.1",
                "lombok",
                "org.projectlombok:lombok:1.18.48",
                "junit",
                J.obj(
                        "group", "org.junit.jupiter",
                        "name", "junit-jupiter",
                        "version", "6.1.3",
                        "exclude", List.of("org.apiguardian:apiguardian-api")));
        List<ShipCase> cases = List.of(
                new ShipCase(
                        "a member naming nothing of the workspace ships as read",
                        J.obj("group", "g"),
                        Map.of(),
                        Map.of("app", "[java.dependencies]\nlib = \"x:lib:1.0\"\n"),
                        "app",
                        true,
                        Map.of(Scope.MAIN, List.of("x:lib:1.0"))),
                new ShipCase(
                        "catalog references keep their scope, optional and exclusions",
                        J.obj("group", "g"),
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
                        J.obj("group", "g"),
                        Map.of(),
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
                        J.obj("group", "g"),
                        Map.of(),
                        Map.of("core", "", "app", "[java.dependencies]\ncore.workspace = true\n"),
                        "app",
                        true,
                        Map.of(Scope.MAIN, List.of("g:core:2.0.0"))),
                new ShipCase(
                        "a test edge onto a skipped sibling is left out, a main one is not",
                        J.obj("group", "g"),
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
                        J.obj(
                                "group",
                                "g",
                                "platform-dependencies",
                                J.obj(
                                        "a-bom", "org.junit:junit-bom:6.1.3",
                                        "b-bom", "g:bom:2.0.0",
                                        "c-bom", "org.mockito:mockito-bom:4.11.0")),
                        Map.of(),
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
            Map<String, Object> rootTables =
                    J.obj("java", c.rootJava(), "workspace.java", J.obj("dependencies", c.catalog()));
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
                        workspace,
                        "rootTables",
                        rootTables));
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
            if (c.release()
                    && c.catalog().isEmpty()
                    && !c.rootJava().containsKey("platform-dependencies")
                    && c.members().size() == 1) {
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
        Members members = new Members(() -> "s");
        for (String name : List.of("kit", "app")) {
            Path d = Files.createDirectories(dir.resolve(name));
            Files.writeString(
                    d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n[publish]\nskip = true\n");
            members.read(J.obj(
                    "member",
                    name,
                    "dir",
                    d.toString(),
                    "version",
                    "1.0",
                    "workspace",
                    workspace,
                    "rootTables",
                    J.obj("java", J.obj("group", "g"))));
        }
        assertThat(members.skippedSiblings(members.get("app"))).isEqualTo(Map.of("g:kit", "kit"));
        assertThat(members.skippedSiblings(members.get("kit"))).isEqualTo(Map.of("g:app", "app"));
    }

    /** A dependency as the cases above spell it: coordinate and version, then optional and exclusions. */
    private static String described(Dependency d) {
        String v = d.version() instanceof VersionSelector.Exact ex
                ? ex.version()
                : d.version().raw();
        return d.module() + ":" + v + (d.optional() ? " optional" : "")
                + (d.exclusions().isEmpty() ? "" : " exclude " + d.exclusions());
    }
}
