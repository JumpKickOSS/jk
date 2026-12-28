// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.version;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

class LanguageCompilerTest {

    /**
     * Below Kotlin's floor either the worker's KotlinToolchains entry point does not exist, or the
     * release is 2.4.0, its pre-releases included, whose K2 frontend cannot compile a script using
     * {@code @file:Import}.
     */
    @Test
    void a_release_older_than_the_floor_or_a_pre_release_of_it_is_below() {
        below(LanguageCompiler.KOTLIN, "1.9.24", "2.3.99", "2.4.0-RC2", "2.4.0", "2.4.9");
        below(LanguageCompiler.GROOVY, "3.0.25", "4.0.29", "5.0.0-alpha-12");
        below(LanguageCompiler.SCALA, "2.11.12", "2.13.16", "3.0.0-RC1", "3.0.2", "3.1.1");
        for (String ok : List.of("2.4.10", "2.4.20", "2.5.0", "3.0.0"))
            assertThat(LanguageCompiler.KOTLIN.belowFloor(ok)).as(ok).isFalse();
        for (String ok : List.of("5.0.0", "5.1.4", "6.0.2"))
            assertThat(LanguageCompiler.GROOVY.belowFloor(ok)).as(ok).isFalse();
        for (String ok : List.of("3.1.2", "3.3.6", "4.0.0"))
            assertThat(LanguageCompiler.SCALA.belowFloor(ok)).as(ok).isFalse();
    }

    private static void below(LanguageCompiler compiler, String... versions) {
        for (String v : versions)
            assertThat(compiler.belowFloor(v)).as(compiler + " " + v).isTrue();
    }

    @Test
    void what_jk_uses_and_what_it_advises_are_not_below_the_floor() {
        for (LanguageCompiler c : LanguageCompiler.values()) {
            assertThat(c.belowFloor(c.standard())).as(c.key()).isFalse();
            assertThat(c.belowFloor(c.advised())).as(c.key()).isFalse();
        }
    }
}
