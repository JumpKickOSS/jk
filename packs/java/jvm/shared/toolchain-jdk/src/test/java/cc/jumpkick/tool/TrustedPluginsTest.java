// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.testing.Symlinks;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.Locale;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

class TrustedPluginsTest {

    private static final String SHA = "sha256:" + "ab".repeat(32);

    /** A jar pinned by path is trusted by its bytes; another digest is not; a revoke takes it back. */
    @Test
    void aDigestIsTrustedExactlyUntilRevoked(@TempDir Path state) throws Exception {
        TrustedPlugins t = TrustedPlugins.load(state);
        assertThat(t.isTrusted(SHA)).isFalse();
        assertThat(t.add(SHA)).isTrue();
        TrustedPlugins again = TrustedPlugins.load(state);
        assertThat(again.isTrusted(SHA.toUpperCase(Locale.ROOT).replace("SHA256", "sha256")))
                .isTrue();
        assertThat(again.isTrusted("sha256:" + "cd".repeat(32))).isFalse();
        assertThat(again.remove(SHA)).isTrue();
        assertThat(TrustedPlugins.load(state).isTrusted(SHA)).isFalse();
    }

    /** Only a jar's digest trusts: a bare {@code "sha256:"}, a name or a group in the file trusts no jar. */
    @Test
    void onlyADigestTrusts(@TempDir Path state) throws Exception {
        Files.writeString(
                state.resolve(TrustedPlugins.FILE_NAME),
                "[java]\nplugins = [\"sha256:\", \"\", \"com.example:\", \"com.example:hello\"]\n");
        TrustedPlugins t = TrustedPlugins.load(state);
        assertThat(t.isTrusted(SHA)).isFalse();
        assertThat(t.isTrusted("com.example:hello")).isFalse();
        assertThat(t.isTrusted("sha256:")).isFalse();
    }

    /** {@code add} takes a jar's digest alone, and the file it writes says so. */
    @Test
    void addTakesADigestAlone(@TempDir Path state) throws Exception {
        TrustedPlugins t = TrustedPlugins.load(state);
        assertThatThrownBy(() -> t.add("com.example:")).isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> t.add("com.example:hello")).isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> t.add("sha256:abc")).isInstanceOf(IllegalArgumentException.class);
        assertThat(t.add(SHA.toUpperCase(Locale.ROOT).replace("SHA256", "sha256")))
                .isTrue();
        assertThat(Files.readString(state.resolve(TrustedPlugins.FILE_NAME)))
                .contains("\"" + SHA + "\"")
                .doesNotContain("group");
    }

    /** A list another account could have written trusts nothing: loading it is refused, saying why. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void aListOthersMayWriteIsRefused(@TempDir Path state) throws Exception {
        Path file = state.resolve(TrustedPlugins.FILE_NAME);
        Files.writeString(file, "[java]\nplugins = [\"" + SHA + "\"]\n");
        Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rw-rw-rw-"));
        assertThatThrownBy(() -> TrustedPlugins.load(state))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("chmod go-w");
        Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rw-------"));
        assertThat(TrustedPlugins.load(state).isTrusted(SHA)).isTrue();
        Path elsewhere = Files.createDirectories(state.resolve("elsewhere"));
        Symlinks.create(elsewhere.resolve(TrustedPlugins.FILE_NAME), file);
        assertThatThrownBy(() -> TrustedPlugins.load(elsewhere)).isInstanceOf(IOException.class);
    }
}
