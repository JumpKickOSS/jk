// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.JkDirs;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A path under one of jk's roots is named by the root's word, so what a suite read is named the same
 * on every machine and is found again on this one.
 */
class PortablePathRootsTest {

    @Test
    void a_path_is_named_by_the_deepest_root_that_holds_it() {
        Path jar = JkDirs.store().resolve("repos/central/org/acme/lib/1.0/lib-1.0.jar");
        Path blob = JkDirs.cache().resolve("sha256/ab/cd/" + "e".repeat(60));
        Path unpacked = JkDirs.state().resolve("tmp/unpacked/4d25/lib/nio-fs.jar");
        Path jdk = JkDirs.jdks().resolve("temurin-25/release");

        assertThat(underJkRoot(jar)).isEqualTo("store:repos/central/org/acme/lib/1.0/lib-1.0.jar");
        assertThat(underJkRoot(blob)).isEqualTo("cache:sha256/ab/cd/" + "e".repeat(60));
        assertThat(underJkRoot(unpacked)).isEqualTo("state:tmp/unpacked/4d25/lib/nio-fs.jar");
        assertThat(underJkRoot(jdk)).isEqualTo("jdks:temurin-25/release");
        for (Path p : List.of(jar, blob, unpacked, jdk)) {
            assertThat(PortablePath.fromJkRoot(underJkRoot(p)))
                    .isEqualTo(p.toAbsolutePath().normalize());
        }
    }

    @Test
    void a_file_of_the_maven_local_repository_is_named_under_it(@TempDir Path tmp) {
        String was = System.getProperty("jk.m2.local");
        System.setProperty("jk.m2.local", tmp.resolve("m2").toString());
        try {
            Path pom = tmp.resolve("m2/org/acme/lib/1.0/lib-1.0.pom");

            assertThat(underJkRoot(pom)).isEqualTo("m2:org/acme/lib/1.0/lib-1.0.pom");
            assertThat(PortablePath.fromJkRoot("m2:org/acme/lib/1.0/lib-1.0.pom"))
                    .isEqualTo(pom.toAbsolutePath().normalize());
        } finally {
            if (was == null) System.clearProperty("jk.m2.local");
            else System.setProperty("jk.m2.local", was);
        }
    }

    @Test
    void a_path_under_no_root_stays_absolute(@TempDir Path tmp) {
        Path elsewhere = tmp.resolve("libs/odd.jar");

        assertThat(underJkRoot(elsewhere))
                .isEqualTo(elsewhere.toAbsolutePath().normalize().toString().replace('\\', '/'));
        assertThat(PortablePath.fromJkRoot(elsewhere.toString())).isEqualTo(elsewhere);
    }

    private static String underJkRoot(Path p) {
        return PortablePath.underJkRoot(p.toAbsolutePath().normalize());
    }
}
