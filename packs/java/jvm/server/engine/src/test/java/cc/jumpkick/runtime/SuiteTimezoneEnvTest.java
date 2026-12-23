// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A test JVM runs in a fixed time zone, UTC unless the module's {@code [test] timezone} names
 * another, so neither the zone the engine was started in nor the caller's {@code TZ} decides what a
 * suite computes, and two hosts in two zones share its result. Under {@code timezone =
 * "inherit"} the caller's {@code TZ} (the request's, not the engine's) reaches the JVM and keys the
 * suite.
 */
class SuiteTimezoneEnvTest {

    @TempDir
    Path tmp;

    @Test
    void a_zone_that_is_not_one_is_refused() {
        assertThatThrownBy(() -> project("[test]\ntimezone = \"Mars/Olympus\"\n"))
                .hasMessageContaining("[test].timezone must be a zone id");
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
