// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileSystemException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.attribute.PosixFilePermission;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Minimal tar/tar.gz reader for JDK installs: regular files, hard/symlinks, directories, GNU long
 * name/link, and PAX path/linkpath. Other entry types are skipped.
 */
public final class MinimalTar {

    private MinimalTar() {}

    /** What an entry is. A hard link that carries data (some writers do) arrives as a {@link #FILE}. */
    public enum Kind {
        FILE,
        DIRECTORY,
        SYMLINK,
        HARD_LINK
    }

    @FunctionalInterface
    public interface EntryHandler {
        /**
         * Called for each entry.
         *
         * @param name entry path (may contain subdirs)
         * @param linkName the symlink target, or the archive-root-relative path of the entry a hard
         *     link names; empty for the other kinds
         * @param mode POSIX permission bits (e.g. {@code 0755})
         * @param kind what the entry is
         * @param data stream positioned at entry data ({@code size} bytes available); {@code null}
         *     unless {@code kind} is {@link Kind#FILE}
         * @param size uncompressed byte count of the entry data
         */
        void handle(String name, String linkName, int mode, Kind kind, @Nullable InputStream data, long size)
                throws IOException;
    }

    /** Stream through a raw (uncompressed) TAR archive, invoking {@code handler} for each entry. */
    public static void stream(InputStream tar, EntryHandler handler) throws IOException {
        byte[] header = new byte[512];
        String pendingName = null; // GNU 'L' or PAX 'path'
        String pendingLink = null; // GNU 'K' or PAX 'linkpath'

        while (true) {
            if (readFully(tar, header, 0, 512) < 512) throw new IOException("tar archive is cut short");

            // Two consecutive all-zero blocks = end of archive.
            if (isZeroBlock(header)) {
                readFully(tar, header, 0, 512); // consume second zero block
                break;
            }

            requireChecksum(header);
            String name = nullTermStr(header, 0, 100);
            int mode = octalInt(header, 100, 8);
            long size = entrySize(header, 124, 12);
            char typeFlag = (char) (header[156] & 0xFF);
            String linkName = nullTermStr(header, 157, 100);

            // USTAR/POSIX prefix (bytes 345-499) extends the name.
            String prefix = nullTermStr(header, 345, 155);
            if (!prefix.isEmpty()) name = prefix + "/" + name;

            // The long name and link of the records before it are the next real entry's, past any
            // record between them ('K' then 'L').
            if (typeFlag != 'L' && typeFlag != 'K' && typeFlag != 'x' && typeFlag != 'g') {
                if (pendingName != null) name = pendingName;
                if (pendingLink != null) linkName = pendingLink;
                pendingName = null;
                pendingLink = null;
            }

            long dataBlocks = (size + 511) / 512;

            switch (typeFlag) {
                case 'L' -> {
                    // GNU long-name: data block contains the real file name.
                    pendingName = withoutTrailingNuls(readString(tar, size));
                    skipPadding(tar, dataBlocks, size);
                }
                case 'K' -> {
                    // GNU long-link: data block contains the real link name.
                    pendingLink = withoutTrailingNuls(readString(tar, size));
                    skipPadding(tar, dataBlocks, size);
                }
                case 'x' -> {
                    Map<String, String> pax = paxRecords(readBytes(tar, size));
                    pendingName = pax.getOrDefault("path", pendingName);
                    pendingLink = pax.getOrDefault("linkpath", pendingLink);
                    skipPadding(tar, dataBlocks, size);
                }
                case '5' -> {
                    handler.handle(name, linkName, mode, Kind.DIRECTORY, null, 0);
                    // Directories typically have zero data blocks.
                    skipBlocks(tar, dataBlocks);
                }
                case '2' -> {
                    handler.handle(name, linkName, mode, Kind.SYMLINK, null, 0);
                    skipBlocks(tar, dataBlocks);
                }
                case '0', '\0', '1' -> {
                    if (typeFlag == '1' && size == 0) {
                        handler.handle(name, linkName, mode, Kind.HARD_LINK, null, 0);
                        continue;
                    }
                    // Regular file (or a hard link stored with its bytes) — stream the data to the handler.
                    LimitedInputStream limited = new LimitedInputStream(tar, size);
                    handler.handle(name, linkName, mode, Kind.FILE, limited, size);
                    // Drain any unread bytes + padding.
                    limited.skipRemaining();
                    skipPadding(tar, dataBlocks, size);
                }
                default -> {
                    // Another type, or a global PAX header (no one entry's name is in it): skip.
                    skipBlocks(tar, dataBlocks);
                }
            }
        }
    }

