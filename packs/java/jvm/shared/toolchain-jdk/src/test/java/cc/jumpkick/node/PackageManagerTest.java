// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.node;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.BuildTool;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class PackageManagerTest {

    @Test
    void shims_run_a_js_manager_s_bins_under_the_node_on_path(@TempDir Path home) throws Exception {
        Files.writeString(home.resolve("package.json"), """
                {"name":"@yarnpkg/cli-dist","bin":{"yarn":"./bin/yarn.js","yarnpkg":"./bin/yarn.js"}}
                """);
        PackageManagerShims.write(BuildTool.YARN, home);

        Path shim = home.resolve("jk-bin/yarn");
        assertThat(Files.readString(shim))
                .isEqualTo("#!/bin/sh\nexec node \"$(dirname \"$0\")/..\"/bin/yarn.js \"$@\"\n");
        assertThat(Files.readString(home.resolve("jk-bin/yarnpkg.cmd")))
                .isEqualTo("@node \"%~dp0..\"\\bin\\yarn.js %*\r\n");

        PackageManagerShims.write(BuildTool.BUN, home);
        assertThat(Files.readString(home.resolve("jk-bin/bunx")))
                .contains("/bin/" + BuildTool.BUN.binaryName() + " x \"$@\"");
    }
}
