// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** {@code [java.quarkus] version}: Quarkus 4 and later, an older line refused as the manifest is read. */
class QuarkusTableTest {

    private static final String APP =
            "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.quarkus]\n";

    @ParameterizedTest
    @ValueSource(strings = {"3.40.2.1", "=3.40.2.1", "^3", "~3.40", ">=3.30,<4", "[3.30,4.0)", "(,3.40.2.1]", "<4.0"})
    void an_older_line_is_refused_by_its_version_and_the_supported_one(String version) {
        assertThatThrownBy(() -> JkBuildParser.parse(APP + "version = \"" + version + "\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("[java.quarkus].version = \"" + version + "\" is older than 4, the oldest release jk"
                        + " supports here — set version = \"4.0.2.1\"");
    }

    @ParameterizedTest
    @ValueSource(strings = {"4.0.2.1", "^4", "~4.0", ">=4.0,<5", "[3.40,4]", ">=3.40", "<=4", "latest"})
    void what_reaches_the_supported_line_is_taken(String version) {
        assertThat(JkBuildParser.parse(APP + "version = \"" + version + "\"\n").pluginConfig("quarkus"))
                .isPresent();
    }
}
