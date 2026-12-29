// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.runtime.InstallPlans;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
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
        Lockfile lock = LockRows.lock(
                shipped("com.zaxxer:HikariCP", "7.1.0", Scope.MAIN, Scope.RUNTIME)
                        .withDeps(List.of("org.slf4j:slf4j-api:jar:")),
                shipped("org.slf4j:slf4j-api", "2.0.20", Scope.MAIN, Scope.RUNTIME),
                shipped("org.postgresql:postgresql", "42.7.15", Scope.PROVIDED),
                shipped("org.junit.jupiter:junit-jupiter", "6.1.3", Scope.TEST));
        Resolutions.Resolved resolved = new Resolutions.Resolved(
                lock, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                false, false);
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
        Lockfile lock = LockRows.lock(shipped("com.zaxxer:HikariCP", "7.1.1", Scope.MAIN, Scope.RUNTIME));
        Resolutions.Resolved resolved = new Resolutions.Resolved(
                lock, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                false, false);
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

    /**
     * The library of the language a member's main classes are written in is a compile dependency of its
     * POM at the locked version, as the Kotlin Gradle plugin writes it: once where the manifest names
     * it, whatever its table, and not for a language only the tests are written in.
     */
    @Test
    void aLanguagesLibraryIsInThePomOfWhatIsWrittenInIt(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"root\"\n\n[java]\ngroup = \"com.example\"\n");
        Lockfile lock = LockRows.lock(
                shipped("org.jetbrains.kotlin:kotlin-stdlib", "2.4.21", Scope.MAIN, Scope.RUNTIME),
                shipped("org.apache.groovy:groovy", "6.0.0", Scope.MAIN, Scope.RUNTIME),
                shipped("org.scala-lang:scala3-library_3", "3.8.1", Scope.MAIN, Scope.RUNTIME));
        Resolutions.Resolved resolved = new Resolutions.Resolved(
                lock, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                false, false);
        String stdlib = "kotlin-stdlib = \"org.jetbrains.kotlin:kotlin-stdlib:2.4.21\"\n";
        record Case(String name, String source, String tables, List<String> want) {}
        for (Case c : List.of(
                new Case("kotlin", "src/main/kotlin/A.kt", "", List.of("kotlin-stdlib:2.4.21:")),
                new Case("groovy", "src/main/groovy/A.groovy", "", List.of("groovy:6.0.0:")),
                new Case("scala", "src/main/scala/A.scala", "", List.of("scala3-library_3:3.8.1:")),
                new Case("beside", "src/main/java/A.kt", "", List.of("kotlin-stdlib:2.4.21:")),
                new Case(
                        "exported",
                        "src/main/kotlin/A.kt",
                        "[java.export-dependencies]\n" + stdlib,
                        List.of("kotlin-stdlib:2.4.21:")),
                new Case(
                        "runtime",
                        "src/main/kotlin/A.kt",
                        "[java.runtime-dependencies]\n" + stdlib,
                        List.of("kotlin-stdlib:2.4.21:runtime")),
                new Case("tests", "src/test/kotlin/A.kt", "", List.of()),
                new Case("java", "src/main/java/A.java", "", List.of()))) {
            Members members = new Members(() -> "s");
            Path source = dir.resolve(c.name()).resolve(c.source());
            Files.createDirectories(source.getParent());
            Files.writeString(source, "");
            List<Object> workspace = List.of(J.obj("member", c.name(), "name", c.name(), "packs", List.of("java")));
            readWorkspaceMember(members, dir, workspace, c.name(), c.tables());
            Members.Member m = members.get(c.name());
            String pom = Shipping.pom(Langs.published(m, members.shipped(m)), resolved, members.siblingCoordinates());
            String declared = pom.substring(Math.max(0, pom.indexOf("</dependencyManagement>")));
            assertThat(declared.split("<dependency>"))
                    .as(c.name())
                    .hasSize(c.want().size() + 1);
            for (String want : c.want()) {
                String[] w = want.split(":", -1);
                String scope = w[2].isEmpty() ? "" : "      <scope>" + w[2] + "</scope>\n";
                assertThat(declared)
                        .as(c.name())
                        .contains("<artifactId>" + w[0] + "</artifactId>\n      <version>" + w[1] + "</version>\n"
                                + scope + "    </dependency>");
            }
        }
    }

    private static Members workspaceMembers(Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"

                [java]
                group = "com.example"

                [java.platform-dependencies]
                demo-bom = "org.demo:demo-bom:1.0.0"

                [workspace]
                members = ["core", "otel", "testkit", "app", "thin"]

                [workspace.java.dependencies]
                HikariCP = "com.zaxxer:HikariCP:7.1.0"
                postgresql = "org.postgresql:postgresql:42.7.15"
                junit-jupiter = "6.1.3"
                """);
        List<Object> workspace = List.of(
                J.obj("member", "core", "name", "core", "packs", List.of("java")),
                J.obj("member", "otel", "name", "otel", "packs", List.of("java")),
                J.obj("member", "testkit", "name", "testkit", "packs", List.of("java")),
                J.obj("member", "app", "name", "app", "packs", List.of("java")),
                J.obj("member", "thin", "name", "thin", "packs", List.of("java")));
        Members members = new Members(() -> "s");
        readWorkspaceMember(members, dir, workspace, "core", "");
        readWorkspaceMember(members, dir, workspace, "otel", "");
        readWorkspaceMember(members, dir, workspace, "testkit", "[publish]\nskip = true\n");
        readWorkspaceMember(members, dir, workspace, "app", """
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
        readWorkspaceMember(members, dir, workspace, "thin", """
                [java.dependencies]
                core.workspace = true
                """);
        return members;
    }

    private static void readWorkspaceMember(Members members, Path dir, List<Object> workspace, String name, String body)
            throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n" + body);
        Map<String, Object> r =
                members.read(J.obj("member", name, "dir", d.toString(), "version", "1.2.0", "workspace", workspace));
        assertThat(J.maps(r, "diagnostics")).as("%s", r.get("diagnostics")).isEmpty();
    }

    /** An object store is refused when the publish is planned, not at the first upload. */
    @Test
    void aPublishGoesToHttpOrAnObjectStore(@TempDir Path dir) throws Exception {
        Members.Member core = workspaceMembers(dir).get("core");
        List<RepositorySpec> repos = List.of(new RepositorySpec("bucket", URI.create("s3://corp/releases/")));
        for (String to : List.of("https://repo.example.com/releases", "s3://corp/other/", "gs://corp/releases/")) {
            Shipping.Target t = Shipping.target(core, repos, PomMetadata.EMPTY, to, false);
            assertThat(t.refusal()).as(to).isNull();
            assertThat(t.url()).isEqualTo(URI.create(to));
        }
        Shipping.Target named = Shipping.target(core, repos, PomMetadata.EMPTY, "bucket", false);
        assertThat(named.url()).isEqualTo(URI.create("s3://corp/releases/"));
        assertThat(named.realm()).isEqualTo("bucket");
        assertThat(Shipping.target(core, repos, PomMetadata.EMPTY, "ftp://corp/releases/", false)
                        .refusal())
                .isEqualTo("--repository `ftp://corp/releases/` publishes to ftp://corp/releases/,"
                        + " and jk publishes to http(s), s3 and gs URLs only");
    }

    /** Resolved below such a URL, a file went beside its last segment. */
    @Test
    void aPublishIsNotSentBelowAQuery(@TempDir Path dir) throws Exception {
        Members.Member core = workspaceMembers(dir).get("core");
        List<RepositorySpec> repos =
                List.of(new RepositorySpec("signed", URI.create("https://repo.example.com/base/x?token=zqxlogin")));
        for (String to : List.of(
                "signed",
                "https://repo.example.com/base/x?token=zqxlogin",
                "https://repo.example.com/base/x?a=1",
                "https://repo.example.com/base/x#a",
                "s3://corp/base/x?a=1")) {
            assertThat(Shipping.target(core, repos, PomMetadata.EMPTY, to, false)
                            .refusal())
                    .as(to)
                    .contains("has a query or a fragment")
                    .doesNotContain("zqxlogin");
        }
        assertThat(Shipping.target(core, repos, PomMetadata.EMPTY, "bob:zqxlogin@repo.example.com/x", false)
                        .refusal())
                .startsWith("--repository `repo.example.com/x` is not `central`");
    }

    /** A login in a repository's URL is ignored, as jk lock ignores it: it is in no plan and no message. */
    @Test
    void aLoginInAUrlIsNotPartOfWhereAPublishGoes(@TempDir Path dir) throws Exception {
        Members.Member core = workspaceMembers(dir).get("core");
        List<RepositorySpec> repos =
                List.of(new RepositorySpec("priv", URI.create("https://deployer:pa55word@repo.example.com/releases/")));
        for (String to : List.of("priv", "https://deployer:pa55word@repo.example.com/releases/")) {
            List<Map<String, Object>> said = new ArrayList<>();
            Shipping.Target t = Notices.to(said::add, () -> Shipping.target(core, repos, PomMetadata.EMPTY, to, false));
            assertThat(t.url()).as(to).isEqualTo(URI.create("https://repo.example.com/releases/"));
            assertThat(t.realm()).as(to).isEqualTo("priv");
            assertThat(said).as(to).hasSize(1);
            assertThat(J.str(said.getFirst(), "message", ""))
                    .contains("jk ignores it")
                    .doesNotContain("pa55word");
        }
        assertThat(Shipping.target(core, repos, PomMetadata.EMPTY, "ftp://deployer:pa55word@corp/", false)
                        .refusal())
                .doesNotContain("pa55word");
    }

    @Test
    void eachVerbAsksForWhatJksDid() {
        assertThat(Shipping.Ask.of("publish")).isEqualTo(new Shipping.Ask(true, false, true));
        assertThat(Shipping.Ask.of("install")).isEqualTo(new Shipping.Ask(false, true, false));
        // jk native's executable is planned apart (Natives): of these it asks for nothing.
        assertThat(Shipping.Ask.of("native")).isEqualTo(new Shipping.Ask(false, false, false));
        // A library's sources jar comes with every build, as jk's: build asks for nothing more.
        assertThat(Shipping.Ask.of("build")).isEqualTo(new Shipping.Ask(false, false, false));
        assertThat(Planner.Want.of("publish", J.obj()).jar()).isTrue();
        // jk install and jk publish run the tests first, as jk's did, unless -S.
        assertThat(Planner.Want.of("install", J.obj()).runTests()).isTrue();
        assertThat(Planner.Want.of("publish", J.obj("skipTests", true)).runTests())
                .isFalse();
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

    private static Lockfile.Artifact shipped(String ga, String version, Scope... scopes) {
        return LockRows.jar(ga, version, "0".repeat(64), scopes[0]).withScopes(List.of(scopes));
    }
}
