// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.MavenRepo;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A lock row this machine's installs served ({@code source = "local-install"}) is read where an
 * install keeps it, never fetched: either install that holds the pinned bytes answers, and a
 * machine whose installs do not hold them fails the sync naming the row and the way out.
 */
class CacheSyncLocalInstallTest {

    /** A Maven local repository of each test's own. */
    @BeforeEach
    void isolateM2(@TempDir Path m2) {
        System.setProperty(M2Dirs.LOCAL_PROPERTY, m2.toString());
    }

    @Test
    void the_refusal_names_the_installs_asked_and_both_ways_out(@TempDir Path dir) {
        Cas cas = new Cas(dir.resolve("store"));
        List<MavenRepo> installs = List.of(
                new MavenRepo(RepositorySpec.LOCAL_INSTALL, dir.resolve("m2").toUri(), new Http(), cas),
                new MavenRepo(RepositorySpec.LOCAL_INSTALL, dir.resolve("shelf").toUri(), new Http(), cas));

        String note = LocalInstallNotes.snapshot(
                "0.1.0-SNAPSHOT", "zz.local:liba", List.of(), List.of("central (releases only)"), installs);

        assertThat(note)
                .startsWith("0.1.0-SNAPSHOT is a snapshot, not installed on this machine (")
                .contains(dir.resolve("m2").toString())
                .contains("no repository for zz.local:liba serves snapshots: central (releases only)")
                .contains("run jk install in its project on this machine, or add a repository that serves it")
                .endsWith(LocalInstallNotes.SEE);
        assertThat(LocalInstallNotes.snapshot(
                        "0.1.0-SNAPSHOT", "zz.local:liba", List.of(), List.of("corp (releases only)"), List.of()))
                .as("a group a repository claims never reached the installs, and the note says nothing of them")
                .isEqualTo("0.1.0-SNAPSHOT is a snapshot and no repository for zz.local:liba serves snapshots:"
                        + " corp (releases only); add one to [java.repositories]");
    }
}
