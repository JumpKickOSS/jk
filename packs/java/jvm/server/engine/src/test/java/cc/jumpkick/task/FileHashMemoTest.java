// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Settled;
import cc.jumpkick.host.StatIdentity;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class FileHashMemoTest {

    /** Long enough after its writes that every file this test wrote reads as {@link Settled}. */
    private static final Duration SETTLED = Duration.ofSeconds(5);

    @AfterEach
    void realClock() {
        Settled.aheadForTests(null);
    }

    /** Runs {@code body} on a memo that starts cold. */
    private static void cold(Runnable body) {
        FileHashMemo.reset();
        FileHashMemo.resetStats();
        body.run();
    }

    /** Push {@code f}'s mtime a minute into the past, out of the settle window. */
    private static void settle(Path f) throws Exception {
        Files.setLastModifiedTime(f, FileTime.fromMillis(System.currentTimeMillis() - 60_000));
    }

    @Test
    void a_settled_file_is_hashed_once(@TempDir Path dir) throws Exception {
        Settled.aheadForTests(SETTLED);
        Path f = Files.writeString(dir.resolve("Src.java"), "class Src {}");
        settle(f);
        cold(() -> {
            try {
                String a = FileHashMemo.contentHash(f);
                String b = FileHashMemo.contentHash(f);
                assertThat(a).isEqualTo(b);
                assertThat(FileHashMemo.contentReads())
                        .as("second call must not re-read the bytes")
                        .isEqualTo(1);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
    }

    /**
     * {@code touch -r}, {@code cp -p}, {@code rsync -a}: different bytes behind the size and mtime
     * the memo recorded. The change time moves, so the memo reads the file again.
     */
    @Test
    void a_same_size_rewrite_that_restores_the_mtime_is_read_again(@TempDir Path dir) throws Exception {
        Path f = Files.writeString(dir.resolve("Greet.java"), "hello");
        settle(f);
        FileTime mtime = Files.getLastModifiedTime(f);
        cold(() -> {
            try {
                String before = FileHashMemo.contentHash(f);
                Thread.sleep(20);
                Files.writeString(f, "HELLO");
                Files.setLastModifiedTime(f, mtime);

                assertThat(FileHashMemo.contentHash(f))
                        .isEqualTo(Hashing.sha256Hex(f))
                        .isNotEqualTo(before);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
    }

    /**
     * A caller hashing against an identity it read before the file changed gets the bytes there now,
     * but those bytes are never filed under the stale identity: a later caller holding that identity
     * would be handed them for a file it never saw.
     */
    @Test
    void a_hash_is_not_recorded_under_an_identity_the_file_no_longer_has(@TempDir Path dir) throws Exception {
        Path f = Files.writeString(dir.resolve("Src.java"), "class Src {}");
        settle(f);
        StatIdentity stale = StatIdentity.of(f);
        Thread.sleep(20);
        Files.writeString(f, "class Src { int edited; }");
        settle(f);
        cold(() -> {
            try {
                FileHashMemo.contentHash(f, stale);
                FileHashMemo.contentHash(f, stale);
                assertThat(FileHashMemo.contentReads())
                        .as("nothing was recorded under the stale identity")
                        .isEqualTo(2);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
    }

    /**
     * A hit costs the caller's stat and nothing else. Proven by taking the file away: anything that
     * reached for the filesystem would fail instead of answering.
     */
    @Test
    void a_hit_touches_no_filesystem_beyond_the_caller_stat(@TempDir Path dir) throws Exception {
        Settled.aheadForTests(SETTLED);
        Path f = Files.writeString(dir.resolve("Src.java"), "class Src {}");
        settle(f);
        BasicFileAttributes attrs = Files.readAttributes(f, BasicFileAttributes.class);
        // Windows' stat carries no file key: the identity reads the file id through a handle.
        assumeTrue(attrs.fileKey() != null, "the walk's stat carries the file key");
        cold(() -> {
            try {
                String hex = FileHashMemo.contentHash(f, attrs);
                Files.delete(f);
                assertThat(FileHashMemo.contentHash(f, attrs)).isEqualTo(hex);
                assertThat(FileHashMemo.contentReads()).isEqualTo(1);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
    }

    @Test
    void a_stat_change_invalidates_the_entry(@TempDir Path dir) throws Exception {
        Path f = Files.writeString(dir.resolve("Src.java"), "class Src {}");
        settle(f);
        cold(() -> {
            try {
                String first = FileHashMemo.contentHash(f);
                Files.writeString(f, "class Src { int longer; }"); // new size and mtime
                settle(f);
                assertThat(FileHashMemo.contentHash(f)).isNotEqualTo(first);
                assertThat(FileHashMemo.contentReads()).isEqualTo(2);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
    }

    @Test
    void a_freshly_written_file_is_never_memoized(@TempDir Path dir) throws Exception {
        // Filesystem mtimes are truncated: a file modified "just now" could change again within
        // the same tick without the stat noticing. Inside the settle window the memo stands aside.
        Path f = Files.writeString(dir.resolve("Same.java"), "AAAAAA");
        cold(() -> {
            try {
                String first = FileHashMemo.contentHash(f);
                Files.writeString(f, "BBBBBB"); // same length
                assertThat(FileHashMemo.contentHash(f))
                        .as("a same-size rewrite inside the settle window must re-hash")
                        .isNotEqualTo(first);
                assertThat(FileHashMemo.contentReads()).isEqualTo(2);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
    }
}
