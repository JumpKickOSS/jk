// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A run whose recordings cannot be read is never silent: the reason comes back with the run, the
 * module keeps a note the forecast reads, the host keeps the last one for {@code jk doctor}, and a
 * later run that is read forgets both.
 */
class SuiteReadsUnreadTest {

    private static Path stateDir() {
        return Objects.requireNonNull(SuiteReads.lastUnreadFile().getParent());
    }

    @Test
    void an_unreadable_recording_says_why(@TempDir Path tmp) throws Exception {
        Path recordings = Files.createDirectories(tmp.resolve("rec"));
        Files.writeString(
                recordings.resolve("junk.jfr"), "not a recording, though long enough for a chunk header ......");
        SuiteReads.Observed seen = SuiteReads.collect(recordings, tmp);
        assertThat(seen.complete()).isFalse();
        String why = Objects.requireNonNull(seen.unread());
        assertThat(why).as("no child JVM for a file that is no recording").isEqualTo("junk.jfr: not a recording");
        assertThat(SuiteReads.unreadMessage(why))
                .startsWith("suite recording could not be read: junk.jfr: not a recording")
                .endsWith("; this suite will not replay");
    }
}
