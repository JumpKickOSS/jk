// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Settled;
import cc.jumpkick.host.StatIdentity;
import cc.jumpkick.repo.LruMemo;
import java.io.IOException;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.concurrent.atomic.AtomicLong;

/**
 * Content fingerprints for source and input files, remembered for the life of this JVM on the path
 * and its {@link StatIdentity}: size, mtime, change time and file id, so a tool that restores a
 * file's size and mtime over different bytes ({@code cp -p}, {@code rsync -a}, {@code touch -r}) is
 * still a miss. A hit costs the caller's own stat and one map read.
 *
 * <p>A digest is recorded only once the file is {@link Settled}, so a same-size rewrite inside one
 * timestamp tick of a coarse file system cannot reuse a stale one, and only when the file's identity
 * after the read is still the one the caller hashed against, so bytes that changed under the read
 * are never filed under the old stat. Nothing is written to disk: jkd keeps the plans and the
 * results the digests went into, and a new JVM hashes the few files it is asked about again.
 */
public final class FileHashMemo {

    /** Files remembered, the least recently used dropped first: around 450 B each with deep paths. */
    static final int MAX_ENTRIES = 32_768;

    private record Entry(StatIdentity identity, String sha256) {}

    private static final LruMemo<Path, Entry> MEMO = new LruMemo<>(MAX_ENTRIES, e -> 1);

    private static final AtomicLong CONTENT_READS = new AtomicLong();

    private FileHashMemo() {}

    /**
     * SHA-256 hex of {@code file}'s contents, from the memo when the file's stat identity still
     * matches what was recorded. Streams the file on a miss. IOException propagates (caller decides).
     * A file under a {@link ProjectedFiles} root is the bytes the build lays there.
     */
    public static String contentHash(Path file) throws IOException {
        Path abs = file.toAbsolutePath().normalize();
        String projected = ProjectedFiles.contentHash(abs);
        if (projected != null) return projected;
        return contentHash(abs, StatIdentity.of(abs));
    }

    /**
     * As {@link #contentHash(Path)}, for a caller that already holds {@code file}'s attributes —
     * a tree walk hands them over, and re-reading them is the single most repeated syscall in a
     * build. {@code file} must already be absolute and normalized.
     */
    public static String contentHash(Path file, BasicFileAttributes attrs) throws IOException {
        return contentHash(file, StatIdentity.of(file, attrs));
    }

    /** As {@link #contentHash(Path, BasicFileAttributes)} for a caller holding the identity itself. */
    static String contentHash(Path file, StatIdentity identity) throws IOException {
        boolean settled = Settled.is(identity);
        Entry hit = settled ? MEMO.get(file) : null;
        if (hit != null && hit.identity().equals(identity)) return hit.sha256();
        CONTENT_READS.incrementAndGet();
        String sha256 = Hashing.sha256Hex(file);
        if (settled && identity.equals(StatIdentity.of(file))) MEMO.put(file, new Entry(identity, sha256));
        return sha256;
    }

    /** Test seam: forget every file. */
    static void reset() {
        MEMO.clear();
    }

    /** Test seam: lookups that had to stream the file's bytes. */
    static long contentReads() {
        return CONTENT_READS.get();
    }

    /** Test seam. */
    static void resetStats() {
        CONTENT_READS.set(0);
    }
}
