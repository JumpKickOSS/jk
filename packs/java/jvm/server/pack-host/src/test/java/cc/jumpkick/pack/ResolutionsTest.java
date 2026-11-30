// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/** The file a lock row names: its Maven type's extension, as jk's locator reads it. */
class ResolutionsTest {

    @Test
    void a_jar_packaged_type_is_a_jar_and_any_other_type_its_own_extension() {
        assertThat(Resolutions.extension(null)).isEqualTo("jar");
        assertThat(Resolutions.extension("")).isEqualTo("jar");
        assertThat(Resolutions.extension("test-jar")).isEqualTo("jar");
        assertThat(Resolutions.extension("bundle")).isEqualTo("jar");
        assertThat(Resolutions.extension("maven-plugin")).isEqualTo("jar");
        assertThat(Resolutions.extension("aar")).isEqualTo("aar");
        assertThat(Resolutions.extension("war")).isEqualTo("war");
        // netty's GraalVM natives (svm-hosted-native-*): fetched as .jar they were a 404
        assertThat(Resolutions.extension("tar.gz")).isEqualTo("tar.gz");
    }
}
