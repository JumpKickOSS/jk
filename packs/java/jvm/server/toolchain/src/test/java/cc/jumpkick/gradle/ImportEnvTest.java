// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.GlobalConfig;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * An import runs the project's own Gradle build to read its model: it gets a minimal environment,
 * not the caller's whole shell, and never jk's own secrets, even when the user names one.
 */
class ImportEnvTest {

    private static final Map<String, String> CALLER = Map.ofEntries(
            Map.entry("PATH", "/usr/bin"),
            Map.entry("HOME", "/home/u"),
            Map.entry("LANG", "C.UTF-8"),
            Map.entry("LC_ALL", "C"),
            Map.entry("TZ", "UTC"),
            Map.entry("https_proxy", "http://proxy:3128"),
            Map.entry("GRADLE_USER_HOME", "/home/u/.gradle"),
            Map.entry("GITHUB_TOKEN", "gh-secret"),
            Map.entry("AWS_SECRET_ACCESS_KEY", "aws-secret"),
            Map.entry("ORG_GRADLE_PROJECT_mavenPassword", "repo-secret"),
            Map.entry("ARTIFACTORY_USER", "me"),
            Map.entry("JK_REPO_CORP_TOKEN", "jk-secret"),
            Map.entry("JK_CACHE_REMOTE_TOKEN", "cache-secret"));

    @Test
    void the_build_gets_a_minimal_environment() {
        Map<String, String> env = ImportEnv.of(CALLER, List.of());
        assertThat(env.keySet())
                .containsExactlyInAnyOrder("PATH", "HOME", "LANG", "LC_ALL", "TZ", "https_proxy", "GRADLE_USER_HOME");
    }

    @Test
    void the_user_names_more_but_never_jks_own_secrets() {
        Map<String, String> env = ImportEnv.of(
                CALLER, List.of("artifactory_user", "ORG_GRADLE_PROJECT_mavenPassword", "JK_REPO_CORP_TOKEN"));
        assertThat(env)
                .containsEntry("ARTIFACTORY_USER", "me")
                .containsEntry("ORG_GRADLE_PROJECT_mavenPassword", "repo-secret")
                .doesNotContainKeys(
                        "JK_REPO_CORP_TOKEN", "JK_CACHE_REMOTE_TOKEN", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY");
    }

    @Test
    void the_users_config_names_them(@TempDir Path dir) throws Exception {
        Path config = dir.resolve("config.toml");
        Files.writeString(config, "[import]\nenv = [\"ARTIFACTORY_USER\", \"ARTIFACTORY_PASSWORD\"]\n");
        assertThat(GlobalConfig.importEnv(config)).containsExactly("ARTIFACTORY_USER", "ARTIFACTORY_PASSWORD");
        Files.writeString(config, "[import]\nenv = \"A, B\"\n");
        assertThat(GlobalConfig.importEnv(config)).containsExactly("A", "B");
        assertThat(GlobalConfig.importEnv(dir.resolve("absent.toml"))).isEmpty();
    }
}
