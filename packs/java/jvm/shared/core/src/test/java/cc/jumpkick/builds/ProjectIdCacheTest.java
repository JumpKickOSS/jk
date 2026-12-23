// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ProjectIdCacheTest {

    @TempDir
    Path stateDir;

    @BeforeEach
    void sandboxState() {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        ProjectIdCache.clear();
    }

    @AfterEach
    void restoreState() {
        ProjectIdCache.clear();
    }

    @Test
    void a_memoized_id_is_answered_from_the_memo_until_refreshed(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"demo\"\n");
        String first = ProjectIdCache.idOf(dir.toString());
        // An id written behind the memo's back is invisible until a refresh.
        Files.writeString(dir.resolve("jk.toml"), "name = \"demo\"\nid = \"0123456789abcdef0123456789abcdef\"\n");
        assertThat(ProjectIdCache.idOf(dir.toString())).isEqualTo(first);
        assertThat(ProjectIdCache.refresh(dir.toString())).isEqualTo("0123456789abcdef0123456789abcdef");
        assertThat(ProjectIdCache.idOf(dir.toString())).isEqualTo("0123456789abcdef0123456789abcdef");
    }
}
