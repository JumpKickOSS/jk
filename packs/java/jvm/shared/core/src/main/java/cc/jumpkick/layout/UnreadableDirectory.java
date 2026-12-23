// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.AccessDeniedException;
import java.nio.file.FileSystemException;
import java.nio.file.Files;
import java.nio.file.Path;

/**
 * An input directory that is there and cannot be listed. What it holds is unknown, which is not the
 * same as nothing: a build that took it for empty would pass with its sources left out.
 */
public final class UnreadableDirectory extends UncheckedIOException {

    private final Path directory;

    private UnreadableDirectory(Path directory, String why, IOException cause) {
        super("cannot read the directory " + directory + ": " + why, cause);
        this.directory = directory;
    }

    /** The directory that refused. */
    public Path directory() {
        return directory;
    }

    /** What a walk of {@code root} that ended in {@code failure} could not read. */
    public static UnreadableDirectory of(Path root, IOException failure) {
        Path at = failure instanceof FileSystemException f && f.getFile() != null ? Path.of(f.getFile()) : root;
        String said = failure.getMessage();
        return new UnreadableDirectory(
                refusing(at),
                failure instanceof AccessDeniedException || said == null ? "permission denied" : said,
                failure);
    }

    /**
     * Throws when {@code dir}, in which nothing was found, is not known to be empty or absent: it
     * cannot be listed, or a directory above it refuses to say whether it is there.
     */
    public static void requireKnown(Path dir) {
        boolean known = Files.isDirectory(dir) ? Files.isReadable(dir) : Files.notExists(dir) || Files.exists(dir);
        if (!known) throw of(dir, new AccessDeniedException(dir.toString()));
    }

    /** {@code path} when it is a directory, else the nearest one above it that can be seen. */
    private static Path refusing(Path path) {
        Path at = path;
        while (!Files.isDirectory(at) && at.getParent() != null) at = at.getParent();
        return at;
    }
}
