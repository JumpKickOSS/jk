// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** A platform is an OS and architecture in Go's words; a host's is read off {@code os.name} and {@code os.arch}. */
class PlatformTest {

    @ParameterizedTest
    @CsvSource({
        "Linux, amd64, linux-amd64",
        "Linux, aarch64, linux-arm64",
        "Mac OS X, x86_64, darwin-amd64",
        "Mac OS X, aarch64, darwin-arm64",
        "Darwin, arm64, darwin-arm64",
        "Windows 11, amd64, windows-amd64",
        "Windows 11, aarch64, windows-arm64",
        "Linux, riscv64,",
        "SunOS, sparcv9,",
        "FreeBSD, amd64,",
    })
    void a_host_maps_to_its_platform_or_none(String osName, String osArch, String word) {
        Platform p = Platform.of(osName, osArch);
        assertThat(p == null ? null : p.word()).isEqualTo(word);
    }

    @Test
    void every_word_parses_back() {
        assertThat(Platform.ALL).hasSize(6);
        for (Platform p : Platform.ALL) assertThat(Platform.parse(p.word())).isEqualTo(p);
        assertThat(Platform.words(Platform.ALL))
                .isEqualTo("linux-amd64, linux-arm64, darwin-amd64, darwin-arm64, windows-amd64, windows-arm64");
    }

    @Test
    void an_unknown_word_is_refused_naming_the_words_there_are() {
        assertThatThrownBy(() -> Platform.parse("macos-arm64"))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessage("unknown platform `macos-arm64` (expected one of linux-amd64, linux-arm64, darwin-amd64,"
                        + " darwin-arm64, windows-amd64, windows-arm64)");
        assertThat(Platform.of(null, null)).isNull();
    }
}
