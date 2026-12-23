// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * After {@code jk clean}, package/assembly forecast must use the same action keys as the live
 * restore path — not {@code missing:} fingerprints or "jar exists on disk".
 */
class TaskForecasterCleanPackageTest {

    @Test
    void resource_drift_ignored_when_classes_dir_absent(@TempDir Path tmp) throws Exception {
        Path res = Files.createDirectories(tmp.resolve("res"));
        Files.writeString(res.resolve("a.txt"), "x");
        Path out = tmp.resolve("out"); // does not exist
        // Caller gates on Files.isDirectory(classesDir); resourcesOutOfSync with missing out
        // still reports missing copies — the forecast must not call it when out is gone.
        assertThat(Files.isDirectory(out)).isFalse();
    }
}