    // ---- helpers ----------------------------------------------------------

    /**
     * Create the symlink {@code out -> linkName}, refusing targets that leave {@code destDir}.
     *
     * <p>An archive is untrusted input, and the usual entry-name check is purely lexical — it does
     * not stop an entry named {@code lib} that is a symlink to {@code /etc}, followed by an entry
     * named {@code lib/passwd} whose write then lands outside the destination. Nor does it stop a
     * chain of in-tree links: {@code d/l -> ..} resolves inside, but a second link created
     * <em>through</em> it, {@code d/l/l2 -> ..}, physically lands at {@code <dest>/l2} and points
     * one level above the destination. The target is therefore resolved against the parent's
     * <em>real</em> path, following whatever links the archive has already planted, and the link
     * itself is created at that real location. Real JDK/tool archives only ever link within the
     * extracted tree ({@code jre/lib -> ../lib}), so every legitimate archive keeps working.
     */
    public static void createSymlinkInside(Path destDir, Path out, String linkName) throws IOException {
        if (linkName == null || linkName.isBlank()) {
            throw new IOException("tar symlink entry has no target: " + out.getFileName());
        }
        Path target = Path.of(linkName);
        if (target.isAbsolute()) {
            throw new IOException("tar symlink target is absolute: " + linkName);
        }
        Path parent = out.getParent() == null ? destDir : out.getParent();
        Path realParent = createDirectoryInside(destDir, parent);
        Path resolved = resolveFollowingLinks(realParent, target, linkName);
        if (!resolved.startsWith(destDir.toRealPath())) {
            throw new IOException("tar symlink escapes destination: " + out.getFileName() + " -> " + linkName);
        }
        Path link = realParent.resolve(out.getFileName());
        Files.deleteIfExists(link);
        Files.createSymbolicLink(link, target);
    }

    /**
     * Create the hard link {@code out} to the entry {@code linkName} names, refusing a target that
     * leaves {@code destDir}. A tar hard link names an earlier entry by its archive-root-relative
     * path, so the target is judged by where it really lies under {@code destDir}, through any link
     * the archive planted before it, and must be a regular file already extracted. A filesystem
     * that cannot link copies the target's bytes instead.
     */
    public static void createHardLinkInside(Path destDir, Path out, String linkName) throws IOException {
        if (linkName == null || linkName.isBlank()) {
            throw new IOException("tar hard link entry has no target: " + out.getFileName());
        }
        Path target = Path.of(linkName);
        if (target.isAbsolute()) {
            throw new IOException("tar hard link target is absolute: " + linkName);
        }
        Path named = destDir.resolve(target).normalize();
        if (!named.startsWith(destDir)) {
            throw new IOException("tar hard link escapes destination: " + out.getFileName() + " -> " + linkName);
        }
        Path existing;
        try {
            existing = named.toRealPath();
        } catch (IOException missing) {
            throw new IOException("tar hard link names an entry the archive has not written: " + linkName, missing);
        }
        if (!existing.startsWith(destDir.toRealPath()) || !Files.isRegularFile(existing)) {
            throw new IOException("tar hard link escapes destination: " + out.getFileName() + " -> " + linkName);
        }
        Path parent = out.getParent() == null ? destDir : out.getParent();
        Path link = createDirectoryInside(destDir, parent).resolve(out.getFileName());
        Files.deleteIfExists(link);
        try {
            Files.createLink(link, existing);
        } catch (UnsupportedOperationException | FileSystemException unsupported) {
            Files.copy(existing, link, StandardCopyOption.COPY_ATTRIBUTES);
        }
    }

