// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a member ships: its POM names its catalog pins and siblings as written, a member naming a
 * sibling that is never shipped is refused, the verbs ask for the docs pair where jk's did, and an install keeps jk's slot policy over the action's own files.
 */
class ShippingTest {

    /**
     * A workspace member's shipped POM resolves {@code [workspace.java.dependencies]} catalog
     * entries and sibling coordinates across compile, provided and test scopes, folds the root's
     * platform BOMs, omits {@code [publish] skip = true} test-only siblings, keeps siblings out of
     * {@code <dependencyManagement>}, and qualifies the member and its sibling edges with {@code
     * -SNAPSHOT} outside a release build.
     */
    @Test
    void aWorkspaceMembersPomResolvesCatalogAndSiblingDependencies(@TempDir Path dir) throws Exception {
        Members members = workspaceMembers(dir);
        Lockfile lock = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.72.0"
                resolution-algorithm = "pubgrub-v1"

                [[artifact]]
                name     = "com.zaxxer:HikariCP:jar:"
                version  = "7.1.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%1$s"
                scopes   = ["main", "runtime"]
                deps     = ["org.slf4j:slf4j-api:jar:"]

                [[artifact]]
                name     = "org.slf4j:slf4j-api:jar:"
                version  = "2.0.20"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%1$s"
                scopes   = ["main", "runtime"]

                [[artifact]]
                name     = "org.postgresql:postgresql:jar:"
                version  = "42.7.15"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%1$s"
                scopes   = ["provided"]

                [[artifact]]
                name     = "org.junit.jupiter:junit-jupiter:jar:"
                version  = "6.1.3"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%1$s"
                scopes   = ["test"]
                """.formatted("0".repeat(64)));
        Resolutions.Resolved resolved = new Resolutions.Resolved(
                lock, "", List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false);
        Members.Member app = members.get("app");

        String snapPom = Shipping.pom(members.shipped(app), resolved, members.siblingCoordinates());
        assertThat(snapPom).contains("<version>1.2.0-SNAPSHOT</version>");
        int mgmtStart = snapPom.indexOf("<dependencyManagement>");
        int mgmtEnd = snapPom.indexOf("</dependencyManagement>");
        assertThat(mgmtStart).isGreaterThan(0);
        assertThat(mgmtEnd).isGreaterThan(mgmtStart);
        String mgmt = snapPom.substring(mgmtStart, mgmtEnd);
        String declared = snapPom.substring(snapPom.indexOf("  <dependencies>\n", mgmtEnd));

        assertThat(mgmt)
                .contains("<artifactId>demo-bom</artifactId>")
                .contains("<scope>import</scope>")
                .contains("<artifactId>HikariCP</artifactId>\n        <version>7.1.0</version>")
                .contains("<artifactId>slf4j-api</artifactId>\n        <version>2.0.20</version>")
                .doesNotContain("<artifactId>core</artifactId>")
                .doesNotContain("<artifactId>otel</artifactId>");

        assertThat(declared)
                .contains("""
                    <dependency>
                      <groupId>com.example</groupId>
                      <artifactId>core</artifactId>
                      <version>1.2.0-SNAPSHOT</version>
                    </dependency>
                """)
                .contains("""
                    <dependency>
                      <groupId>com.zaxxer</groupId>
                      <artifactId>HikariCP</artifactId>
                      <version>7.1.0</version>
                    </dependency>
                """)
                .contains("""
                    <dependency>
                      <groupId>com.example</groupId>
                      <artifactId>otel</artifactId>
                      <version>1.2.0-SNAPSHOT</version>
                      <scope>provided</scope>
                    </dependency>
                """)
                .contains("""
                    <dependency>
                      <groupId>org.postgresql</groupId>
                      <artifactId>postgresql</artifactId>
                      <version>42.7.15</version>
                      <scope>provided</scope>
                    </dependency>
                """)
                .contains("""
                    <dependency>
                      <groupId>org.junit.jupiter</groupId>
                      <artifactId>junit-jupiter</artifactId>
                      <version>6.1.3</version>
                      <scope>test</scope>
                    </dependency>
                """)
                .doesNotContain("<artifactId>testkit</artifactId>")
                .doesNotContain("workspace:");

        String releasePom = Rpc.scoped(
                J.obj("request", J.obj("release", true)),
                () -> Shipping.pom(members.shipped(app), resolved, members.siblingCoordinates()));
        String releaseDeclared = releasePom.substring(
                releasePom.indexOf("  <dependencies>\n", releasePom.indexOf("</dependencyManagement>")));
        assertThat(releasePom).contains("<artifactId>app</artifactId>\n  <version>1.2.0</version>");
        assertThat(releaseDeclared)
                .contains("<artifactId>core</artifactId>\n      <version>1.2.0</version>")
                .contains(
                        "<artifactId>otel</artifactId>\n      <version>1.2.0</version>\n      <scope>provided</scope>")
                .doesNotContain("-SNAPSHOT");

        // A member whose only compile dependency is a sibling still gets top-level <dependencies>
        // outside <dependencyManagement> when the root folds a platform BOM.
        Members.Member thin = members.get("thin");
        String thinPom = Shipping.pom(members.shipped(thin), resolved, members.siblingCoordinates());
        int thinMgmtEnd = thinPom.indexOf("</dependencyManagement>");
        assertThat(thinMgmtEnd).isGreaterThan(0);
        assertThat(thinPom.substring(0, thinMgmtEnd)).doesNotContain("<artifactId>core</artifactId>");
        assertThat(thinPom.substring(thinMgmtEnd))
                .contains(
                        "  <dependencies>\n    <dependency>\n      <groupId>com.example</groupId>\n"
                                + "      <artifactId>core</artifactId>\n      <version>1.2.0-SNAPSHOT</version>\n    </dependency>\n  </dependencies>");
    }

    /** The version a member's POM declares for a catalog reference is the one its lock resolved. */
    @Test
    void aCatalogReferenceShipsAtItsLockedVersion(@TempDir Path dir) throws Exception {
        Members members = workspaceMembers(dir);
        Lockfile lock = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.72.0"
                resolution-algorithm = "pubgrub-v1"

                [[artifact]]
                name     = "com.zaxxer:HikariCP:jar:"
                version  = "7.1.1"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%1$s"
                scopes   = ["main", "runtime"]
                """.formatted("0".repeat(64)));
        Resolutions.Resolved resolved = new Resolutions.Resolved(
                lock, "", List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false);
        String pom = Shipping.pom(members.shipped(members.get("app")), resolved, members.siblingCoordinates());
        String declared = pom.substring(pom.indexOf("  <dependencies>\n", pom.indexOf("</dependencyManagement>")));
        assertThat(declared)
                .contains("<artifactId>HikariCP</artifactId>\n      <version>7.1.1</version>")
                .doesNotContain("7.1.0");
    }

    /**
     * A member whose export, main or runtime edges name a {@code [publish] skip = true} sibling is
     * refused by jk install and jk publish, one line per sibling: its POM would send every consumer
     * after an artifact never shipped. Test and provided edges are no consumer's to resolve.
     */
    @Test
    void aMemberNamingASkippedSiblingIsNotShipped() {
        Map<String, String> skipped = Map.of("com.example:kit", "kit", "com.example:fixtures", "fixtures");
        record Case(String name, Scope scope, String module, List<String> want) {}
        String kit = "app depends on kit, which [publish] skip keeps out of jk publish, so nothing that uses app"
                + " could resolve it; remove skip from kit's jk.toml, or make kit a [java.test-dependencies] entry"
                + " of app";
        for (Case c : List.of(
                new Case("main", Scope.MAIN, "com.example:kit", List.of(kit)),
                new Case("export", Scope.EXPORT, "com.example:kit", List.of(kit)),
                new Case("runtime", Scope.RUNTIME, "com.example:kit", List.of(kit)),
                new Case("provided", Scope.PROVIDED, "com.example:kit", List.of()),
                new Case("test", Scope.TEST, "com.example:kit", List.of()),
                new Case("a shipped sibling", Scope.MAIN, "com.example:core", List.of()))) {
            Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
            byScope.put(c.scope(), List.of(new Dependency(c.module(), VersionSelector.parse("=1.0.0"))));
            JkBuild shipped =
                    new JkBuild(new Project("com.example", "app", "1.0.0", 25), new JkBuild.Dependencies(byScope));
            assertThat(Shipping.unshippable("app", shipped, skipped, "publish"))
                    .as(c.name())
                    .isEqualTo(c.want());
        }
        Map<Scope, List<Dependency>> both = new EnumMap<>(Scope.class);
        both.put(
                Scope.MAIN,
                List.of(
                        new Dependency("com.example:kit", VersionSelector.parse("=1.0.0")),
                        new Dependency("com.example:fixtures", VersionSelector.parse("=1.0.0"))));
        both.put(Scope.RUNTIME, List.of(new Dependency("com.example:kit", VersionSelector.parse("=1.0.0"))));
        JkBuild shipped = new JkBuild(new Project("com.example", "app", "1.0.0", 25), new JkBuild.Dependencies(both));
        assertThat(Shipping.unshippable("app", shipped, skipped, "install"))
                .extracting(l -> l.substring(0, l.indexOf(',')))
                .containsExactly("app depends on fixtures", "app depends on kit");
        assertThat(Shipping.unshippable("app", shipped, Map.of(), "install")).isEmpty();
    }

    private static Members workspaceMembers(Path dir) throws Exception {
        Map<String, Object> catalog = J.obj(
                "HikariCP", "com.zaxxer:HikariCP:7.1.0",
                "postgresql", "org.postgresql:postgresql:42.7.15",
                "junit-jupiter", "6.1.3");
        Map<String, Object> rootTables = J.obj(
                "java",
                J.obj("group", "com.example", "platform-dependencies", J.obj("demo-bom", "org.demo:demo-bom:1.0.0")),
                "workspace.java",
                J.obj("dependencies", catalog));
        List<Object> workspace = List.of(
                J.obj("member", "core", "name", "core", "packs", List.of("java")),
                J.obj("member", "otel", "name", "otel", "packs", List.of("java")),
                J.obj("member", "testkit", "name", "testkit", "packs", List.of("java")),
                J.obj("member", "app", "name", "app", "packs", List.of("java")),
                J.obj("member", "thin", "name", "thin", "packs", List.of("java")));
        Members members = new Members(() -> "s");
        readWorkspaceMember(members, dir, workspace, rootTables, "core", "");
        readWorkspaceMember(members, dir, workspace, rootTables, "otel", "");
        readWorkspaceMember(members, dir, workspace, rootTables, "testkit", "[publish]\nskip = true\n");
        readWorkspaceMember(members, dir, workspace, rootTables, "app", """
                [java.dependencies]
                core.workspace = true
                HikariCP.workspace = true

                [java.provided-dependencies]
                otel.workspace = true
                postgresql.workspace = true

                [java.test-dependencies]
                testkit.workspace = true
                junit-jupiter.workspace = true
                """);
        readWorkspaceMember(members, dir, workspace, rootTables, "thin", """
                [java.dependencies]
                core.workspace = true
                """);
        return members;
    }

    private static void readWorkspaceMember(
            Members members, Path dir, List<Object> workspace, Map<String, Object> rootTables, String name, String body)
            throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n" + body);
        Map<String, Object> r = members.read(J.obj(
                "member", name,
                "dir", d.toString(),
                "version", "1.2.0",
                "workspace", workspace,
                "rootTables", rootTables));
        assertThat(J.maps(r, "diagnostics")).as("%s", r.get("diagnostics")).isEmpty();
    }

    @Test
    void eachVerbAsksForWhatJksDid() {
        assertThat(Shipping.Ask.of("publish")).isEqualTo(new Shipping.Ask(true, false, true, false));
        assertThat(Shipping.Ask.of("install")).isEqualTo(new Shipping.Ask(false, true, false, false));
        // A native image takes minutes and gigabytes: only jk native plans one.
        assertThat(Shipping.Ask.of("native")).isEqualTo(new Shipping.Ask(false, false, false, true));
        // A library's sources jar comes with every build, as jk's: build asks for nothing more.
        assertThat(Shipping.Ask.of("build")).isEqualTo(new Shipping.Ask(false, false, false, false));
        assertThat(Planner.Want.of("publish", J.obj()).jar()).isTrue();
        // jk install and jk publish run the tests first, as jk's did, unless -S.
        assertThat(Planner.Want.of("install", J.obj()).runTests()).isTrue();
        assertThat(Planner.Want.of("publish", J.obj("skipTests", true)).runTests())
                .isFalse();
    }

    /** What a member's framework needs of native-image reaches the image, ahead of the manifest's own args. */
    @Test
    void aNativeImageTakesThePluginsArgumentsThenTheManifests(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(J.obj("member", "svc", "name", "svc", "packs", List.of("java")));
        Map<String, Object> root = J.obj("java", J.obj("group", "com.example"));
        readWorkspaceMember(members, dir, workspace, root, "svc", """
                [java.micronaut]
                version = "5.2.5"

                [java.native]
                args = ["-O1"]
                """);
        Members.Member svc = members.get("svc");
        assertThat(svc).isNotNull();
        assertThat(Shipping.nativeArgs(svc, svc.build().nativeConfigOpt().orElseThrow()))
                .containsExactly("-H:+SharedArenaSupport", "-O1");
    }

    /**
     * Spring Boot's jar nests its classes under {@code BOOT-INF/}, where a class path finds no main
     * class: the native image, as the container image, takes the compiled classes in its place.
     */
    @Test
    void aNativeImageOfABootJarsMemberTakesItsClasses(@TempDir Path dir) throws Exception {
        assertThat(nativeInputs(dir.resolve("boot"), "[java.spring-boot]\nversion = \"4.1.2\"\n"))
                .containsExactly(J.obj("role", "jar", "action", "svc:java:compile", "output", "classes"));
        assertThat(nativeInputs(dir.resolve("plain"), ""))
                .containsExactly(J.obj("role", "jar", "action", "svc:java:jar", "output", "jar"));
    }

    /**
     * Without the {@code spring-aot} step, which the pack does not run, a Spring Boot image links
     * for minutes and dies as it starts: it is refused, naming the step, and no image is planned.
     */
    @Test
    void aNativeImageThatCouldNotStartIsRefused(@TempDir Path dir) throws Exception {
        List<Object> diags = new ArrayList<>();
        List<Object> out = Shipping.actions(
                nativeContext(dir, "[java.spring-boot]\nversion = \"4.1.2\"\n"),
                "native",
                J.obj("offline", true),
                diags);
        assertThat(out).noneMatch(a -> a instanceof Map<?, ?> m && "svc:java:native".equals(m.get("id")));
        assertThat(diags).singleElement().satisfies(d -> assertThat(d.toString())
                .contains(
                        "severity=error",
                        "svc: no native image: it cannot start without the output of the spring-aot"));
    }

    /** A native member with {@code tables}, on a GraalVM that is only a file. */
    private static Shipping.Context nativeContext(Path dir, String tables) throws Exception {
        Path graal = dir.resolve("graal");
        Files.createDirectories(graal.resolve("bin"));
        Files.writeString(graal.resolve("bin").resolve(GraalLauncher.filenames().getFirst()), "");
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(J.obj("member", "svc", "name", "svc", "packs", List.of("java")));
        Map<String, Object> root = J.obj("java", J.obj("group", "com.example"));
        readWorkspaceMember(members, dir, workspace, root, "svc", tables + "[java.native]\n");
        Members.Member svc = members.get("svc");
        assertThat(svc).isNotNull();
        Lockfile lock = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.74.0"
                resolution-algorithm = "pubgrub-v1"
                """);
        Shipping.Context c = new Shipping.Context(
                svc,
                svc.build(),
                new Resolutions.Resolved(
                        lock, "", List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false),
                "toolchain:jdk:x",
                new Planner.Jdk("toolchain:jdk:x", graal.toString()),
                "code",
                "svc:java:compile",
                "svc:java:jar",
                List.of(),
                "demo.Main",
                Set.of(),
                Map.of(),
                List.of(),
                List.of(),
                Map.of(),
                new TreeSet<>());
        return c;
    }

    /** The inputs of the native image planned for a member with {@code tables}. */
    @SuppressWarnings("unchecked")
    private static List<Object> nativeInputs(Path dir, String tables) throws Exception {
        Shipping.Context c = nativeContext(dir, tables);
        Members.Member svc = c.m();
        List<Object> out = new ArrayList<>();
        Shipping.nativeImage(
                c, "svc:", BuildLayout.of(svc.dir(), svc.build()), J.obj("offline", true), new ArrayList<>(), out);
        assertThat(out).hasSize(1);
        assertThat(out.getFirst()).isInstanceOf(Map.class);
        return (List<Object>) ((Map<?, ?>) out.getFirst()).get("inputs");
    }

    @Test
    void theApplicationsOwnJarsAreTheMembersAndItsSiblings() {
        assertThat(Shipping.ownJars(List.of(
                        J.obj("role", "dependency", "package", "maven:g:a", "version", "1"),
                        J.obj("role", "dependency", "action", "lib:java:jar", "output", "jar"))))
                .containsExactly(0, 2);
    }

    @Test
    void theLibDirLeavesOutWhatLibExcludeNames() {
        List<Object> deps = List.of(
                J.obj("role", "dependency", "package", "maven:com.squareup.okio:okio", "version", "3.9.0"),
                J.obj("role", "dependency", "package", "maven:org.unwanted:x", "version", "1"),
                J.obj("role", "dependency", "package", "maven:com.example:keep", "version", "2"),
                J.obj("role", "dependency", "action", "lib:java:jar", "output", "jar"));
        var cfg = new LibDir("lib", true, List.of("okio", "org.unwanted:*"));
        assertThat(Shipping.libDirDeps(deps, cfg)).containsExactly(deps.get(2), deps.get(3));
        assertThat(Shipping.libDirDeps(deps, new LibDir("lib", true, List.of())))
                .isEqualTo(deps);
    }

    private static Path file(Path dir, String name, String text) throws IOException {
        Files.createDirectories(dir);
        return Files.writeString(dir.resolve(name), text, StandardCharsets.UTF_8);
    }

    @Test
    void anInstallKeepsJksSlotPolicy(@TempDir Path tmp) throws Exception {
        Path m2 = tmp.resolve("m2");
        Path out = tmp.resolve("out");
        Coordinate release = Coordinate.of("com.example", "lib", "1.0");
        Path jar = file(out, "lib-1.0.jar", "jar one");
        Path sources = file(out, "lib-1.0-sources.jar", "sources one");
        byte[] pom = "<project/>".getBytes(StandardCharsets.UTF_8);

        ModuleOutcome.Installed first = InstallPlans.installToM2(release, jar, pom, List.of(sources), m2);
        Path slot = m2.resolve("com/example/lib/1.0");
        assertThat(first.change()).isEqualTo(ModuleOutcome.Installed.Change.NEW);
        assertThat(slot.resolve("lib-1.0.jar")).hasContent("jar one");
        assertThat(slot.resolve("lib-1.0-sources.jar")).hasContent("sources one");
        assertThat(slot.resolve("lib-1.0.jar.sha1")).exists();
        assertThat(slot.resolve("_remote.repositories")).exists();
        assertThat(InstallPlans.installToM2(release, jar, pom, List.of(sources), m2)
                        .change())
                .isEqualTo(ModuleOutcome.Installed.Change.UNCHANGED);

        // A release is never replaced with other bytes; a snapshot jk wrote is.
        Files.writeString(jar, "jar two");
        assertThatThrownBy(() -> InstallPlans.installToM2(release, jar, pom, List.of(), m2))
                .isInstanceOf(IOException.class);
        Coordinate snapshot = Coordinate.of("com.example", "lib", "2.0-SNAPSHOT");
        Path snap = file(out, "lib-2.0-SNAPSHOT.jar", "snap one");
        InstallPlans.installToM2(snapshot, snap, pom, List.of(), m2);
        Files.writeString(snap, "snap two");
        assertThat(InstallPlans.installToM2(snapshot, snap, pom, List.of(), m2).change())
                .isEqualTo(ModuleOutcome.Installed.Change.REPLACED);

        // A slot another tool wrote is left alone.
        Coordinate foreign = Coordinate.of("com.example", "other", "1.0");
        file(m2.resolve("com/example/other/1.0"), "other-1.0.jar", "maven wrote this");
        Path mine = file(out, "other-1.0.jar", "jk's bytes");
        assertThatThrownBy(() -> InstallPlans.installToM2(foreign, mine, pom, List.of(), m2))
                .isInstanceOf(IOException.class);
        assertThat(m2.resolve("com/example/other/1.0/other-1.0.jar")).hasContent("maven wrote this");
    }
}
