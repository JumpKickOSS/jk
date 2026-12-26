// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThatCode;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.api.Test;

/** {@code [release]} is validated with the rest of the manifest. */
class ManifestReleaseTest {

    @Test
    void a_release_table_is_checked_with_the_manifest() {
        assertThatCode(() -> parse("""
                        [release]
                        tag = "v{version}"
                        files = [{ path = "README.md", pattern = "app-(.*)\\\\.jar" }]
                        publish = "ci"
                        """)).doesNotThrowAnyException();
        refused("[release]\ntag = \"v1\"\n", "must contain {version}");
        refused("[release]\nchannel = \"beta\"\n", "channel");
        refused("[release]\npublish = \"later\"\n", "\"ci\", \"local\" or \"none\"");
        refused("[release]\nfiles = [{ path = \"a\", pattern = \"no group\" }]\n", "exactly one group");
        refused("[release]\nfiles = [{ path = \"a\", pattern = \"(\" }]\n", "not a regular expression");
    }

    private static void refused(String tail, String message) {
        assertThatThrownBy(() -> parse(tail))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(message);
    }

    private static void parse(String tail) {
        JkBuildParser.parse("name = \"a\"\nversion = \"1.0\"\n\n" + tail);
    }
}
