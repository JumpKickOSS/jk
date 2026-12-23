// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.AccessDeniedException;
import java.nio.file.FileSystemException;
import java.nio.file.FileSystemLoopException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;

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
        if (failure instanceof AccessDeniedException)
            return new UnreadableDirectory(refusing(at), "permission denied", failure);
        return new UnreadableDirectory(at, why(failure), failure);
    }

    /** What {@code failure} says went wrong, less the path its message starts with. */
    private static String why(IOException failure) {
        if (failure instanceof FileSystemLoopException) return "a loop of symbolic links";
        String said = failure instanceof FileSystemException f ? f.getReason() : failure.getMessage();
        return said == null ? "it cannot be listed" : said;
    }

    /**
     * Throws when {@code dir}, in which nothing was found, is not known to be empty or absent: it
     * cannot be listed, or a directory above it refuses to say whether it is there.
     */
    public static void requireKnown(Path dir) {
        try {
            boolean directory =
                    Files.readAttributes(dir, BasicFileAttributes.class).isDirectory();
            if (directory && !Files.isReadable(dir)) throw of(dir, new AccessDeniedException(dir.toString()));
        } catch (NoSuchFileException absent) {
            // known: nothing is there
        } catch (IOException refused) {
            if (!belowAFile(dir)) throw of(dir, refused);
        }
    }

    /** Whether something above {@code path} is a file, so that nothing can be at {@code path}. */
    private static boolean belowAFile(Path path) {
        for (Path at = path.getParent(); at != null; at = at.getParent())
            if (Files.exists(at)) return !Files.isDirectory(at);
        return false;
    }

    /** {@code path} when it is a directory, else the nearest one above it that can be seen. */
    private static Path refusing(Path path) {
        Path at = path;
        while (!Files.isDirectory(at) && at.getParent() != null) at = at.getParent();
        return at;
    }
}
