// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;

/** jk's own processes keep temporary files on disk: /var/tmp on Linux, where /tmp is often RAM. */
class HostTempTest {

    @Test
    void a_tmpdir_the_caller_names_is_theirs() {
        assertThat(HostTemp.named(List.of("-Xmx1g", "-Djava.io.tmpdir=/scratch")))
                .isTrue();
        assertThat(HostTemp.named(List.of("-J-Djava.io.tmpdir=/scratch"))).isTrue();
        assertThat(HostTemp.named(List.of("-Xmx1g", "-Djava.io.tmpdirx"))).isFalse();
    }

    @Test
    void entries_lie_in_the_processs_directory_under_names_the_sweep_knows() throws IOException {
        Path dir = HostTemp.directory("zinc");
        Path file = HostTemp.file("plugin", ".spec");
        try {
            assertThat(dir.getParent()).isEqualTo(HostTemp.dir());
            assertThat(dir.getFileName().toString()).startsWith("jk-zinc-");
            assertThat(file.getParent()).isEqualTo(HostTemp.dir());
            assertThat(file.getFileName().toString()).startsWith("jk-plugin-").endsWith(".spec");
        } finally {
            Files.deleteIfExists(dir);
            Files.deleteIfExists(file);
        }
    }

    @Test
    void a_forked_jvm_takes_the_directory_the_process_uses() {
        assertThat(HostTemp.jvmFlag()).isEqualTo("-Djava.io.tmpdir=" + System.getProperty("java.io.tmpdir"));
    }
}
