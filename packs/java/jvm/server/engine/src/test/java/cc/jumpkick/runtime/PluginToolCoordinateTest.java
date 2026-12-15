// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A tool coordinate in a {@code jk-plugin.toml} is written by the plugin author, so a
 * bare version is an exact pin — only an explicit caret/tilde floats. This is the opposite of the
 * {@code jk.toml} dependency convention, and deliberately so: android's r8/aapt2/manifest-merger
 * literals track one AGP tools line and must not drift off it.
 */
class PluginToolCoordinateTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    /** What the resolution said about releases it passed over. */
    private final List<String> unserved = new ArrayList<>();

    /** Version-list reads, counted off the server's own request log rather than a side counter. */
    private long metadataRequests() {
        return http.requested().stream()
                .filter(p -> p.endsWith("/maven-metadata.xml"))
                .count();
    }

    /** POM reads, counted off the server's own request log. */
    private long pomRequests() {
        return http.requested().stream().filter(p -> p.endsWith(".pom")).count();
    }

    /** POMs for {@code versions} of {@code group:artifact}: the releases a repository serves. */
    private void served(String group, String artifact, String... versions) {
        for (String v : versions) upstream.pomOnly(group, artifact, v, MavenStub.emptyPom(group, artifact, v));
    }

    private Coordinate resolve(Path tmp, String gav) throws Exception {
        return PluginBuild.resolveCoordinate(repos(tmp), gav, unserved::add);
    }

    @Test
    void a_bare_version_is_exact_and_costs_no_metadata_fetch(@TempDir Path tmp) throws Exception {
        upstream.metadata("com.android.tools", "r8", "8.5.35", "8.9.35", "8.13.19");

        Coordinate coord = resolve(tmp, "com.android.tools:r8:8.5.35");

        assertThat(coord.version()).isEqualTo("8.5.35");
        assertThat(metadataRequests())
                .describedAs("an exact pin must not consult maven-metadata.xml")
                .isEqualTo(0);
    }

    @Test
    void an_explicit_caret_floats_to_the_highest_stable_in_the_line(@TempDir Path tmp) throws Exception {
        upstream.metadata("org.springframework.boot", "spring-boot-loader", "4.0.0", "4.1.0", "4.2.0-RC1", "5.0.0");
        served("org.springframework.boot", "spring-boot-loader", "4.0.0", "4.1.0", "4.2.0-RC1", "5.0.0");

        Coordinate coord = resolve(tmp, "org.springframework.boot:spring-boot-loader:^4");

        assertThat(coord.version()).isEqualTo("4.1.0");
        assertThat(metadataRequests()).isEqualTo(1);
    }

    @Test
    void a_float_keeps_the_classifier_and_type(@TempDir Path tmp) throws Exception {
        upstream.metadata("com.google.protobuf", "protoc", "4.33.1", "4.34.0");
        served("com.google.protobuf", "protoc", "4.33.1", "4.34.0");

        Coordinate coord =
                resolve(tmp, "com.google.protobuf:protoc:^4.33.1:linux-x86_64!exe");

        assertThat(coord.version()).isEqualTo("4.34.0");
        assertThat(coord.classifier()).isEqualTo("linux-x86_64");
        assertThat(coord.type()).isEqualTo("exe");
    }

    @Test
    void a_bare_version_keeps_the_classifier_and_type(@TempDir Path tmp) throws Exception {
        Coordinate coord =
                resolve(tmp, "com.android.tools.build:aapt2:8.7.3-12006047:linux");

        assertThat(coord.version()).isEqualTo("8.7.3-12006047");
        assertThat(coord.classifier()).isEqualTo("linux");
        assertThat(metadataRequests()).isEqualTo(0);
    }

    @Test
    void an_equals_prefix_pins_exactly_and_is_stripped(@TempDir Path tmp) throws Exception {
        upstream.metadata("io.micronaut.aot", "micronaut-aot-cli", "3.1.0", "3.9.0");

        Coordinate coord = resolve(tmp, "io.micronaut.aot:micronaut-aot-cli:=3.1.0");

        assertThat(coord.version()).isEqualTo("3.1.0");
        assertThat(metadataRequests()).isEqualTo(0);
    }

    @Test
    void packager_tool_versions_follow_the_same_rule(@TempDir Path tmp) throws Exception {
        upstream.metadata("com.android.tools", "r8", "8.13.19", "8.20.0");
        served("com.android.tools", "r8", "8.13.19", "8.20.0");
        RepoGroup repos = repos(tmp);

        assertThat(PluginBuild.resolveToolVersion(repos, "com.android.tools:r8", "8.13.19", unserved::add))
                .isEqualTo("8.13.19");
        assertThat(metadataRequests()).isEqualTo(0);

        assertThat(PluginBuild.resolveToolVersion(repos, "com.android.tools:r8", "^8.13.19", unserved::add))
                .isEqualTo("8.20.0");
        assertThat(metadataRequests()).isEqualTo(1);
        assertThat(unserved).isEmpty();
    }

    /**
     * Maven Central lists a release hours before its mirror carries it; while Central refuses this
     * network no repository serves it. A float lands on the newest release that is served, and
     * says which it passed over (JK-CHJGC: quarkus 3.40.2.1 on 2026-12-14).
     */
    @Test
    void a_float_passes_over_a_listed_release_no_repository_serves(@TempDir Path tmp) throws Exception {
        upstream.metadata("io.quarkus", "quarkus-bootstrap-core", "3.40.1", "3.40.2", "3.40.2.1");
        served("io.quarkus", "quarkus-bootstrap-core", "3.40.1", "3.40.2");

        Coordinate coord = resolve(tmp, "io.quarkus:quarkus-bootstrap-core:^3.40.1");

        assertThat(coord.version()).isEqualTo("3.40.2");
        assertThat(unserved)
                .containsExactly("`io.quarkus:quarkus-bootstrap-core` `^3.40.1`: 3.40.2.1 is listed but no"
                        + " repository serves it yet; pinned 3.40.2");
    }

    @Test
    void an_exact_version_no_repository_serves_is_still_that_version(@TempDir Path tmp) throws Exception {
        upstream.metadata("io.quarkus", "quarkus-bootstrap-core", "3.40.2", "3.40.2.1");
        served("io.quarkus", "quarkus-bootstrap-core", "3.40.2");

        Coordinate coord = resolve(tmp, "io.quarkus:quarkus-bootstrap-core:3.40.2.1");

        // Never replaced, and nothing asked: the fetch that follows fails naming it, as before.
        assertThat(coord.version()).isEqualTo("3.40.2.1");
        assertThat(unserved).isEmpty();
        assertThat(metadataRequests()).isEqualTo(0);
        assertThat(pomRequests()).isEqualTo(0);
    }

    @Test
    void a_float_whose_newest_releases_none_serves_fails_naming_them(@TempDir Path tmp) throws Exception {
        upstream.metadata("io.quarkus", "quarkus-bootstrap-core", "3.39.0", "3.40.0", "3.40.1", "3.40.2", "3.40.2.1");
        served("io.quarkus", "quarkus-bootstrap-core", "3.39.0");

        assertThatThrownBy(() -> resolve(tmp, "io.quarkus:quarkus-bootstrap-core:^3.39.0"))
                .hasMessageContaining("3.40.2.1, 3.40.2, 3.40.1 are listed but no repository serves them")
                .hasMessageContaining("older versions were not tried");
        assertThat(pomRequests()).isEqualTo(3);
    }

    private RepoGroup repos(Path tmp) {
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(tmp.resolve("cas"))));
    }
}
