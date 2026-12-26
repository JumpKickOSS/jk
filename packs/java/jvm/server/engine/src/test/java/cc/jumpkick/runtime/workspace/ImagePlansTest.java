// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.workspace;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.image.ImageConfig;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** An image's settings: what was typed, then the project's {@code [image]}, then the user's {@code [image]}. */
class ImagePlansTest {

    @AfterEach
    void clear() {
        System.clearProperty("jk.env.JK_HOME");
    }

    @Test
    void what_was_typed_wins_over_the_project_and_the_project_over_the_user(@TempDir Path home) throws Exception {
        Files.writeString(home.resolve("config.toml"), """
                [image]
                registry = "user.example/images"
                tag = "user"
                user = "1000"
                engine = "user-docker"
                """);
        System.setProperty("jk.env.JK_HOME", home.toString());
        JkBuild project = JkBuildParser.parse("""
                name = "app"
                version = "1.0"

                [java]
                group = "com.acme"

                [image]
                base = "eclipse-temurin:{java-major-version}-jre"
                registry = "ghcr.io/acme"

                [java.image]
                sigstore = true
                """);

        ImageConfig own = ImagePlans.buildConfig(project, 21, null, null, null, false);
        assertThat(own.base()).isEqualTo("eclipse-temurin:21-jre");
        assertThat(own.registry()).isEqualTo("ghcr.io/acme");
        assertThat(own.tag()).isEqualTo("user");
        assertThat(own.user()).isEqualTo("1000");
        assertThat(own.dockerExecutable()).isEqualTo("user-docker");
        assertThat(own.sigstore()).isTrue();

        ImageConfig typed = ImagePlans.buildConfig(project, 21, "typed.example", "typed", "podman", false);
        assertThat(typed.registry()).isEqualTo("typed.example");
        assertThat(typed.tag()).isEqualTo("typed");
        assertThat(typed.dockerExecutable()).isEqualTo("podman");
    }
}
