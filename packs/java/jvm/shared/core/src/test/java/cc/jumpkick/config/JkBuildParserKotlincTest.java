// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.Profile;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** {@code [java.kotlinc]}: the arguments of the Kotlin compiles, and those the table does not take. */
class JkBuildParserKotlincTest {

    private static KotlincConfig parse(String tables) {
        return JkBuildParser.parse(JkBuildParserFixtures.PROJECT + "\n" + tables)
                .build()
                .kotlinc();
    }

    @Test
    void args_are_every_compile_s_until_the_test_table_says_its_own() {
        assertThat(parse("")).isEqualTo(KotlincConfig.EMPTY);
        KotlincConfig both = parse("[java.kotlinc]\nargs = [\"-opt-in=a.B\", \"-language-version\", \"2.3\"]\n");
        assertThat(both.args()).containsExactly("-opt-in=a.B", "-language-version", "2.3");
        assertThat(both.forTests().args()).isEqualTo(both.args());

        KotlincConfig apart =
                parse("[java.kotlinc]\nargs = [\"-Werror\"]\n\n[java.kotlinc.test]\nargs = [\"-nowarn\"]\n");
        assertThat(apart.args()).containsExactly("-Werror");
        assertThat(apart.forTests().args()).containsExactly("-nowarn");
        assertThat(parse("[java.kotlinc]\nargs = [\"-Werror\"]\n\n[java.kotlinc.test]\nargs = []\n")
                        .forTests()
                        .args())
                .as("a test table with none: none")
                .isEmpty();
    }

    @ParameterizedTest
    @CsvSource(delimiter = '|', textBlock = """
            -jvm-target=17         | [java] version
            -jdk-home              | [java] jdk
            -classpath             | [java.dependencies]
            -cp                    | [java.dependencies]
            -d                     | where the classes go
            -module-name           | `name`
            -no-stdlib             | [java] kotlin
            -kotlin-home           | [java] kotlin
            -Xplugin=a.jar         | [[java.kotlin-plugins]]
            -P                     | [[java.kotlin-plugins]]
            -Xfriend-paths=a       | jk sets it
            -Xjava-source-roots=a  | extra-src
            -include-runtime       | assembly
            -script                | something else
            """)
    void an_argument_jk_sets_is_refused_with_the_key_that_says_it(String arg, String instead) {
        for (String table : List.of("[java.kotlinc]", "[java.kotlinc.test]")) {
            assertThatThrownBy(() -> parse(table + "\nargs = [\"-progressive\", \"" + arg + "\"]\n"))
                    .hasMessageContaining(table + " args does not take `" + KotlincArgs.name(arg) + "`")
                    .hasMessageContaining(instead);
        }
    }

    @Test
    void what_is_no_argument_and_no_key_is_refused() {
        assertThatThrownBy(() -> parse("[java.kotlinc]\nargs = [\"@args.txt\"]\n"))
                .hasMessageContaining("write the arguments themselves");
        assertThatThrownBy(() -> parse("[java.kotlinc]\nargs = [\"opt-in=a.B\"]\n"))
                .hasMessageContaining("`opt-in=a.B` is no kotlinc argument");
        assertThatThrownBy(() -> parse("[java.kotlinc]\nopt-in = [\"a.B\"]\n")).hasMessageContaining("opt-in");
        assertThatThrownBy(() -> parse("[java.kotlinc.test]\ntest = {}\n")).hasMessageContaining("test");
    }

    @Test
    void a_profile_has_its_own() {
        Profile ci = JkBuildParser.parse(
                        JkBuildParserFixtures.PROJECT + "\n[profiles.ci.java]\nkotlinc = [\"-Werror\"]\n")
                .profiles()
                .byName()
                .get("ci");
        assertThat(Objects.requireNonNull(ci).kotlincArgs()).containsExactly("-Werror");
        assertThatThrownBy(() -> parse("[profiles.ci.java]\nkotlinc = [\"-d\", \"x\"]\n"))
                .hasMessageContaining("does not take `-d`");
    }
}
