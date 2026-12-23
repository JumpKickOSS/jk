// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.List;
import java.util.Locale;
import org.junit.jupiter.api.Test;

/** A plugin jar is trusted by its bytes alone: an entry that is no whole digest trusts no jar. */
class TrustedPluginsTest {

    private static final String SHA = "sha256:" + "ab".repeat(32);

    private static TrustedPlugins list(String... entries) {
        return TrustedPlugins.of(Path.of(TrustedPlugins.FILE_NAME), List.of(entries));
    }

    @Test
    void a_listed_digest_is_trusted_whatever_its_case_and_another_is_not() {
        assertThat(list(SHA).isTrusted(SHA.toUpperCase(Locale.ROOT))).isTrue();
        assertThat(list(" " + SHA.toUpperCase(Locale.ROOT)).isTrusted(SHA)).isTrue();
        assertThat(list(SHA).isTrusted("sha256:" + "cd".repeat(32))).isFalse();
        assertThat(list().isTrusted(SHA)).isFalse();
    }

    @Test
    void a_name_a_group_or_a_part_of_a_digest_trusts_nothing() {
        TrustedPlugins t = list("sha256:", "", "com.example:", "com.example:hello", "sha256:abab");

        assertThat(t.isTrusted(SHA)).isFalse();
        assertThat(t.isTrusted("com.example:hello")).isFalse();
        assertThat(t.isTrusted("sha256:")).isFalse();
        assertThat(t.isTrusted("sha256:abab")).isFalse();
    }
}
