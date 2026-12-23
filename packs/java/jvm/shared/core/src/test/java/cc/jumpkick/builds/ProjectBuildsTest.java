// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.ProjectIds;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ProjectBuildsTest {

    @Test
    void key_is_stable_per_checkout_path(@TempDir Path root) throws Exception {
        Path aDir = root.resolve("a");
        Path bDir = root.resolve("b");
        Files.createDirectories(aDir);
        Files.createDirectories(bDir);
        String a = ProjectBuilds.key(aDir);
        String a2 = ProjectBuilds.key(aDir);
        String b = ProjectBuilds.key(bDir);
        assertThat(a).isEqualTo(a2);
        assertThat(ProjectIds.normalize(a)).isEqualTo(a);
        assertThat(a).isNotEqualTo(b);
    }
}
