// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.testing.Symlinks;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Which directories of a store a lookup may read. */
class RepoStoreDirsTest {

    @Test
    void a_lookup_reads_the_shelf_the_reserved_origins_marked_trees_and_links_to_them(@TempDir Path tmp)
            throws Exception {
        Path store = tmp.resolve("store");
        assertThat(RepoStoreDirs.known(store)).as("a cold store").isEmpty();

        Path repos = Files.createDirectories(store.resolve("repos"));
        Path central = Files.createDirectories(repos.resolve("central"));
        Path marked = Files.createDirectories(repos.resolve("corp-1234"));
        Files.writeString(marked.resolve(ManifestPaths.REPO_ORIGIN), "https://repo.example/");
        Files.createDirectories(repos.resolve("named-by-a-project"));
        Files.writeString(repos.resolve("google"), "a file, no tree");
        Path pool = Files.createDirectories(tmp.resolve("pool/jumpkick"));
        Path linked = Symlinks.create(repos.resolve("jumpkick"), pool);

        assertThat(RepoStoreDirs.known(store)).containsExactly(central, marked, linked);
    }

    /** The layout, written out: jkd's store and the Java side's are one. What is no digest names no file. */
    @Test
    void a_blob_lies_under_its_digests_first_two_bytes(@TempDir Path store) {
        assertThat(RepoStoreDirs.blob(store, "ABcd" + "01".repeat(30)))
                .isEqualTo(store.resolve("sha256/ab/cd/" + "01".repeat(30)));
        for (String none : new String[] {"", "abc", "../../../../etc", "ab/cd/ef"}) {
            assertThatThrownBy(() -> RepoStoreDirs.blob(store, none)).isInstanceOf(IllegalArgumentException.class);
        }
    }
}