    /**
     * Fail when any symlink under {@code root} resolves outside it, naming the link and its target.
     *
     * <p>Extraction judges each link against the directory it unpacks into. An installer then
     * lifts the archive's single top-level directory out of that staging directory to become the
     * installed root, and a link that reached up out of the top-level directory — {@code
     * jdk/bin/x -> ../../other}, which resolved to a sibling of {@code jdk/} inside staging — now
     * points outside the installed tree, where whatever later runs from the JDK follows it. So the
     * lifted root is judged again as a whole before it is moved into place. So is a root that was not
     * lifted: a later entry can replace a link an earlier link was judged through. Links that stay
     * inside the top-level directory ({@code jre/lib -> ../lib}) resolve the same either way.
     */
    public static void requireSymlinksInside(Path root) throws IOException {
        Path rootReal = root.toRealPath();
        // Links arrive as leaves with their own attributes; the walk never follows them.
        PathUtil.forEachEntry(root, dir -> false, (link, attrs) -> {
            if (!attrs.isSymbolicLink()) return true;
            Path target = Files.readSymbolicLink(link);
            Path parent = link.getParent() == null ? root : link.getParent();
            Path resolved = target.isAbsolute()
                    ? target
                    : resolveFollowingLinks(parent.toRealPath(), target, target.toString());
            if (!resolved.startsWith(rootReal)) {
                throw new IOException("tar symlink escapes the installed tree "
                        + root.getFileName()
                        + ": "
                        + root.relativize(link)
                        + " -> "
                        + target);
            }
            return true;
        });
    }

    /**
     * Where {@code target}, read relative to {@code start} (a real path), lands: {@code ..} steps
     * up the real path and any existing link met on the way is followed, so a target that routes
     * through a link the archive planted earlier is judged by where it actually goes. Components
     * that do not exist yet stay lexical.
     */
    private static Path resolveFollowingLinks(Path start, Path target, String linkName) throws IOException {
        Path current = start;
        for (Path component : target) {
            String c = component.toString();
            if (c.isEmpty() || c.equals(".")) continue;
            if (c.equals("..")) {
                Path up = current.getParent();
                current = up == null ? current : up;
                continue;
            }
            current = current.resolve(c);
            if (Files.isSymbolicLink(current)) {
                try {
                    current = current.toRealPath();
                } catch (IOException dangling) {
                    throw new IOException("tar symlink target crosses a dangling link: " + linkName, dangling);
                }
            }
        }
        return current;
    }

    /**
     * Create {@code dir} and any missing parents, refusing when the path resolves — lexically
     * through {@code ..}, or through links the archive planted earlier — outside {@code destDir}.
     * Returns {@code dir}'s real path. Every archive format the installers unpack judges its
     * directory entries here: zip entries carry no links of their own, but they land in the same
     * tree a tar may have planted one in, and one judge for one destination is what keeps the
     * two extractors from disagreeing.
     *
     * <p>{@code dir} is normalized and judged lexically first, then on the nearest ancestor that
     * already exists, <em>before</em> anything is created: {@code missing/../../x} has no existing
     * ancestor past the destination, yet creating it makes {@code missing} and then {@code x} beside
     * the destination; and creating first and comparing real paths afterwards leaves the escaped
     * directory in place, with every entry beneath it written outside the tree.
     */
    public static Path createDirectoryInside(Path destDir, Path dir) throws IOException {
        Path normalized = dir.normalize();
        if (!normalized.startsWith(destDir.normalize())) {
            throw new IOException("archive entry climbs outside the destination: " + describe(destDir, dir));
        }
        Path destReal = destDir.toRealPath();
        Path existing = normalized;
        while (!Files.exists(existing, LinkOption.NOFOLLOW_LINKS)) {
            Path up = existing.getParent();
            if (up == null) throw new IOException("archive entry has no existing ancestor: " + normalized);
            existing = up;
        }
        Path existingReal;
        try {
            existingReal = existing.toRealPath();
        } catch (IOException dangling) {
            throw new IOException(
                    "archive entry resolves through a dangling link: " + describe(destDir, normalized), dangling);
        }
        if (!existingReal.startsWith(destReal)) {
            throw new IOException("archive entry resolves outside the destination: " + describe(destDir, normalized));
        }
        if (!Files.isDirectory(existingReal)) {
            throw new IOException("archive entry resolves through a file: " + describe(destDir, normalized));
        }
        Files.createDirectories(normalized);
        Path real = normalized.toRealPath();
        if (!real.startsWith(destReal)) {
            throw new IOException("archive entry resolves outside the destination: " + describe(destDir, normalized));
        }
        return real;
    }

