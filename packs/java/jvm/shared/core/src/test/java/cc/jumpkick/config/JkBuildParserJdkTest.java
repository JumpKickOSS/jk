// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.JkBuildParserFixtures.PROJECT;
import static cc.jumpkick.config.JkBuildParserFixtures.graal;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.ToolchainSpec;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@code jdk} is a table, the one spelling of a project's JDK vendor and version:
 * {@code vendor} and {@code version} each optional, {@code version} a major, an exact build or a
 * floor within one major, {@code required} binding them; the string forms are retired.
 */
class JkBuildParserJdkTest {

    private static JkBuild parse(String jdkLine) {
        return JkBuildParser.parse(
                "name = \"widget\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n" + jdkLine + "\n");
    }

    @Test
    void a_vendor_and_major_is_a_suggestion() {
        JkBuild parsed = parse("jdk = { vendor = \"temurin\", version = \"25\" }");
        assertThat(parsed.project().jdk()).isEqualTo("temurin-25");
        assertThat(parsed.project().jdkMajor()).isEqualTo(25);
        assertThat(parsed.project().jdkSpec().requiredVendor()).isEmpty();
        // java falls back to the jdk major when not given explicitly.
        assertThat(parsed.project().javaRelease()).isEqualTo(25);
    }

    @Test
    void vendor_and_version_are_each_optional() {
        assertThat(parse("jdk = { vendor = \"corretto\" }").project().jdkSpec().suggestedVendor())
                .isEqualTo("corretto");
        assertThat(parse("jdk = { version = \"25\" }").project().jdkMajor()).isEqualTo(25);
        assertThat(parse("jdk = { version = 25 }").project().jdkMajor())
                .as("an integer major")
                .isEqualTo(25);
    }

    @Test
    void required_binds_the_vendor_and_the_version() {
        ToolchainSpec major = parse("jdk = { vendor = \"corretto\", version = \"21\", required = true }")
                .project()
                .jdkSpec();
        assertThat(major.requiredVendor()).isEqualTo("corretto");
        assertThat(major.requiredVersion()).as("that major, any patch").isEqualTo("21");
        ToolchainSpec exact = parse("jdk = { vendor = \"temurin\", version = \"25.0.4.1\", required = true }")
                .project()
                .jdkSpec();
        assertThat(exact.requiredVendor()).isEqualTo("temurin");
        assertThat(exact.requiredVersion()).isEqualTo("25.0.4.1");
        JkBuild floored = parse("jdk = { version = \">=25.0.5\", required = true }");
        assertThat(floored.project().jdkSpec().requiredVendor()).isEmpty();
        assertThat(floored.project().jdkSpec().requiredVersion()).isEqualTo(">=25.0.5");
        assertThat(floored.project().jdkMajor()).isEqualTo(25);
        assertThat(floored.project().jdk()).as("the resolver's projection").isEqualTo("25");
    }

    @Test
    void a_patch_floor_binds_only_with_required() {
        assertThatThrownBy(() -> parse("jdk = { version = \">=25.0.5\" }"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("add required = true");
    }

    @Test
    void a_jdk_that_is_not_a_table_is_refused_at_its_line(@TempDir Path dir) throws Exception {
        Path manifest = dir.resolve("jk.toml");
        Files.writeString(
                manifest,
                "name = \"widget\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n"
                        + "jdk = \"=corretto-21\"\n");
        assertThatThrownBy(() -> JkBuildParser.parse(manifest))
                .isInstanceOfSatisfying(JkBuildParseException.class, e -> {
                    assertThat(e.getMessage())
                            .contains("jdk must be a table: jdk = { vendor = \"…\", version = \"…\" }");
                    var at = Objects.requireNonNull(e.location());
                    assertThat(at.file()).endsWith("jk.toml");
                    assertThat(at.line()).isEqualTo(6);
                });
        assertThatThrownBy(() -> parse("jdk = 25"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("jdk must be a table");
    }

    @Test
    void an_exact_build_without_required_is_a_suggestion() {
        ToolchainSpec spec = parse("jdk = { vendor = \"temurin\", version = \"25.0.3\" }")
                .project()
                .jdkSpec();
        assertThat(spec.suggestedVersion()).isEqualTo("25.0.3");
        assertThat(spec.requiredVersion()).isEmpty();
    }

    @Test
    void a_range_across_majors_is_refused_and_points_at_java() {
        for (String v : new String[] {">=21", ">=21, <27", "[21,27)"}) {
            assertThatThrownBy(() -> parse("jdk = { version = \"" + v + "\" }"))
                    .as(v)
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("spans Java majors")
                    .hasMessageContaining("[java] version = N");
        }
        assertThatThrownBy(() -> parse("jdk = { version = \"lts\" }"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("must be a major");
    }

    @Test
    void an_unknown_key_is_refused() {
        assertThatThrownBy(() -> parse("jdk = { vendor = \"temurin\", pin = true }"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("not `pin`");
    }

    @Test
    void a_jdk_below_the_java_level_is_refused_and_above_is_allowed() {
        assertThatThrownBy(() -> parse("version = 25\njdk = { version = \"21\" }"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("below [java] version = 25");
        assertThat(parse("version = 21\njdk = { version = \"25\" }").project().javaRelease())
                .isEqualTo(21);
    }

    @Test
    void a_java_level_that_is_a_table_is_refused_and_points_at_jdk() {
        assertThatThrownBy(() -> parse("version = { vendor = 25 }"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("plain integer")
                .hasMessageContaining("jdk = {");
    }

    /** The jdk table's three keys and rules: a table suggests, {@code required} binds. */
    @Test
    void a_graal_table_pins_the_images_graalvm_apart_from_the_jdk() {
        assertThat(nativeGraal("{ vendor = \"graalvm-ce\", version = \"25\" }"))
                .isEqualTo(new ToolchainSpec("graalvm-ce", "25", "", ""));
        assertThat(nativeGraal("{ vendor = \"Mandrel\", version = \">=25.0.2\", required = true }"))
                .isEqualTo(new ToolchainSpec("", "", "mandrel", ">=25.0.2"));
        JkBuild unset = JkBuildParser.parse(PROJECT + "\n[java.native]\n");
        assertThat(unset.nativeConfigOpt().orElseThrow().graal()).isEqualTo(ToolchainSpec.NONE);
    }

    @Test
    void a_graal_table_is_refused_as_the_jdk_table_is_naming_its_own_keys() {
        for (String[] c : List.of(
                new String[] {"\"graalvm-25\"", "java.native.graal must be a table: graal = {"},
                new String[] {"{ vendor = \"graalvm\", pin = true }", "java.native.graal takes vendor"},
                new String[] {"{ version = \">=25\" }", "java.native.graal.version = \">=25\" spans Java majors"},
                new String[] {"{ version = \">=25.0.2\" }", "java.native.graal.version = \">=25.0.2\" is a patch floor"
                },
                new String[] {"{ vendor = \"25\" }", "java.native.graal.vendor = \"25\" must name a vendor"})) {
            assertThatThrownBy(() -> nativeGraal(c[0]))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining(c[1]);
        }
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + "\n[java.native]\ngraal-version = 25\n"))
                .hasMessageContaining("unknown key `graal-version`");
    }

    private static ToolchainSpec nativeGraal(String table) {
        return JkBuildParser.parse(graal(table)).nativeConfigOpt().orElseThrow().graal();
    }
}
