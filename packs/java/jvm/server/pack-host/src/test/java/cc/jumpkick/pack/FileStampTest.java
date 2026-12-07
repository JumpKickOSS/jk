// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.host.AtomicWrites;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A file's stamp moves on an edit that keeps its size and puts its modification time back, by the
 * change time and identity where Java reads them (Linux, macOS), else by the content (Windows).
 */
class FileStampTest {

    private static final long LATER = Long.MAX_VALUE / 4;

    @Test
    void aSameSizeEditWithItsTimePutBackMovesTheStatStamp(@TempDir Path dir) throws Exception {
        assumeTrue(FileStamp.CHANGE_TIMES, "no change times on this platform");
        Path f = dir.resolve("jk.toml");
        Files.writeString(f, "version = \"1.2.3\"\n");
        FileTime written = Files.getLastModifiedTime(f);
        FileStamp before = FileStamp.of(f, LATER, true);
        // Past the change time's tick, as on a runner that stamped the file long after its write.
        Thread.sleep(50);
        Files.writeString(f, "version = \"1.2.4\"\n");
        Files.setLastModifiedTime(f, written);
        FileStamp after = FileStamp.of(f, LATER, true);
        assertThat(after.text()).isNotEqualTo(before.text());
        assertThat(before.racy()).isFalse();
    }

    @Test
    void aFileReplacedByARenameMovesTheStatStamp(@TempDir Path dir) throws Exception {
        assumeTrue(FileStamp.CHANGE_TIMES, "no change times on this platform");
        Path f = dir.resolve("jk.toml");
        Files.writeString(f, "version = \"1.2.3\"\n");
        FileStamp before = FileStamp.of(f, LATER, true);
        Path next = dir.resolve("jk.toml.next");
        Files.writeString(next, "version = \"1.2.3\"\n");
        Files.setLastModifiedTime(next, Files.getLastModifiedTime(f));
        AtomicWrites.moveInto(next, f);
        assertThat(FileStamp.of(f, LATER, true).text()).isNotEqualTo(before.text());
    }

    @Test
    void theContentStampFollowsTheBytesAndIsNeverRacy(@TempDir Path dir) throws Exception {
        Path f = dir.resolve("jk.toml");
        Files.writeString(f, "version = \"1.2.3\"\n");
        FileTime written = Files.getLastModifiedTime(f);
        long now = System.currentTimeMillis();
        FileStamp before = FileStamp.of(f, now, false);
        assertThat(before.racy()).as("content vouches for itself").isFalse();
        Files.writeString(f, "version = \"1.2.4\"\n");
        Files.setLastModifiedTime(f, written);
        assertThat(FileStamp.of(f, now, false).text()).isNotEqualTo(before.text());
        Files.writeString(f, "version = \"1.2.3\"\n");
        assertThat(FileStamp.of(f, now, false)).isEqualTo(before);
    }

    @Test
    void aStatStampIsRacyWithinTheWindowOfItsChangeTime(@TempDir Path dir) throws Exception {
        assumeTrue(FileStamp.CHANGE_TIMES, "no change times on this platform");
        Path f = dir.resolve("jk.toml");
        Files.writeString(f, "x\n");
        // An old modification time does not settle a file just written: its change time is now.
        Files.setLastModifiedTime(f, FileTime.fromMillis(System.currentTimeMillis() - 10 * FileStamp.RACY_MILLIS));
        assertThat(FileStamp.of(f, System.currentTimeMillis(), true).racy()).isTrue();
        assertThat(FileStamp.of(f, System.currentTimeMillis() + 2 * FileStamp.RACY_MILLIS, true)
                        .racy())
                .isFalse();
    }

    @Test
    void racyIsTheWindowAfterTheChange() {
        assertThat(FileStamp.racy(1_000, 1_000)).isTrue();
        assertThat(FileStamp.racy(1_000, 1_000 + FileStamp.RACY_MILLIS)).isTrue();
        assertThat(FileStamp.racy(1_000, 1_001 + FileStamp.RACY_MILLIS)).isFalse();
    }
}