    /**
     * Where the archive entry {@code name} lands under {@code destDir}, normalized, refused when it
     * climbs out lexically. Links on the way are judged when the entry is written.
     */
    public static Path entryPath(Path destDir, String name) throws IOException {
        Path out = destDir.resolve(name).normalize();
        if (!out.startsWith(destDir.normalize())) {
            throw new IOException("archive entry climbs outside the destination: " + name);
        }
        return out;
    }

    private static String describe(Path destDir, Path path) {
        return path.startsWith(destDir) ? destDir.relativize(path).toString() : path.toString();
    }

    /**
     * Fail when {@code out}'s parent directories resolve (through symlinks) outside {@code
     * destDir} — the second half of the tar-symlink escape: a link entry planted earlier in the
     * same archive must not become a write path out of the tree. Creates the parent when the
     * check passes.
     */
    public static void requireParentInside(Path destDir, Path out) throws IOException {
        Path parent = out.getParent();
        if (parent == null) return;
        createDirectoryInside(destDir, parent);
    }

    public static void applyMode(Path file, int mode) {
        try {
            Set<PosixFilePermission> perms = EnumSet.noneOf(PosixFilePermission.class);
            if ((mode & 0400) != 0) perms.add(PosixFilePermission.OWNER_READ);
            if ((mode & 0200) != 0) perms.add(PosixFilePermission.OWNER_WRITE);
            if ((mode & 0100) != 0) perms.add(PosixFilePermission.OWNER_EXECUTE);
            if ((mode & 0040) != 0) perms.add(PosixFilePermission.GROUP_READ);
            if ((mode & 0020) != 0) perms.add(PosixFilePermission.GROUP_WRITE);
            if ((mode & 0010) != 0) perms.add(PosixFilePermission.GROUP_EXECUTE);
            if ((mode & 0004) != 0) perms.add(PosixFilePermission.OTHERS_READ);
            if ((mode & 0002) != 0) perms.add(PosixFilePermission.OTHERS_WRITE);
            if ((mode & 0001) != 0) perms.add(PosixFilePermission.OTHERS_EXECUTE);
            if (!perms.isEmpty()) Files.setPosixFilePermissions(file, perms);
        } catch (UnsupportedOperationException | IOException ignored) {
            // Non-POSIX filesystem — skip silently.
        }
    }

    /** The entry's data as text, capped at 1 MiB; the rest of an oversized record is skipped so the next header is read whole. */
    private static String readString(InputStream in, long size) throws IOException {
        return new String(readBytes(in, size), StandardCharsets.UTF_8);
    }

    private static byte[] readBytes(InputStream in, long size) throws IOException {
        byte[] buf = new byte[(int) Math.min(size, 1 << 20)];
        if (readFully(in, buf, 0, buf.length) < buf.length) throw new IOException("tar archive is cut short");
        if (size > buf.length) in.skipNBytes(size - buf.length);
        return buf;
    }

    /**
     * A PAX header's records, {@code <length> <key>=<value>\n} each: read by their length, which counts
     * the whole record in bytes, since a value may hold a newline.
     */
    private static Map<String, String> paxRecords(byte[] pax) {
        Map<String, String> out = new HashMap<>();
        int at = 0;
        while (at < pax.length) {
            int space = at;
            int length = 0;
            while (space < pax.length && pax[space] >= '0' && pax[space] <= '9' && length <= pax.length) {
                length = length * 10 + pax[space++] - '0';
            }
            // Not a record, or one past the cap: what was read before it stands.
            if (space == at || space >= pax.length || pax[space] != ' ' || length > pax.length - at) break;
            int end = at + length;
            if (end - 1 <= space) break;
            String record = new String(pax, space + 1, end - space - 2, StandardCharsets.UTF_8);
            int eq = record.indexOf('=');
            if (eq > 0) out.put(record.substring(0, eq), record.substring(eq + 1));
            at = end;
        }
        return out;
    }

