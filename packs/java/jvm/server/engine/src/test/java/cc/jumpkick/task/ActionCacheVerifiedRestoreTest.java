// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Hashing;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Instant;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Restore must never seed {@link FileHashMemo} with a digest the bytes on disk don't have: a
 * corrupt CAS blob is a cache MISS (fall through to a real run), and a post-restore in-place
 * rewrite — even one landing in the same millisecond tick at the same size — voids the seed.
 */
class ActionCacheVerifiedRestoreTest {

    @AfterEach
    void reset() {
        FileHashMemo.reset();
        SessionContext.reset();
    }

    @Test
    void same_size_same_millis_rewrite_voids_the_restore_seed(@TempDir Path tmp) throws Exception {
        Path cache = Files.createDirectories(tmp.resolve("cache"));
        SessionContext.install(Session.defaults().withCacheDir(cache));

        Path f = tmp.resolve("A.class");
        Files.writeString(f, "AAAA");
        // Pin a nanosecond-precise mtime, then seed the memo the way restore does.
        Instant base = Instant.now().minusSeconds(10);
        Files.setLastModifiedTime(f, FileTime.from(base.plusNanos(123_456)));
        String seeded = Hashing.sha256Hex("AAAA".getBytes(StandardCharsets.UTF_8));
        FileHashMemo.rememberContent(f, seeded);

        // Compiler-style in-place rewrite: same byte count, same millisecond tick — only the
        // nanosecond stamp differs (a real rewrite always moves the nano clock).
        Files.writeString(f, "BBBB");
        Files.setLastModifiedTime(f, FileTime.from(base.plusNanos(654_321)));

        String rehash = FileHashMemo.contentHash(f);
        assertThat(rehash).isEqualTo(Hashing.sha256Hex("BBBB".getBytes(StandardCharsets.UTF_8)));

        // A fresh engine reading the persisted store: the seeded nano stamp no longer matches.
        FileHashMemo.flush();
        FileHashMemo.reset();
        assertThat(FileHashMemo.contentHash(f)).isEqualTo(Hashing.sha256Hex("BBBB".getBytes(StandardCharsets.UTF_8)));
    }

    @Test
    void untouched_restore_seed_is_still_trusted_without_settling(@TempDir Path tmp) throws Exception {
        Path cache = Files.createDirectories(tmp.resolve("cache"));
        SessionContext.install(Session.defaults().withCacheDir(cache));

        Path f = tmp.resolve("B.class");
        Files.writeString(f, "CCCC"); // fresh mtime — inside the settle window
        String sha = Hashing.sha256Hex("CCCC".getBytes(StandardCharsets.UTF_8));
        FileHashMemo.rememberContent(f, sha);

        // Across a restart too: a seed is trusted on its nanosecond stamp, not on having settled.
        FileHashMemo.flush();
        FileHashMemo.reset();
        FileHashMemo.resetStats();
        assertThat(FileHashMemo.contentHash(f)).isEqualTo(sha);
        assertThat(FileHashMemo.contentReads())
                .as("an unmodified seed serves from the memo even before settle")
                .isZero();
    }
}
