// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

class JavacLevelTest {

    @Test
    void the_level_is_release_unless_the_arguments_export_a_system_module() {
        assertThat(JavacLevel.options(17, List.of())).containsExactly("--release", "17");
        assertThat(JavacLevel.options(17, List.of("-parameters", "--add-exports", "my.mod/my.pkg=ALL-UNNAMED")))
                .containsExactly("--release", "17");
        assertThat(JavacLevel.options(
                        17, List.of("--add-exports", "jdk.javadoc/jdk.javadoc.internal.tool=ALL-UNNAMED")))
                .containsExactly("-source", "17", "-target", "17", "-Xlint:-options");
        assertThat(JavacLevel.options(21, List.of("--add-reads=java.base=ALL-UNNAMED")))
                .containsExactly("-source", "21", "-target", "21", "-Xlint:-options");
        assertThat(JavacLevel.options(0, List.of())).isEmpty();
    }

    /** The module-graph options of a compile, both spellings, in order; a dangling flag is dropped. */
    @Test
    void the_module_graph_options_are_lifted_out_of_the_arguments() {
        assertThat(JavacLevel.moduleGraphOptions(List.of(
                        "-parameters",
                        "--add-modules",
                        "jdk.javadoc",
                        "--add-exports",
                        "jdk.javadoc/jdk.javadoc.internal.tool=ALL-UNNAMED",
                        "--add-reads=my.mod=ALL-UNNAMED",
                        "-Xlint:all",
                        "--add-exports")))
                .containsExactly(
                        "--add-modules",
                        "jdk.javadoc",
                        "--add-exports",
                        "jdk.javadoc/jdk.javadoc.internal.tool=ALL-UNNAMED",
                        "--add-reads=my.mod=ALL-UNNAMED");
        assertThat(JavacLevel.moduleGraphOptions(List.of("-parameters"))).isEmpty();
    }

    @Test
    void a_dangling_add_exports_exports_nothing() {
        assertThat(JavacLevel.exportsSystemModule(List.of("--add-exports"))).isFalse();
        assertThat(JavacLevel.exportsSystemModule(List.of("--add-modules", "jdk.javadoc")))
                .isFalse();
    }

    /**
     * Against the build JDK ({@code [java.javac] source-target}): {@code -source N -target N} ahead of the
     * arguments, no {@code --release} beside them, and a versioned compile drops them for its own.
     */
    @Test
    void against_the_jdk_the_arguments_set_the_level() {
        List<String> args = JavacLevel.againstJdk(8, List.of("-parameters"));
        assertThat(args).containsExactly("-source", "8", "-target", "8", "-Xlint:-options", "-parameters");
        assertThat(JavacLevel.setsLevel(args)).isTrue();
        assertThat(JavacLevel.options(8, args)).isEmpty();
        assertThat(JavacLevel.againstJdk(8, args)).isEqualTo(args);
        assertThat(JavacLevel.withoutLevel(args)).containsExactly("-Xlint:-options", "-parameters");
        assertThat(JavacLevel.withoutLevel(List.of("--release=9", "-g"))).containsExactly("-g");
        assertThat(JavacLevel.options(8, List.of("-parameters"))).containsExactly("--release", "8");
    }
}
