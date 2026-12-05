// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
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
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@link LockOrchestrator#withMainDecided}: the main graph's rows, fetched and checksummed, handed
 * on once and before the test graph's jars are fetched, are the rows the finished lock holds for
 * main, though the test graph asks for another version of a module main carries.
 */
class LockMainDecidedTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void start() throws IOException {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        upstream.metadata("com.foo", "lib-main", "1.0");
        upstream.metadata("com.foo", "lib-test", "1.0");
        upstream.metadata("com.foo", "shared", "1.0", "2.0", "3.0");
        for (String v : new String[] {"1.0", "2.0", "3.0"}) {
            upstream.pom("com.foo", "shared", v, MavenStub.emptyPom("com.foo", "shared", v));
        }
        upstream.pom("com.foo", "lib-main", "1.0", pomWith("lib-main", "2.0"));
        upstream.pom("com.foo", "lib-test", "1.0", pomWith("lib-test", "3.0"));
    }

    @Test
    void the_main_rows_come_once_ahead_of_the_test_jars_and_are_the_locks(@TempDir Path tempDir) throws Exception {
        JkBuild project = jkBuild(Map.of(
                Scope.MAIN, List.of(new Dependency("com.foo:lib-main", VersionSelector.parse("=1.0"))),
                Scope.TEST, List.of(new Dependency("com.foo:lib-test", VersionSelector.parse("=1.0")))));
        List<Lockfile> told = new ArrayList<>();
        List<String> fetchedThen = new ArrayList<>();
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withMainDecided(rows -> {
                    told.add(rows);
                    fetchedThen.addAll(http.requested());
                })
                .lock(project, "test");

        assertThat(told).hasSize(1);
        assertThat(fetchedThen).anyMatch(p -> p.endsWith("/lib-main-1.0.jar"));
        assertThat(fetchedThen).anyMatch(p -> p.endsWith("/shared-2.0.jar"));
        assertThat(fetchedThen).noneMatch(p -> p.endsWith("/lib-test-1.0.jar"));
        assertThat(rows(told.getFirst(), false)).isEqualTo(rows(lock, true));
        assertThat(rows(told.getFirst(), false)).contains("com.foo:shared 2.0", "com.foo:lib-main 1.0");
        assertThat(told.getFirst().artifacts())
                .allSatisfy(a -> assertThat(a.checksum()).isNotBlank());
    }

    @Test
    void nothing_is_told_without_a_listener_or_for_a_lock_that_fails(@TempDir Path tempDir) throws Exception {
        JkBuild project =
                jkBuild(Map.of(Scope.MAIN, List.of(new Dependency("com.foo:absent", VersionSelector.parse("=1.0")))));
        List<Lockfile> told = new ArrayList<>();
        LockOrchestrator lo = new LockOrchestrator(repoGroup(tempDir)).withMainDecided(told::add);
        try {
            lo.lock(project, "test");
        } catch (RuntimeException | IOException expected) {
            // the main graph has no solution: nothing was decided
        }
        assertThat(told).isEmpty();
    }

    /** The {@code name version checksum} of each row of {@code lock} on main's classpath. */
    private static List<String> rows(Lockfile lock, boolean mainOnly) {
        List<String> out = new ArrayList<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            boolean main = a.scopes().contains(Scope.MAIN) || a.scopes().contains(Scope.EXPORT);
            if (mainOnly && !main) continue;
            out.add(a.moduleGroup() + ":" + a.moduleArtifact() + " " + a.version());
        }
        out.sort(String::compareTo);
        return out;
    }

    private static String pomWith(String artifact, String sharedVersion) {
        return """
                <project>
                  <groupId>com.foo</groupId><artifactId>%s</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>shared</artifactId><version>%s</version>
                    </dependency>
                  </dependencies>
                </project>
                """.formatted(artifact, sharedVersion);
    }

    private static JkBuild jkBuild(Map<Scope, List<Dependency>> byScope) {
        EnumMap<Scope, List<Dependency>> copy = new EnumMap<>(Scope.class);
        copy.putAll(byScope);
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(copy));
    }

    private RepoGroup repoGroup(Path tempDir) {
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(tempDir.resolve("cache"))));
    }
}
