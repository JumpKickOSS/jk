// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import cc.jumpkick.version.Versions;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.assertj.core.api.SoftAssertions;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every JUnit artifact on a test classpath is of one release, whatever the libraries on it bring. An
 * engine, a launcher and a Platform of different releases do not run together: Jupiter 5.10.2 beside
 * ArchUnit 1.4.1, which brings Platform 1.12.2, fails to discover, and so do most other pairs.
 */
class LockOneJUnitReleaseTest {

    private static final List<String> RELEASES =
            List.of("5.8.2", "5.9.3", "5.10.2", "5.11.4", "5.12.2", "5.13.4", "5.14.1", "6.0.1", "6.1.3");

    private static final String JUPITER = "org.junit.jupiter";
    private static final String PLATFORM = "org.junit.platform";

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    private final MavenStub upstream = new MavenStub(http);

    @Test
    void a_declared_jupiter_holds_the_platform_a_library_brings(@TempDir Path dir) throws Exception {
        serve();
        SoftAssertions softly = new SoftAssertions();
        for (String declared : RELEASES) {
            for (String brought : RELEASES) {
                Lockfile lock = lock(
                        dir,
                        Map.of(
                                Scope.TEST,
                                List.of(
                                        dep(JUPITER + ":junit-jupiter", declared),
                                        dep("com.example:engine-lib", brought))));
                softly.assertThat(strays(lock, declared))
                        .as("Jupiter %s beside an engine for %s", declared, brought)
                        .isEmpty();
            }
        }
        softly.assertAll();
    }

    @Test
    void the_newest_a_library_asks_for_decides_where_the_module_declares_none(@TempDir Path dir) throws Exception {
        serve();
        SoftAssertions softly = new SoftAssertions();
        for (String jupiter : RELEASES) {
            for (String brought : RELEASES) {
                Lockfile lock = lock(
                        dir,
                        Map.of(
                                Scope.TEST,
                                List.of(
                                        dep("com.example:jupiter-lib", jupiter),
                                        dep("com.example:engine-lib", brought))));
                String newest = Versions.compare(jupiter, brought) >= 0 ? jupiter : brought;
                softly.assertThat(strays(lock, newest))
                        .as("a library's Jupiter %s beside an engine for %s", jupiter, brought)
                        .isEmpty();
            }
        }
        softly.assertAll();
    }

    /** Main's JUnit is on the test classpath as it is: a newer one there is the tests' too. */
    @Test
    void the_main_dependencies_junit_is_the_tests(@TempDir Path dir) throws Exception {
        serve();
        SoftAssertions softly = new SoftAssertions();
        for (String declared : List.of("5.8.2", "5.12.2", "6.1.3")) {
            for (String brought : List.of("5.8.2", "5.12.2", "6.1.3")) {
                Lockfile lock = lock(
                        dir,
                        Map.of(
                                Scope.MAIN, List.of(dep("com.example:engine-lib", brought)),
                                Scope.TEST, List.of(dep(JUPITER + ":junit-jupiter", declared))));
                String newest = Versions.compare(declared, brought) >= 0 ? declared : brought;
                softly.assertThat(strays(lock, newest))
                        .as("Jupiter %s, main's engine for %s", declared, brought)
                        .isEmpty();
            }
        }
        softly.assertAll();
    }

    /**
     * A build that holds back at 5.14 under a BOM of 6: the tables manage each artifact but the empty
     * aggregate at 5.14.1, so that is the release, whether the launcher is declared or added.
     */
    @Test
    void the_engine_the_tables_manage_is_the_release_under_a_bom_of_another(@TempDir Path dir) throws Exception {
        serve();
        StringBuilder bom = new StringBuilder(
                "<project><groupId>org.junit</groupId><artifactId>junit-bom</artifactId><version>6.1.3</version>"
                        + "<packaging>pom</packaging><dependencyManagement><dependencies>");
        List<Dependency> managed = new ArrayList<>();
        for (String module : List.of(
                JUPITER + ":junit-jupiter",
                JUPITER + ":junit-jupiter-api",
                JUPITER + ":junit-jupiter-engine",
                PLATFORM + ":junit-platform-commons",
                PLATFORM + ":junit-platform-engine",
                PLATFORM + ":junit-platform-launcher")) {
            String[] ga = module.split(":");
            bom.append("<dependency><groupId>" + ga[0] + "</groupId><artifactId>" + ga[1]
                    + "</artifactId><version>6.1.3</version></dependency>");
            if (ga[1].equals("junit-jupiter") || ga[1].equals("junit-platform-launcher")) continue;
            managed.add(dep(module, ga[0].equals(PLATFORM) ? "1.14.1" : "5.14.1"));
        }
        upstream.pom("org.junit", "junit-bom", "6.1.3", bom + "</dependencies></dependencyManagement></project>");
        Dependency aggregate = Dependency.platformManaged("junit-jupiter", JUPITER + ":junit-jupiter");
        for (List<Dependency> tests :
                List.of(List.of(aggregate), List.of(aggregate, dep(PLATFORM + ":junit-platform-launcher", "1.14.1")))) {
            Lockfile lock = lock(
                    dir,
                    Map.of(
                            Scope.PLATFORM, List.of(dep("org.junit:junit-bom", "6.1.3")),
                            Scope.MANAGED, managed,
                            Scope.TEST, tests));
            assertThat(strays(lock, "5.14.1")).as("%s", tests).containsExactly(JUPITER + ":junit-jupiter:jar:@6.1.3");
        }
    }

