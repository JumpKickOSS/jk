// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.junit.jupiter.api.Test;

/** The guard's jk-format view of a jkd workspace's member locks ({@link Quality#memberRows}). */
class QualityLockViewTest {

    private static String row(String ga, String version) {
        return """

                [[artifact]]
                name     = "%s:jar:"
                version  = "%s"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%s"
                scopes   = ["test"]
                """.formatted(ga, version, "0".repeat(64));
    }

    private static Lockfile lock(String... rows) {
        return LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.70.0"
                resolution-algorithm = "pubgrub-v1"
                """ + String.join("", rows));
    }

    @Test
    void oneMembersRowsAreThePlainRows() {
        Lockfile only = lock(row("org.junit.jupiter:junit-jupiter", "6.1.3"));
        assertThat(Quality.memberRows(Map.of(".", only))).isEqualTo(only.artifacts());
    }

    @Test
    void membersOnTwoVersionsAreTwoClasspathsNotOne() {
        String shared = row("org.jspecify:jspecify", "1.0.0");
        Map<String, Lockfile> byMember = Map.of(
                "client", lock(shared, row("org.junit.jupiter:junit-jupiter", "6.1.3")),
                "server", lock(shared, row("org.junit.jupiter:junit-jupiter", "6.0.3")));
        List<Lockfile.Artifact> rows = Quality.memberRows(new TreeMap<>(byMember));
        assertThat(rows).hasSize(3);
        assertThat(rows.getFirst().isPartition()).isFalse(); // every member's: a plain row
        assertThat(rows.subList(1, 3))
                .extracting(Lockfile.Artifact::version, Lockfile.Artifact::members)
                .containsExactly(tuple("6.1.3", List.of("client")), tuple("6.0.3", List.of("server")));
        // As jk writes and reads a partitioned workspace lock: the partitions survive the text.
        Lockfile view = lock().withArtifacts(rows);
        assertThat(LockfileReader.parse(LockfileWriter.render(view)).artifacts())
                .extracting(Lockfile.Artifact::version, Lockfile.Artifact::members)
                .containsExactlyInAnyOrder(
                        tuple("1.0.0", List.of()),
                        tuple("6.1.3", List.of("client")),
                        tuple("6.0.3", List.of("server")));
    }
}
