// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@code [java.install]}: where installing a module puts its jar and POM. */
class ManifestInstallTest {

    @TempDir
    Path tmp;

    private JkBuild parse(String toml) throws Exception {
        Path f = tmp.resolve("jk.toml");
        Files.writeString(f, "name = \"m\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\n" + toml);
        return JkBuildParser.parse(f);
    }

    @Test
    void an_unknown_key_is_a_parse_error_not_a_silent_default() throws Exception {
        assertThatThrownBy(() -> parse("[java.install]\ntarget = \"m2\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("target")
                .hasMessageContaining("destination");
    }

    @Test
    void destination_is_read() throws Exception {
        assertThat(parse("[java.install]\ndestination = \"m2\"\n").project().installDestination())
                .isEqualTo(InstallDestination.M2);
    }

    @Test
    void install_must_be_a_table() throws Exception {
        assertThatThrownBy(() -> parse("install = \"m2\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("must be a table")
                .hasMessageContaining("destination key")
                .hasMessageNotContaining("target");
    }
}
