// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Hashing;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;

/**
 * File content hashes, read again only when a file's size or mtime moved: a rewrite with the bytes
 * it had costs one read and leaves the hash alone. Kept until the host drops the workspace they are
 * of ({@link #forgetUnder}), and at most {@value #MOST} of them.
 */
final class ContentHashes {

    private static final Map<Path, Hashed> HASHED = new ConcurrentHashMap<>();

    /** Past this many the hashes start again: about 15 MB of them. */
    static final int MOST = 50_000;

    private ContentHashes() {}

    /** Forget the files under {@code root}. */
    static void forgetUnder(Path root) {
        HASHED.keySet().removeIf(f -> f.startsWith(root));
    }

    /** How many files are remembered. */
    static int size() {
        return HASHED.size();
    }

    /** The SHA-256 of {@code file}'s bytes, in hex. */
    static String of(Path file) throws IOException {
        return of(file, Files.readAttributes(file, BasicFileAttributes.class));
    }

    /** {@link #of(Path)} with {@code file}'s attributes already read. */
    static String of(Path file, BasicFileAttributes attrs) throws IOException {
        long size = attrs.size();
        long mtime = attrs.lastModifiedTime().to(TimeUnit.NANOSECONDS);
        Hashed known = HASHED.get(file);
        if (known != null && known.size == size && known.mtime == mtime) return known.sha;
        String sha = Hashing.sha256Hex(file);
        if (HASHED.size() >= MOST) HASHED.clear();
        HASHED.put(file, new Hashed(size, mtime, sha));
        return sha;
    }

    private record Hashed(long size, long mtime, String sha) {}
}
