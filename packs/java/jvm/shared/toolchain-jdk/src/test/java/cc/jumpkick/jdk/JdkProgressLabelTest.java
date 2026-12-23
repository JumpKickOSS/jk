// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URI;
import java.util.List;
import org.junit.jupiter.api.Test;

class JdkProgressLabelTest {

    @Test
    void compact_name_is_product_and_major() {
        assertThat(JdkProgressLabel.compactName(entry("Eclipse", "Temurin", 25)))
                .isEqualTo("Temurin 25");
        assertThat(JdkProgressLabel.compactName(entry("Oracle", "GraalVM", 25))).isEqualTo("GraalVM 25");
    }

    private static JdkCatalog.Entry entry(String vendor, String product, int major) {
        return new JdkCatalog.Entry(
                vendor,
                product,
                product.toLowerCase() + "-" + major,
                major,
                major + ".0.0",
                true,
                false,
                List.of(),
                "linux",
                "x64",
                "tar.gz",
                URI.create("https://example.invalid/" + product + ".tar.gz"),
                "aa",
                1L,
                product.toLowerCase() + "-" + major,
                "");
    }
}
