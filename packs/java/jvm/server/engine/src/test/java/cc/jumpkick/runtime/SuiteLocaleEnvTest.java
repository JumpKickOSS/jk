// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.TestEnv;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A test JVM runs in a fixed locale, {@code en-US} unless the module's {@code [test] locale} names
 * another, so the caller's {@code LANG} and {@code LC_*} neither reach the suite nor key it and hosts
 * on {@code en_US}, {@code C.UTF-8} and {@code de_DE} share its result. Under {@code
 * [test] locale = "inherit"} the locale variables a suite is keyed on are the caller's, the shell
 * running {@code jk}, and so are the ones its test JVM gets: {@code LC_TIME=de_DE.UTF-8 jk test}
 * reaches the suite and its key. The terminal is not: a test JVM's {@code TERM} is a fixed {@code dumb} and no other terminal
 * variable reaches it, so a suite started from another terminal keys and runs the same, unless the
 * module declares {@code TERM}.
 */
class SuiteLocaleEnvTest {

    @TempDir
    Path tmp;

    @Test
    void a_locale_that_is_not_a_tag_is_refused() {
        assertThatThrownBy(() -> project("[test]\nlocale = \"de_DE.UTF-8\"\n"))
                .hasMessageContaining("[test].locale must be a BCP 47 tag");
    }

    @Test
    void a_module_that_declares_term_gets_the_callers() throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name    = "m"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [env]
                optional = ["TERM"]
                """);
        JkBuild project = JkBuildParser.parse(tmp.resolve("jk.toml"));

        assertThat(jvmEnv(project, Map.of("PATH", "/bin", "TERM", "xterm-kitty")))
                .containsEntry("TERM", "xterm-kitty");
    }

    private Map<String, String> jvmEnv(JkBuild project, Map<String, String> shell) throws Exception {
        return WorkerEnv.withEngineEnvironment(
                Map.of("PATH", "/engine/bin", "TERM", "xterm-256color"),
                () -> RequestShell.where(
                        shell, () -> TestEnv.forModuleUnseeded(project, tmp, BuildLayout.of(tmp, project))
                                .environment()));
    }

    private JkBuild project(String tables) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name    = "m"
                version = "1.0.0"

                [java]
                group   = "com.example"
                """ + tables);
        return JkBuildParser.parse(tmp.resolve("jk.toml"));
    }
}
