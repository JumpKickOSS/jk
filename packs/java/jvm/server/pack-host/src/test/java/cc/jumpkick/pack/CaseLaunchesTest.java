// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class CaseLaunchesTest {

    private static JkBuild member(String name, String tables) {
        return JkBuildParser.parse(
                "name = \"" + name + "\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\nversion = 25\n" + tables);
    }

    /** Two applications whose tests bind one fixed port hold one lock; other members hold none. */
    @Test
    void theTestsOfMembersOnOneFixedPortTakeTurns(@TempDir Path dir) {
        String quarkus = "\n[java.quarkus]\nversion = \"4.0.2.1\"\n";
        assertThat(CaseLaunches.portLocks(member("web", quarkus), dir))
                .isEqualTo(CaseLaunches.portLocks(member("admin", quarkus), dir))
                .isEqualTo(J.list("java:test-port:8081"));
        assertThat(CaseLaunches.portLocks(member("lib", ""), dir)).isNull();
        assertThat(CaseLaunches.portLocks(member("boot", "\n[java.spring-boot]\nversion = \"4.1.2\"\n"), dir))
                .isNull();
    }
}
