// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.task.ClasspathFingerprint;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A module whose tests depend on the workspace engine must fingerprint the worker and engine jars in
 * the TestStamp extras that both forecast and live run-tests use; a module without that edge folds
 * neither.
 */
class TestStampWorkerJarsParityTest {

    @TempDir
    Path tmp;

    @Test
    void library_module_without_test_plugin_jars_has_no_workers() throws Exception {
        Path lib = tmp.resolve("lib");
        Files.createDirectories(lib);
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"
                version = "1.0"

                [java]
                group = "ex"
                version = 25
                """);
        JkBuild project = JkBuildParser.parse(lib.resolve("jk.toml"));
        assertThat(TestStampInputs.testStampWorkerJars(lib, project)).isEmpty();
        var extras = TestStampInputs.of(TestStampInputs.Facts.of(lib, project), ClasspathFingerprint.ON_DISK)
                .extras();
        assertThat(extras).noneMatch(s -> s.startsWith("worker:"));
    }
}
