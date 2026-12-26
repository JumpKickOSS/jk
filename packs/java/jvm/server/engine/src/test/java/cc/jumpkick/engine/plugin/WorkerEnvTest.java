// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.EnvConfig;
import cc.jumpkick.model.EnvDecl;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The allow-list rule: what of the daemon's environment a worker may start with, and what a module adds. */
class WorkerEnvTest {

    @Test
    void only_the_machine_and_the_workers_own_jk_settings_are_allowed() {
        assertThat(List.of("PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "LC_MESSAGES", "JK_HOME", "JK_NONINTERACTIVE"))
                .allMatch(n -> WorkerEnv.allowed(n, false));
        assertThat(List.of(
                        "JAVA_HOME",
                        "FAKE_SECRET",
                        "GITHUB_TOKEN",
                        "SSH_AUTH_SOCK",
                        "JK_REPO_NEXUS_TOKEN",
                        "JK_GIT_CRED_PASS",
                        "JK_JDK"))
                .noneMatch(n -> WorkerEnv.allowed(n, false));
    }

    @Test
    void the_proxy_display_and_container_runtime_are_the_machines() {
        assertThat(List.of(
                        "https_proxy",
                        "NO_PROXY",
                        "DISPLAY",
                        "XAUTHORITY",
                        "WAYLAND_DISPLAY",
                        "XDG_RUNTIME_DIR",
                        "DOCKER_HOST",
                        "CONTAINER_HOST",
                        "TESTCONTAINERS_RYUK_DISABLED",
                        "TESTCONTAINERS_HUB_IMAGE_NAME_PREFIX"))
                .allMatch(n -> WorkerEnv.allowed(n, false));
        assertThat(List.of("ftp_proxy", "DESKTOP_SESSION", "DOCKER_AUTH_TOKEN"))
                .noneMatch(n -> WorkerEnv.allowed(n, false));
        assertThat(WorkerEnv.allowed("HTTPS_PROXY", true)).isTrue();
        assertThat(WorkerEnv.allowed("https_proxy", true)).isTrue();
    }

    @Test
    void windows_names_match_without_regard_to_case() {
        assertThat(WorkerEnv.allowed("path", true)).isTrue();
        assertThat(WorkerEnv.allowed("path", false)).as("POSIX names are exact").isFalse();
        assertThat(WorkerEnv.allowed("SYSTEMROOT", true)).isTrue();
    }

    @Test
    void with_layers_later_over_earlier() {
        WorkerEnv env = WorkerEnv.policy(EnvConfig.EMPTY).with(Map.of("A", "1")).with(Map.of("A", "2", "B", "2"));
        assertThat(env.extras()).containsExactlyInAnyOrderEntriesOf(Map.of("A", "2", "B", "2"));
    }

    @Test
    void declared_vars_resolve_through_the_build_s_environment(@TempDir Path tmp) {
        EnvConfig config = new EnvConfig(
                false,
                List.of(),
                List.of("JK_UNSET_ON_PURPOSE"),
                List.of(new EnvDecl.Set("SCRATCH", "${module}/scratch")),
                Map.of());

        Map<String, String> declared = WorkerEnv.declared(config, tmp, null);

        assertThat(Path.of(declared.get("SCRATCH")))
                .isEqualTo(tmp.resolve("scratch").toAbsolutePath());
        assertThat(declared).as("an unset forward is absent, not empty").doesNotContainKey("JK_UNSET_ON_PURPOSE");
    }
}