    /** The JUnit rows of {@code lock} at another release than Jupiter {@code release}'s, and what is missing. */
    private static List<String> strays(Lockfile lock, String release) {
        List<String> out = new ArrayList<>();
        List<String> seen = new ArrayList<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (!a.name().startsWith("org.junit.")) continue;
            String want = a.name().startsWith(PLATFORM) ? JupiterLine.platformVersion(release) : release;
            seen.add(a.name().split(":")[1]);
            if (!a.version().equals(want)) out.add(a.name() + "@" + a.version());
        }
        for (String needed : List.of(
                "junit-jupiter-api",
                "junit-jupiter-engine",
                "junit-platform-commons",
                "junit-platform-engine",
                "junit-platform-launcher")) {
            if (!seen.contains(needed)) out.add("no " + needed);
        }
        return out;
    }

    /** The releases as Central serves them, a library with an engine for each and one with a Jupiter for each. */
    private void serve() {
        String[] platforms = RELEASES.stream().map(JupiterLine::platformVersion).toArray(String[]::new);
        String[] jupiters = RELEASES.toArray(String[]::new);
        for (String artifact : List.of("commons", "engine", "launcher")) {
            upstream.metadata(PLATFORM, "junit-platform-" + artifact, platforms);
        }
        for (String artifact : List.of("junit-jupiter", "junit-jupiter-api", "junit-jupiter-engine")) {
            upstream.metadata(JUPITER, artifact, jupiters);
        }
        upstream.metadata("com.example", "engine-lib", jupiters);
        upstream.metadata("com.example", "jupiter-lib", jupiters);
        for (String j : RELEASES) {
            String p = JupiterLine.platformVersion(j);
            pom(PLATFORM, "junit-platform-commons", p);
            pom(PLATFORM, "junit-platform-engine", p, PLATFORM + ":junit-platform-commons:" + p);
            pom(PLATFORM, "junit-platform-launcher", p, PLATFORM + ":junit-platform-engine:" + p);
            pom(JUPITER, "junit-jupiter-api", j, PLATFORM + ":junit-platform-commons:" + p);
            pom(
                    JUPITER,
                    "junit-jupiter-engine",
                    j,
                    PLATFORM + ":junit-platform-engine:" + p,
                    JUPITER + ":junit-jupiter-api:" + j);
            pom(
                    JUPITER,
                    "junit-jupiter",
                    j,
                    JUPITER + ":junit-jupiter-api:" + j,
                    JUPITER + ":junit-jupiter-engine:" + j);
            pom("com.example", "engine-lib", j, PLATFORM + ":junit-platform-engine:" + p);
            pom("com.example", "jupiter-lib", j, JUPITER + ":junit-jupiter:" + j);
        }
    }

    private void pom(String group, String artifact, String version, String... deps) {
        StringBuilder out = new StringBuilder("<project><groupId>" + group + "</groupId><artifactId>" + artifact
                + "</artifactId><version>" + version + "</version><dependencies>");
        for (String dep : deps) {
            String[] gav = dep.split(":");
            out.append("<dependency><groupId>").append(gav[0]).append("</groupId><artifactId>");
            out.append(gav[1]).append("</artifactId><version>").append(gav[2]).append("</version></dependency>");
        }
        upstream.pom(group, artifact, version, out + "</dependencies></project>");
    }

    private Lockfile lock(Path dir, Map<Scope, List<Dependency>> byScope) throws Exception {
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "maven-stub", http.base(), new Http(), new Cas(dir.resolve("cache")), RepoCredential.ANONYMOUS, false));
        JkBuild project = new JkBuild(
                new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(new EnumMap<>(byScope)));
        return new LockOrchestrator(repos).lock(project, List.of(), true, ResolveObserver.NOOP);
    }

    private static Dependency dep(String module, String version) {
        return new Dependency(module, VersionSelector.parse("=" + version));
    }
}
