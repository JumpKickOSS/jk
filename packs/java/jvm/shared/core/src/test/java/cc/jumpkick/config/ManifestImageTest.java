// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/**
 * {@code [image]} is read by the manifest owner into {@link JkBuild#image()}. Every case here goes
 * through {@link JkBuildParser#parse(Path)} rather than a private {@code [image]} parser, so the
 * owner's document policy — the syntax-error message and {@link Interpolation}'s whitelist — decides
 * what these cases.
 */
class ManifestImageTest {

    @TempDir
    Path dir;

    /** {@code toml} under a project block, read as the manifest owner reads it. */
    private ImageTable image(String toml) throws IOException {
        Path file = dir.resolve("jk.toml");
        Files.writeString(file, "name = \"demo\"\nversion = \"1.0\"\n\n[java]\ngroup = \"demo\"\n" + toml);
        return JkBuildParser.parse(file).image();
    }

    @Test
    void reads_the_table() throws IOException {
        var data = image("""
                [image]
                base = "eclipse-temurin:{java-major-version}-jre"
                name = "acme-demo"
                registry = "ghcr.io/acme"
                ports = [8080, 9990]
                platforms = ["linux/amd64"]
                engine = "podman"
                user = 1000
                env = { LANG = "C.UTF-8" }

                [java.image]
                main = "demo.Main"
                aot-cache = true
                referrers = false
                sigstore = true
                """);
        assertThat(data.base()).isEqualTo("eclipse-temurin:{java-major-version}-jre");
        assertThat(data.name()).isEqualTo("acme-demo");
        assertThat(data.registry()).isEqualTo("ghcr.io/acme");
        assertThat(data.ports()).containsExactly(8080, 9990);
        assertThat(data.platforms()).containsExactly("linux/amd64");
        assertThat(data.dockerExecutable()).isEqualTo("podman");
        assertThat(data.user()).isEqualTo("1000");
        assertThat(data.main()).isEqualTo("demo.Main");
        assertThat(data.aotCache()).isTrue();
        assertThat(data.referrers()).isFalse();
        assertThat(data.sigstore()).isTrue();
        assertThat(data.env()).containsEntry("LANG", "C.UTF-8");
    }

    @Test
    void training_env_is_its_own_table() throws IOException {
        var data = image("""
                [java.image]
                aot-cache = true
                [image.env]
                LANG = "C.UTF-8"
                [java.image.training-env]
                SPRING_FLYWAY_ENABLED = "false"
                """);
        assertThat(data.trainingEnv()).containsExactly(Map.entry("SPRING_FLYWAY_ENABLED", "false"));
        assertThat(data.env()).doesNotContainKey("SPRING_FLYWAY_ENABLED");
    }

    @Test
    void a_member_inherits_the_roots_registry_facts_and_keeps_its_own_image_identity() {
        ImageTable root = new ImageTable(
                "eclipse-temurin:25-jre",
                "platform",
                "app",
                List.of(9000),
                Map.of("LANG", "C.UTF-8", "TZ", "UTC"),
                Map.of(),
                Map.of("team", "core"),
                "ghcr.io/acme",
                "edge",
                List.of("linux/amd64", "linux/arm64"),
                "acme.Platform",
                "podman",
                "Dockerfile",
                true,
                false,
                true);
        ImageTable member = new ImageTable(
                null,
                null,
                null,
                List.of(8080),
                Map.of("TZ", "Europe/Oslo"),
                Map.of(),
                Map.of(),
                null,
                null,
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null);

        ImageTable inherited = ManifestImage.inheritFromRoot(member, root, false);

        // workspace-wide facts flow down; the member's own value wins per key
        assertThat(inherited.base()).isEqualTo("eclipse-temurin:25-jre");
        assertThat(inherited.user()).isEqualTo("app");
        assertThat(inherited.registry()).isEqualTo("ghcr.io/acme");
        assertThat(inherited.tag()).isEqualTo("edge");
        assertThat(inherited.platforms()).containsExactly("linux/amd64", "linux/arm64");
        assertThat(inherited.env()).containsEntry("LANG", "C.UTF-8").containsEntry("TZ", "Europe/Oslo");
        assertThat(inherited.labels()).containsEntry("team", "core");
        assertThat(inherited.dockerExecutable()).isEqualTo("podman");
        assertThat(inherited.aotCache()).isTrue();
        assertThat(inherited.referrers()).isFalse();
        assertThat(inherited.sigstore())
                .as("signing a push is the project's default")
                .isTrue();
        // the image's identity is the member's alone: two members must not push the same name
        assertThat(inherited.name()).isNull();
        assertThat(inherited.main()).isNull();
        assertThat(inherited.ports()).containsExactly(8080);
        assertThat(inherited.dockerFile()).isNull();
        // a root with no table changes nothing
        assertThat(ManifestImage.inheritFromRoot(member, ImageTable.EMPTY, false))
                .isSameAs(member);
    }

    @Test
    void a_node_member_takes_neither_the_roots_jre_base_nor_its_aot_cache() {
        ImageTable root = new ImageTable(
                "eclipse-temurin:25-jre",
                null,
                null,
                List.of(),
                Map.of(),
                Map.of(),
                Map.of("team", "core"),
                "ghcr.io/acme",
                "edge",
                List.of(),
                null,
                null,
                null,
                true,
                false,
                null);

        ImageTable inherited = ManifestImage.inheritFromRoot(ImageTable.EMPTY, root, true);

        assertThat(inherited.base()).isNull();
        assertThat(inherited.aotCache()).isNull();
        assertThat(inherited.registry()).isEqualTo("ghcr.io/acme");
        assertThat(inherited.tag()).isEqualTo("edge");
        assertThat(inherited.labels()).containsEntry("team", "core");
        assertThat(inherited.referrers())
                .as("whether a registry takes referrers is the registry's fact, not the JVM's")
                .isFalse();
    }

    /** What every language's image has moved to {@code [image]}; the refusal says where. */
    @ParameterizedTest
    @ValueSource(strings = {"base", "name", "user", "registry", "tag", "ports", "env", "labels", "platforms", "files"})
    void a_core_key_under_the_java_table_is_refused_naming_its_place(String key) {
        assertThatThrownBy(() -> image("[java.image]\n" + key + " = \"x\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.image] `" + key + "`")
                .hasMessageContaining("write `" + key + "` under [image]");
    }

    @Test
    void the_engine_took_the_place_of_docker_executable() {
        assertThatThrownBy(() -> image("[java.image]\ndocker-executable = \"podman\"\n"))
                .hasMessageContaining("write `engine` under [image]");
    }

    @Test
    void a_jvm_key_is_not_the_core_tables() {
        assertThatThrownBy(() -> image("[image]\naot-cache = true\n"))
                .hasMessageContaining("[image] unknown key `aot-cache`");
    }

    @Test
    void absent_table_is_empty() throws IOException {
        assertThat(image("")).isEqualTo(ImageTable.EMPTY);
    }

    /**
     * The owner's interpolation whitelist reaches {@code [image]}. It has to: {@code image.registry}
     * is where a built image is pushed, and an environment-dependent one means the same commit
     * publishes to different registries on different machines. The private parser had no guard.
     */
    @Test
    void interpolation_outside_the_whitelist_is_rejected() {
        assertThatThrownBy(() -> image("""
                        [image]
                        registry = "${MY_REGISTRY}"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("image.registry");
    }

    /** A manifest that exists and does not parse is an error, not "no [image] table". */
    @Test
    void malformed_manifest_is_not_silently_empty() {
        assertThatThrownBy(() -> image("[image\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("failed to parse jk.toml");
    }

    @Test
    void project_layer_wins_over_global_field_by_field() {
        var project = new ImageTable(
                "project-base",
                null,
                null,
                List.of(),
                Map.of("A", "project"),
                Map.of(),
                Map.of(),
                null,
                null,
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null);
        var global = new ImageTable(
                "global-base",
                "global-name",
                "nobody",
                List.of(8080),
                Map.of("A", "global", "B", "global"),
                Map.of(),
                Map.of(),
                "ghcr.io/acme",
                null,
                List.of(),
                null,
                null,
                null,
                true,
                false,
                true);
        var merged = ManifestImage.merge(project, global);
        assertThat(merged.base()).isEqualTo("project-base");
        assertThat(merged.name())
                .as("an unset project name falls back to the global one")
                .isEqualTo("global-name");
        assertThat(merged.user()).isEqualTo("nobody");
        assertThat(merged.registry()).isEqualTo("ghcr.io/acme");
        assertThat(merged.ports()).containsExactly(8080);
        assertThat(merged.env()).containsEntry("A", "project").containsEntry("B", "global");
        assertThat(merged.aotCache()).isTrue();
        assertThat(merged.referrers()).isFalse();
        assertThat(merged.sigstore()).isTrue();
    }
}
