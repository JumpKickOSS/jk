// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.test.SuiteReads;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class SuiteDiscoveryTest {

    @Test
    void a_listing_outside_the_workspace_or_in_a_build_output_is_not_keyed(@TempDir Path tmp) throws Exception {
        Path ws = Files.createDirectories(tmp.resolve("ws"));
        Path module = Files.createDirectories(ws.resolve("plugin"));
        Files.writeString(module.resolve("jk.toml"), "name = \"plugin\"\n");
        Path outside = Files.createDirectories(tmp.resolve("home"));

        assertThat(SuiteReads.keysListing(module, ws)).isTrue();
        assertThat(SuiteReads.keysListing(module.resolve("target"), ws)).isFalse();
        assertThat(SuiteReads.keysListing(module.resolve("target/classes/a"), ws))
                .isFalse();
        assertThat(SuiteReads.keysListing(outside, ws)).isFalse();
    }
}
