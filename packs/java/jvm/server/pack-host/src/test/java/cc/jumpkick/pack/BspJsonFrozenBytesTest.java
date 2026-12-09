// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.JkVersion;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The BSP result shapes as they were when built by concatenation; an IDE parses these bytes. */
class BspJsonFrozenBytesTest {
    @Test
    void initialize_result_names_the_three_providers() {
        String provider = "{\"languageIds\":[\"java\",\"scala\"]}";
        assertThat(BspJson.initializeResultJson(List.of("java", "scala")))
                .isEqualTo(
                        "{\"displayName\":\"jk\",\"version\":\"" + JkVersion.VERSION + "\",\"bspVersion\":\"2.1.0\","
                                + "\"capabilities\":{\"compileProvider\":" + provider + ",\"testProvider\":" + provider
                                + ",\"runProvider\":" + provider
                                + ",\"inverseSourcesProvider\":true,\"resourcesProvider\":true,"
                                + "\"jvmRunEnvironmentProvider\":true,\"jvmTestEnvironmentProvider\":true,\"canReload\":true}}");
    }

    @Test
    void build_target_shape() {
        assertThat(BspTargets.targetJson("file:///p#app", "g:app", "file:///p/app", true))
                .isEqualTo(
                        "{\"id\":{\"uri\":\"file:///p#app\"},\"displayName\":\"g:app\",\"baseDirectory\":\"file:///p/app\","
                                + "\"tags\":[\"application\"],\"languageIds\":[\"java\",\"kotlin\",\"groovy\",\"scala\"],\"dependencies\":[],"
                                + "\"capabilities\":{\"canCompile\":true,\"canTest\":true,\"canRun\":true}}");
    }
}
