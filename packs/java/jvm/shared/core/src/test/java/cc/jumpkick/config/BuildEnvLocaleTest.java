// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Map;
import org.junit.jupiter.api.Test;

/** The locale and time zone a test JVM inherits are the caller's shell's. */
class BuildEnvLocaleTest {

    @Test
    void the_callers_shell_names_the_locale_and_the_zone() throws Exception {
        Map<String, String> shell =
                Map.of("LANG", "de_DE.UTF-8", "LC_TIME", "fr_FR.UTF-8", "TERM", "xterm", "TZ", "Asia/Tokyo");
        assertThat(RequestShell.where(shell, BuildEnv::locale))
                .containsEntry("LANG", "de_DE.UTF-8")
                .containsEntry("LC_TIME", "fr_FR.UTF-8")
                .doesNotContainKeys("TERM", "TZ");
        assertThat(RequestShell.where(shell, () -> String.valueOf(BuildEnv.timeZone())))
                .isEqualTo("Asia/Tokyo");
        assertThat(RequestShell.where(Map.of("TZ", " "), () -> String.valueOf(BuildEnv.timeZone())))
                .as("a blank zone is none")
                .isEqualTo("null");
    }
}
