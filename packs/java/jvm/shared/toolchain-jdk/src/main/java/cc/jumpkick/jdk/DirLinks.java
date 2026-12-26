// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Os;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.util.UUID;

/**
 * Directory pointer: POSIX symlink, Windows junction (no elevation; {@link Junctions}). Used for the
 * stable {@code <vendor>-<major>} JDK alias and the Android SDK pointer.
 */
public final class DirLinks {

    private DirLinks() {}

    /**
     * Point {@code link} at directory {@code target}, creating {@code link}'s parent. The new pointer
     * is made beside it and moved over an old one, so a build reading through {@code link}
     * meanwhile finds one or the other (on Windows, where a move replaces no directory, a missing
     * name for a moment, never an empty directory). Only an unpopulated directory in the way is
     * removed: a caller that may be replacing a populated one must clear it itself.
     */
    public static void replace(Path link, Path target) throws IOException {
        Files.createDirectories(link.getParent());
        Path made = link.resolveSibling("." + link.getFileName() + "." + UUID.randomUUID() + ".tmp");
        try {
            if (Os.isWindows()) {
                Junctions.create(made, target);
                Files.deleteIfExists(link);
            } else {
                Files.createSymbolicLink(made, target);
                if (Files.isDirectory(link, LinkOption.NOFOLLOW_LINKS)) Files.delete(link);
            }
            AtomicWrites.moveInto(made, link);
        } finally {
            Files.deleteIfExists(made);
        }
    }
}
