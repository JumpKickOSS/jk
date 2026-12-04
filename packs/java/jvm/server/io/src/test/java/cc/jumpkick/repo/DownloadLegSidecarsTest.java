// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * The checksum reads of a download travel beside its body, except at a repository that has
 * mostly answered that it has not got the file (a snapshot repository asked ahead of Central):
 * there they follow the body, so a miss costs one request, not three.
 */
class DownloadLegSidecarsTest {

    @RegisterExtension
    final LoopbackHttp repo = new LoopbackHttp();

    @BeforeEach
    void clear() {
        RepoGroup.clearProcessFetchCache();
    }

    @Test
    void a_repository_that_mostly_misses_is_asked_for_checksums_only_after_a_body_arrived(@TempDir Path tmp)
            throws Exception {
        String v = MavenStub.freshVersion();
        Coordinate first = Coordinate.of("com.foo", "a", v);
        Coordinate second = Coordinate.of("com.foo", "b", v);
        Coordinate held = Coordinate.of("com.foo", "c", v);
        new MavenStub(repo).pomOnly("com.foo", "c", v, MavenStub.emptyPom("com.foo", "c", v));
        MavenRepo snapshots = new MavenRepo("snapshots", repo.base(), new Http(), new Cas(tmp.resolve("cas")));

        assertThatThrownBy(() -> snapshots.fetchPom(first)).isInstanceOf(MavenRepo.ArtifactNotFoundException.class);
        assertThatThrownBy(() -> snapshots.fetchPom(second)).isInstanceOf(MavenRepo.ArtifactNotFoundException.class);
        String secondPom = MavenStub.path("com.foo", "b", v, ".pom");
        assertThat(sidecarsOf(secondPom))
                .as("after a miss, a missing body's checksums are not asked")
                .isEmpty();
        assertThat(repo.requestsFor(secondPom)).isEqualTo(1);

        // A body it has still gets its checksum read, after the body.
        assertThat(snapshots.fetchPom(held).cachePath()).exists();
        assertThat(repo.requestsFor(MavenStub.path("com.foo", "c", v, ".pom.sha1")))
                .isEqualTo(1);
    }

    private List<String> sidecarsOf(String body) {
        return repo.requested().stream()
                .filter(p -> p.startsWith(body + ".") && !p.equals(body))
                .toList();
    }
}
