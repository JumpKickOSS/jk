// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class UserConfigEditorTest {

    private static final UserConfigEditor.CredentialTable GITLAB = new UserConfigEditor.CredentialTable(
            "gitlab",
            URI.create("https://gitlab.example/api/v4/projects/7/packages/maven/"),
            Map.of("token", "${ACME_PULL_TOKEN}"));

    @Test
    void a_credential_only_table_is_appended_after_what_the_file_holds() throws Exception {
        String out = UserConfigEditor.appendCredential("nerd-font = true", GITLAB);

        assertThat(out).isEqualTo("""
                nerd-font = true

                [repositories.gitlab]
                url = "https://gitlab.example/api/v4/projects/7/packages/maven/"
                credential-only = true
                token = "${ACME_PULL_TOKEN}"
                """);
        assertThat(UserConfigEditor.declaresRepository(out, "gitlab")).isTrue();
    }

    /** A repository the file already declares, as a table or as a key of [repositories], is left alone. */
    @Test
    void a_repository_the_file_declares_is_left_as_it_is(@TempDir Path home) throws Exception {
        Path config = home.resolve("config.toml");
        Files.writeString(config, "[repositories]\ngitlab = \"https://elsewhere.example/\"\n");

        assertThat(UserConfigEditor.addCredential(config, GITLAB)).isFalse();
        assertThat(Files.readString(config)).isEqualTo("[repositories]\ngitlab = \"https://elsewhere.example/\"\n");
    }

    @Test
    void a_missing_file_is_created_with_the_table(@TempDir Path home) throws Exception {
        Path config = home.resolve("jk").resolve("config.toml");

        assertThat(UserConfigEditor.addCredential(config, GITLAB)).isTrue();
        assertThat(Files.readString(config)).startsWith("[repositories.gitlab]\n");
    }

    /** A re-import finds the table it wrote; the same name at another URL is not that table. */
    @Test
    void a_repository_declared_at_the_same_url_is_recognised(@TempDir Path home) throws Exception {
        Path config = home.resolve("config.toml");
        UserConfigEditor.addCredential(config, GITLAB);

        assertThat(UserConfigEditor.declaresRepositoryAt(config, GITLAB)).isTrue();
        Files.writeString(config, "[repositories]\ngitlab = \"https://elsewhere.example/\"\n");
        assertThat(UserConfigEditor.declaresRepositoryAt(config, GITLAB)).isFalse();
    }
}
