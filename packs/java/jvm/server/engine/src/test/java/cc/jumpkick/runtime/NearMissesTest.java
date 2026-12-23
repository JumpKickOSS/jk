// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.repo.CachedModules;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;

/** A mistyped coordinate names the module the store or catalog knows under a near group. */
class NearMissesTest {

    @Test
    void a_group_that_differs_in_punctuation_or_a_character_is_a_near_miss() {
        List<String> known = List.of(
                "com.ninja-squad:springmockk",
                "io.mockk:mockk",
                "org.other:springmockk",
                "com.ninjasquad:springmockk-core",
                "com.ninjasquad:spring-mockk");
        assertThat(NearMisses.among("com.ninjasquad", "springmockk", known))
                .containsExactly("com.ninja-squad:springmockk", "com.ninjasquad:spring-mockk");
        assertThat(NearMisses.among("io.mock", "mockk", known)).containsExactly("io.mockk:mockk");
        assertThat(NearMisses.among("io.mockk", "mockk", known))
                .as("the coordinate itself is not its own near miss")
                .isEmpty();
    }

    @Test
    void the_local_store_is_searched_by_artifact(@TempDir Path store) throws Exception {
        Files.createDirectories(store.resolve("repos/central/com/ninja-squad/springmockk/4.0.2"));
        Files.writeString(
                store.resolve("repos/central/com/ninja-squad/springmockk/4.0.2/springmockk-4.0.2.pom"), "<project/>");
        assertThat(NearMisses.of("com.ninjasquad", "springmockk", store, LibraryCatalog.of(Map.of())))
                .containsExactly("com.ninja-squad:springmockk");
    }

    /**
     * The property is a count of directory listings, not a time. Building the store is a couple of
     * thousand file system calls, which a loaded machine has stretched past the fast tier's limit,
     * so the method carries a limit of its own that only a hang reaches.
     */
    @Test
    @Timeout(value = 2, unit = TimeUnit.MINUTES)
    void a_large_store_is_answered_from_a_few_directory_listings(@TempDir Path store) throws Exception {
        Path central = store.resolve("repos/central");
        // About 1,600 directories: the full walk must list over a hundred times what the lookup
        // lists (twelve at most). The filler's version directories are left empty: the walk of
        // every module lists them all the same, and a file in each only made the fixture slower.
        // 250 groups (8,000 directories, 10,000 files) took 10 s on a Windows host with Defender
        // on, over the fast tier's 5 s budget, and proved nothing more.
        for (int g = 0; g < 50; g++) {
            for (int a = 0; a < 10; a++) {
                for (int v = 0; v < 2; v++) {
                    Files.createDirectories(central.resolve("org/g" + g + "/sub/a" + a + "/1." + v));
                }
            }
        }
        module(central, "com.ninja-squad", "springmockk", "springmockk-4.0.2.pom");

        Listings pruned = new Listings(NearMisses.near("com.ninjasquad", "springmockk"), false);
        List<String> near = CachedModules.moduleKeys(store, pruned);
        Listings everything = new Listings(NearMisses.near("com.ninjasquad", "springmockk"), true);
        CachedModules.moduleKeys(store, everything);

        assertThat(near).containsExactly("com.ninja-squad:springmockk");
        assertThat(NearMisses.of("com.ninjasquad", "springmockk", store, LibraryCatalog.of(Map.of())))
                .isEqualTo(near);
        assertThat(pruned.opened).as("directories the lookup lists").isLessThanOrEqualTo(12);
        assertThat(everything.opened)
                .as("directories a walk of every module lists")
                .isGreaterThan(100 * pruned.opened);
    }

    /** Counts the directories one walk lists; {@code everything} admits every directory, as a full listing does. */
    private static final class Listings implements CachedModules.ModuleFilter {
        private final CachedModules.ModuleFilter filter;
        private final boolean everything;
        int opened;

        Listings(CachedModules.ModuleFilter filter, boolean everything) {
            this.filter = filter;
            this.everything = everything;
        }

        @Override
        public boolean mayHold(String groupPrefix) {
            return everything || filter.mayHold(groupPrefix);
        }

        @Override
        public boolean wants(String group, String artifact) {
            return everything || filter.wants(group, artifact);
        }

        @Override
        public void listing(Path dir) {
            opened++;
        }
    }

    private static void module(Path tree, String group, String artifact, String file) throws IOException {
        Path dir = Files.createDirectories(
                tree.resolve(group.replace('.', '/')).resolve(artifact).resolve("1.0"));
        Files.writeString(dir.resolve(file), "");
    }
}