    /** The header's checksum: its bytes summed, the checksum's own as spaces; some writers summed them signed. */
    private static void requireChecksum(byte[] header) throws IOException {
        int unsigned = 0;
        int signed = 0;
        for (int i = 0; i < header.length; i++) {
            byte b = i >= 148 && i < 156 ? (byte) ' ' : header[i];
            unsigned += b & 0xFF;
            signed += b;
        }
        int said = octalInt(header, 148, 8);
        if (said != unsigned && said != signed) throw new IOException("tar header is damaged (its checksum differs)");
    }

    /** A GNU long name or link ends in NULs; spaces are part of the name. */
    private static String withoutTrailingNuls(String s) {
        int end = s.length();
        while (end > 0 && s.charAt(end - 1) == '\0') end--;
        return s.substring(0, end);
    }

    private static void skipPadding(InputStream in, long blocks, long size) throws IOException {
        long padding = blocks * 512 - size;
        if (padding > 0) in.skipNBytes(padding);
    }

    private static void skipBlocks(InputStream in, long blocks) throws IOException {
        in.skipNBytes(blocks * 512);
    }

    private static String nullTermStr(byte[] buf, int off, int len) {
        int end = off;
        while (end < off + len && buf[end] != 0) end++;
        return new String(buf, off, end - off, StandardCharsets.ISO_8859_1);
    }

    private static int octalInt(byte[] buf, int off, int len) {
        try {
            return Integer.parseInt(nullTermStr(buf, off, len).strip(), 8);
        } catch (NumberFormatException e) {
            return 0;
        }
    }

    /**
     * The size field: octal text, or GNU base-256 when the first byte's high bit is set (the rest of
     * that byte and the following bytes, big-endian, with bit 6 as the sign). A negative size, or one
     * too large to count blocks of, is a corrupt archive.
     */
    private static long entrySize(byte[] buf, int off, int len) throws IOException {
        long v;
        if ((buf[off] & 0x80) != 0) {
            if ((buf[off] & 0x40) != 0) throw new IOException("tar entry has a negative size");
            v = buf[off] & 0x3F;
            for (int i = off + 1; i < off + len; i++) {
                if (v > (Long.MAX_VALUE >>> 8)) throw new IOException("tar entry size overflows");
                v = (v << 8) | (buf[i] & 0xFF);
            }
        } else {
            try {
                v = Long.parseLong(nullTermStr(buf, off, len).strip(), 8);
            } catch (NumberFormatException e) {
                v = 0;
            }
            if (v < 0) throw new IOException("tar entry has a negative size");
        }
        if (v > Long.MAX_VALUE - 511) throw new IOException("tar entry size overflows");
        return v;
    }

    private static boolean isZeroBlock(byte[] buf) {
        for (byte b : buf) if (b != 0) return false;
        return true;
    }

    private static int readFully(InputStream in, byte[] buf, int off, int len) throws IOException {
        int total = 0;
        while (total < len) {
            int n = in.read(buf, off + total, len - total);
            if (n < 0) break;
            total += n;
        }
        return total;
    }

    /**
     * Wraps an {@link InputStream} and limits reads to exactly {@code size} bytes — prevents the
     * handler from reading beyond the current TAR entry.
     */
    static final class LimitedInputStream extends InputStream {
        private final InputStream delegate;
        private long remaining;

        LimitedInputStream(InputStream delegate, long size) {
            this.delegate = delegate;
            this.remaining = size;
        }

        @Override
        public int read() throws IOException {
            if (remaining <= 0) return -1;
            int b = delegate.read();
            if (b >= 0) remaining--;
            return b;
        }

        @Override
        public int read(byte[] b, int off, int len) throws IOException {
            if (remaining <= 0) return -1;
            int n = delegate.read(b, off, (int) Math.min(len, remaining));
            if (n > 0) remaining -= n;
            return n;
        }

        void skipRemaining() throws IOException {
            if (remaining > 0) {
                delegate.skipNBytes(remaining);
                remaining = 0;
            }
        }

        @Override
        public void close() {
            /* don't close the underlying stream */
        }
    }
}
