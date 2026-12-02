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
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A keep-pins relock keeps the version the lock it replaces held for a transitive above what any
 * POM asks for: whether or not that version is the newest the repository lists, and when the root
 * that pulls it in takes its version from a platform BOM. A root left to the platform is no pin
 * below the lock (its selector's placeholder is not a version), so nothing under it is released.
 */
class LockKeepsNewestPinTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    private MavenStub upstream;

    /** Whether the project imports a platform BOM (one that manages app-lib, not runtime). */
    private boolean platform;

    @BeforeEach
    void publish() {
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
        upstream = new MavenStub(http)
                .leaf("org.junit.jupiter", "junit-jupiter", "6.1.0")
                .leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        // app-lib 1.0 asks for runtime 4.1.2 with a bare version: a floor.
        upstream.metadata("org.demo", "app-lib", "1.0").pom("org.demo", "app-lib", "1.0", """
                <project>
                  <groupId>org.demo</groupId><artifactId>app-lib</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency><groupId>org.demo</groupId><artifactId>runtime</artifactId><version>4.1.2</version></dependency>
                  </dependencies>
                </project>
                """);
        upstream.pom("org.demo", "the-bom", "1.0", """
                <project>
                  <groupId>org.demo</groupId><artifactId>the-bom</artifactId><version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement><dependencies>
                    <dependency><groupId>org.demo</groupId><artifactId>app-lib</artifactId><version>1.0</version></dependency>
                  </dependencies></dependencyManagement>
                </project>
                """);
    }

    @ParameterizedTest(name = "locked {0}, catalog {1}, platform {2}")
    @CsvSource({
        // the locked version is the newest release
        "4.2.0, '4.0.0,4.1.2,4.2.0', false",
        "4.2.0, '4.0.0,4.1.2,4.2.0', true",
        // the locked version is below a newer release
        "4.2.0, '4.0.0,4.1.2,4.2.0,4.3.0', false",
        "4.2.0, '4.0.0,4.1.2,4.2.0,4.3.0', true",
        // a qualifier Maven orders above the plain release (jakarta.inject-api's 2.0.1.MR)
        "4.1.2.MR, '4.1.2,4.1.2.MR', false",
        "4.1.2.MR, '4.1.2,4.1.2.MR', true",
    })
    void a_relock_keeps_the_locked_version_of_a_transitive(
            String locked, String catalog, boolean platform, @TempDir Path dir) throws Exception {
        this.platform = platform;
        String[] versions = catalog.split(",");
        upstream.metadata("org.demo", "runtime", versions);
        for (String v : versions) {
            upstream.pom("org.demo", "runtime", v, """
                    <project><groupId>org.demo</groupId><artifactId>runtime</artifactId><version>%s</version></project>
                    """.formatted(v));
        }
        JkBuild project = project();
        Lockfile fresh = new LockOrchestrator(repos(dir.resolve("fresh"))).lock(project, "test");
        assertThat(version(fresh))
                .as("a fresh lock takes what the POM asks for")
                .isEqualTo("4.1.2");

        // The lock being replaced held runtime higher, as an earlier manifest's own pin left it.
        Lockfile old = new LockOrchestrator(repos(dir.resolve("old"))).lock(project("runtime", locked), "test");
        assertThat(version(old)).isEqualTo(locked);
        Lockfile kept = new LockOrchestrator(repos(dir.resolve("kept")))
                .lockConservative(project, old, "test", List.of(), true, ResolveObserver.NOOP);
        assertThat(version(kept)).as("keep-pins relock").isEqualTo(locked);
    }

    private RepoGroup repos(Path dir) {
        return RepoGroup.of(new MavenRepo(
                "maven-stub", http.base(), new Http(), new Cas(dir.resolve("cache")), RepoCredential.ANONYMOUS, false));
    }

    private JkBuild project(String... more) {
        List<Dependency> deps = new ArrayList<>();
        // Under the platform the root takes its version from the BOM, as a Spring Boot starter does.
        deps.add(
                platform
                        ? Dependency.platformManaged("app-lib", "org.demo:app-lib")
                        : new Dependency("org.demo:app-lib", VersionSelector.parse("1.0")));
        for (int i = 0; i < more.length; i += 2) {
            deps.add(new Dependency("org.demo:" + more[i], VersionSelector.parse(more[i + 1])));
        }
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, deps);
        if (platform) {
            byScope.put(
                    Scope.PLATFORM,
                    List.of(Dependency.of("the-bom", "org.demo:the-bom", VersionSelector.parse("=1.0"))));
        }
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }

    private static String version(Lockfile lock) {
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (a.name().startsWith("org.demo:runtime:")) return a.version();
        }
        return "absent";
    }
}
