// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.Unzip;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;

/**
 * A jar's contents as a directory the tool reads: every entry extracted under {@code dest}, the
 * previous extraction replaced, an entry whose path escapes the directory refused.
 */
final class Unpack {

    private Unpack() {}

    /** Extract {@code jar} into {@code dest} (emptied first) and answer {@code dest}. */
    static Path extract(Path jar, Path dest) throws IOException {
        PathUtil.deleteRecursivelyOrThrow(dest);
        Files.createDirectories(dest);
        Unzip.into(jar, dest);
        return dest.toAbsolutePath().normalize();
    }
}
