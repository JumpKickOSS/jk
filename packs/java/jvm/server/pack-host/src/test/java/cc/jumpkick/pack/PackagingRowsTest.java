// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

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
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LockOrchestrator;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A lock covers its own edges whatever packaging the POM of a dependency names, and whatever type the
 * edge onto it does: the edge names the row, and the row the file the repository has.
 */
class PackagingRowsTest {

    @ParameterizedTest(name = "packaging {0}, edge type {1}")
    @CsvSource({
        // the POM's packaging, the edge's type (none: no <type>), the file published
        "aar, , lib-1.aar",
        "aar, aar, lib-1.aar",
        "bundle, , lib-1.jar",
        "bundle, bundle, lib-1.jar",
        "orbit, , lib-1.jar",
        "orbit, orbit, lib-1.jar",
        "maven-plugin, , lib-1.jar",
        "maven-plugin, maven-plugin, lib-1.jar",
        "hk2-jar, , lib-1.jar",
        "hk2-jar, hk2-jar, lib-1.jar",
        "eclipse-plugin, , lib-1.jar",
        "eclipse-plugin, eclipse-plugin, lib-1.jar",
        "ejb, ejb, lib-1.jar",
        "ejb, ejb-client, lib-1-client.jar",
        "jar, test-jar, lib-1-tests.jar",
        "jar, java-source, lib-1-sources.jar",
        "pom, , lib-1.pom",
        "pom, pom, lib-1.pom",
        "war, war, lib-1.war",
    })
    void an_edge_and_its_row_have_one_key(String packaging, String type, String file, @TempDir Path dir)
            throws Exception {
        Path repo = Files.createDirectories(dir.resolve("repo"));
        ResolutionsTest.put(repo, "org.junit.jupiter", "junit-jupiter", "6.1.0", List.of(), List.of(), "jar", null);
        ResolutionsTest.put(
                repo, "org.junit.platform", "junit-platform-launcher", "6.1.0", List.of(), List.of(), "jar", null);
        ResolutionsTest.put(repo, "g", "lib", "1", List.of(), List.of(), packaging, null);
        Path published = repo.resolve("g/lib/1");
        Files.deleteIfExists(published.resolve("lib-1.jar"));
        if (!file.endsWith(".pom")) Files.writeString(published.resolve(file), "the artifact");
        ResolutionsTest.put(repo, "g", "app", "1", List.of(), List.of(), "jar", null);
        Path app = repo.resolve("g/app/1/app-1.pom");
        Files.writeString(
                app,
                "<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>app</artifactId>"
                        + "<version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId>"
                        + "<version>1</version>" + (type == null ? "" : "<type>" + type + "</type>")
                        + "</dependency></dependencies></project>");
        Files.delete(app.resolveSibling("app-1.pom.sha1"));
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "fx", repo.toUri(), new Http(), new Cas(dir.resolve("cas")), RepoCredential.ANONYMOUS, false));
        JkBuild build = JkBuild.builder(new Project("x", "x", "1", 25))
                .dependencies(new JkBuild.Dependencies(
                        Map.of(Scope.MAIN, List.of(new Dependency("g:app", VersionSelector.parse("=1"))))))
                .build();

        Lockfile lock = new LockOrchestrator(repos).lock(build);

        assertThat(FrozenCoverage.missingRow(lock, Set.of())).isNull();
        Lockfile.Artifact row = lock.artifacts().stream()
                .filter(a -> a.moduleArtifact().equals("lib"))
                .reduce((a, b) -> {
                    throw new AssertionError("two rows: " + a.name() + ", " + b.name());
                })
                .orElseThrow();
        if (file.endsWith(".pom")) {
            assertThat(row.pomOnly()).isTrue();
            return;
        }
        assertThat(row.checksum()).isNotNull();
        assertThat(MavenLayout.artifactPath(row.coordinate())).isEqualTo("g/lib/1/" + file);
        assertThat(RowFile.of(row).name()).isEqualTo(file);
    }
}
