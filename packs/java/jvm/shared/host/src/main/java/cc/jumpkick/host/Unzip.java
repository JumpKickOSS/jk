// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.function.Predicate;
import java.util.zip.ZipEntry;
import java.util.zip.ZipException;
import java.util.zip.ZipFile;

/**
 * A zip's or a jar's entries as files. An entry whose path leaves the directory is refused, never
 * passed over: the archive was tampered with, and what else is in it is not to be used either. A
 * toolchain's archive, with its links and modes, is {@code ArchiveExtractor}'s.
 */
public final class Unzip {

    private Unzip() {}

    /** Every entry of {@code archive} under {@code dest}. */
    public static List<Path> into(Path archive, Path dest) throws IOException {
        return into(archive, dest, name -> true);
    }

    /**
     * The entries of {@code archive} whose name {@code keep} takes, under {@code dest}; answers the
     * files it wrote, in the archive's order. A name the archive holds twice is its last one's bytes.
     */
    public static List<Path> into(Path archive, Path dest, Predicate<String> keep) throws IOException {
        Path root = dest.toAbsolutePath().normalize();
        List<Path> written = new ArrayList<>();
        try (ZipFile zip = new ZipFile(archive.toFile())) {
            for (ZipEntry entry : Collections.list(zip.entries())) {
                if (!keep.test(entry.getName())) continue;
                Path file = root.resolve(entry.getName()).normalize();
                if (!file.startsWith(root)) {
                    throw new ZipException(
                            archive.getFileName() + " holds an entry that escapes its directory: " + entry.getName());
                }
                if (entry.isDirectory()) {
                    Files.createDirectories(file);
                    continue;
                }
                Files.createDirectories(file.getParent());
                try (InputStream in = zip.getInputStream(entry)) {
                    Files.copy(in, file, StandardCopyOption.REPLACE_EXISTING);
                }
                written.add(file);
            }
        }
        return written;
    }
}
