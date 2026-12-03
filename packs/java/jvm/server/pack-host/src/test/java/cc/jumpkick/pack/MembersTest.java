// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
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
        assertThat(J.maps(r, "packages"))
                .extracting(p -> p.get("package"))
                .containsExactly("maven:org.apache.commons:commons-lang3");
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
        assertThat(J.maps(r, "packages"))
                .extracting(p -> p.get("package") + "@" + p.get("selector") + " " + J.strs(p, "roles"))
                .containsExactly(
                        "maven:junit:junit@4.13.2 [test-dependencies]",
                        "maven:com.google.truth:truth@1.4.4 [test-dependencies]");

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
     * A workspace the Java jk wrote, migrated: its catalog names libraries by jk's short names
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
        assertThat(J.maps(r, "packages"))
                .extracting(p -> p.get("package") + "@" + p.get("selector"))
                .containsExactly("maven:org.jspecify:jspecify@1.0.1", "maven:org.junit.jupiter:junit-jupiter@6.1.3");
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
     * Packages come in scope order, whatever order the model's map iterates in: that map is an
     * immutable copy whose order changes from one JVM to the next, and jkd compares a cached
     * member/read with a restarted host's answer (a difference re-plans everything).
     */
    @Test
    void packagesComeInScopeOrder(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                        + "[java.processor-dependencies]\nlombok = \"1.18.48\"\n"
                        + "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n"
                        + "[java.runtime-dependencies]\nslf4j-simple = \"2.0.17\"\n"
                        + "[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n");
        Map<String, Object> r =
                new Members(() -> "s").read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        assertThat(J.maps(r, "packages"))
                .extracting(p -> J.strs(p, "roles").getFirst())
                .containsExactly("dependencies", "runtime-dependencies", "test-dependencies", "processor-dependencies");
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
}
