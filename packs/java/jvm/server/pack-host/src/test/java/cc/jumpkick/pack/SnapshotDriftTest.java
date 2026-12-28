// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A snapshot installed again since the lock is said, by its coordinate, and watched by jkd's plan cache. */
class SnapshotDriftTest {

    @TempDir
    Path m2;

    private final Map<String, Object> reads = J.obj("files", List.of("/settings.xml"));

    private Path install(String version, String bytes) throws Exception {
        Path dir = Files.createDirectories(m2.resolve("com/acme/lib").resolve(version));
        return Files.writeString(dir.resolve("lib-" + version + ".jar"), bytes);
    }

    private static Lockfile lock(String version, String bytes) throws Exception {
        return LockRows.lock(
                LockRows.jar("com.acme:lib", version, Hashing.sha256Hex(bytes.getBytes("UTF-8")), Scope.MAIN));
    }

    @Test
    void anotherInstallUnderALockedSnapshotIsSaid() throws Exception {
        Path jar = install("0.3.0-SNAPSHOT", "one");
        Lockfile lock = lock("0.3.0-SNAPSHOT", "one");
        assertThat(SnapshotDrift.of(m2, List.of(lock), reads)).isNull();

        Files.writeString(jar, "another");

        assertThat(SnapshotDrift.of(m2, List.of(lock, lock), reads))
                .containsEntry("severity", "warning")
                .extractingByKey("message")
                .asString()
                .contains("com.acme:lib:0.3.0-SNAPSHOT was installed", "`jk lock`");
        assertThat(J.strs(reads, "files")).contains("/settings.xml", jar.toString());
        assertThat(J.map(reads, "digests"))
                .containsEntry(jar.toString(), "sha256:" + Hashing.sha256Hex("another".getBytes("UTF-8")));
    }

    @Test
    void aSnapshotNotInstalledIsWatchedAndSaysNothing() throws Exception {
        assertThat(SnapshotDrift.of(m2, List.of(lock("0.3.0-SNAPSHOT", "one")), reads))
                .isNull();

        assertThat(J.strs(reads, "files"))
                .contains(m2.resolve("com/acme/lib/0.3.0-SNAPSHOT/lib-0.3.0-SNAPSHOT.jar")
                        .toString());
    }

    /** Neither a release nor one named build of a snapshot moves: neither is read. */
    @Test
    void whatNeverMovesIsNotRead() throws Exception {
        for (String version : List.of("0.3.0", "0.3.0-20260506.070809-1")) {
            install(version, "another");
            assertThat(SnapshotDrift.of(m2, List.of(lock(version, "one")), reads))
                    .isNull();
        }
        assertThat(J.strs(reads, "files")).containsExactly("/settings.xml");
    }
}
