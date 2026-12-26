// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.Platform;
import cc.jumpkick.model.Coordinate;
import java.util.List;
import org.junit.jupiter.api.Test;

class ClosureJarTest {

    private static final Platform LINUX = Platform.parse("linux-amd64");
    private static final Platform WINDOWS = Platform.parse("windows-arm64");

    @Test
    void a_line_reads_back_as_it_was_written() {
        for (String line : List.of(
                "g:a:1",
                "g:a:1:tests",
                "g:a:1:osx for darwin-amd64,darwin-arm64",
                "g:a:1:linux-x86_64 for linux-amd64")) {
            assertThat(ClosureJar.parse(line)).hasToString(line);
        }
        assertThat(new ClosureJar(Coordinate.parse("g:a:1:osx"), List.of("darwin-arm64", "darwin-amd64")))
                .hasToString("g:a:1:osx for darwin-amd64,darwin-arm64");
        assertThatThrownBy(() -> ClosureJar.parse("g:a:1 for solaris-sparc"))
                .isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void a_host_loads_its_own_platforms_jars_and_every_platforms() throws Exception {
        List<ClosureJar> closure = List.of(
                ClosureJar.parse("g:a:1"),
                ClosureJar.parse("g:n:1:lin for linux-amd64"),
                ClosureJar.parse("g:n:1:win for windows-amd64"));

        assertThat(ClosureJar.forHost("tool g:a", closure, LINUX))
                .extracting(ClosureJar::toString)
                .containsExactly("g:a:1", "g:n:1:lin for linux-amd64");
        assertThatThrownBy(() -> ClosureJar.forHost("tool g:a", closure, WINDOWS))
                .hasMessageContaining("tool g:a runs on g:n 1")
                .hasMessageContaining("pins none for windows-arm64 (it has lin, win)")
                .hasMessageContaining("run jk lock");
    }
}
