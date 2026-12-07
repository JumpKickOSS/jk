// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Hashing;
import java.io.IOException;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.jspecify.annotations.Nullable;

/**
 * A file's stamp for a cache of what was read from it, which an edit that keeps the size and puts
 * the modification time back cannot keep (version 1.2.3 rewritten as 1.2.4, mtime restored: CI
 * runs 47727465235 and 47886130062 built the 1.2.3 jar again).
 *
 * <p>Where Java reads a change time (the {@code unix} view: Linux, macOS), the stamp is the size,
 * modification time, change time and identity (device and inode), as jkd's own stamps are: the
 * change time cannot be set from user space and moves on every write, and the identity moves when a
 * file is replaced by a rename. Such a stamp vouches for nothing within {@link #RACY_MILLIS} of the
 * file's last change (git's racy-clean rule: a write in the stamp's own tick keeps every field).
 * On Windows Java reads no change time and no file index ({@code fileKey()} is null), so the stamp
 * is the content's SHA-256, which is never racy.
 */
record FileStamp(String text, boolean racy) {

    /**
     * How long after a file's last change its stat cannot vouch for its content: a write in the
     * same timestamp tick leaves every field as it was. Two seconds covers the coarsest file systems
     * (FAT's 2 s, HFS+'s 1 s), as jkd's default does.
     */
    static final long RACY_MILLIS = 2_000;

    /** Whether this platform's files have change times Java reads ({@code unix:ctime}). */
    static final boolean CHANGE_TIMES =
            FileSystems.getDefault().supportedFileAttributeViews().contains("unix");

    /** {@code file}'s stamp at {@code now} (epoch milliseconds). */
    static FileStamp of(Path file, long now) throws IOException {
        return of(file, now, CHANGE_TIMES);
    }

    /** {@code file}'s stamp at {@code now}: by its stat with change times, else by its content. */
    static FileStamp of(Path file, long now, boolean changeTimes) throws IOException {
        if (!changeTimes) return new FileStamp(CONTENT + Hashing.sha256Hex(file), false);
        Map<String, Object> a = Files.readAttributes(file, "unix:size,lastModifiedTime,ctime,dev,ino");
        FileTime mtime = (FileTime) a.get("lastModifiedTime");
        FileTime ctime = (FileTime) a.get("ctime");
        String text = a.get("size") + " " + mtime.to(TimeUnit.NANOSECONDS) + " " + ctime.to(TimeUnit.NANOSECONDS) + " "
                + a.get("dev") + ":" + a.get("ino");
        return new FileStamp(text, racy(Math.max(mtime.toMillis(), ctime.toMillis()), now));
    }

    /** The content's SHA-256 (hex) when this is a content stamp, else null: a cache of a digest needs no other. */
    @Nullable
    String sha256() {
        return text.startsWith(CONTENT) ? text.substring(CONTENT.length()) : null;
    }

    private static final String CONTENT = "sha256:";

    /** Whether a file last changed at {@code changed} is too close to {@code now} for its stat to vouch for it. */
    static boolean racy(long changed, long now) {
        return now - changed <= RACY_MILLIS;
    }
}
