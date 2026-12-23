// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** {@code .jdk-version} names a vendor and a major, nothing finer and nothing vaguer. */
class JdkResolverTest {

    @Test
    void a_vendor_and_a_major_are_a_pin() {
        assertThat(JdkResolver.validatePin(" temurin-21\n")).isEqualTo("temurin-21");
    }

    @ParameterizedTest
    @ValueSource(strings = {"temurin-21.0.5", "21", "temurin"})
    void a_patch_a_bare_major_and_a_bare_vendor_are_refused(String pin) {
        assertThatThrownBy(() -> JdkResolver.validatePin(pin))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("<vendor>-<major>")
                .hasMessageContaining(pin);
    }

    @Test
    void a_missing_or_blank_file_is_no_pin(@TempDir Path project) throws Exception {
        assertThat(JdkResolver.readJdkVersion(project)).isEmpty();
        Files.writeString(project.resolve(".jdk-version"), " \n");
        assertThat(JdkResolver.readJdkVersion(project)).isEmpty();
        Files.writeString(project.resolve(".jdk-version"), "temurin-21\n");
        assertThat(JdkResolver.readJdkVersion(project)).hasValue("temurin-21");
    }
}
