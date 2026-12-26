// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.NullnessConfig;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/** Under {@code [java.nullness]} Error Prone skips what a plugin step wrote, and nothing else. */
class GeneratedSourcesTest {

    private static final Path OUT = Path.of("/work/my app/target/jaxb");
    private static final String FLAG = "-XepExcludedPaths:";

    @Test
    void what_a_step_wrote_is_skipped_and_the_modules_own_sources_are_not() {
        Pattern skipped = pattern(GeneratedSources.unchecked(args(List.of()), List.of(OUT)));
        assertThat(skipped.matcher(OUT + "/com/example/Order.java").matches()).isTrue();
        assertThat(skipped.matcher("/work/my app/src/main/java/com/example/App.java")
                        .matches())
                .isFalse();
    }

    @Test
    void a_pattern_the_module_set_stays() {
        Pattern skipped = pattern(GeneratedSources.unchecked(args(List.of(FLAG + ".*/legacy/.*")), List.of(OUT)));
        assertThat(skipped.matcher("/work/my app/src/main/java/legacy/Old.java").matches())
                .isTrue();
        assertThat(skipped.matcher(OUT + "/Order.java").matches()).isTrue();
    }

    @Test
    void arguments_without_the_nullness_table_or_a_step_stay_as_they_are() {
        List<String> own = List.of("-parameters", "-Xplugin:ErrorProne -Xep:NullAway:ERROR");
        assertThat(GeneratedSources.unchecked(own, List.of(OUT))).isEqualTo(own);
        assertThat(GeneratedSources.unchecked(args(List.of()), List.of())).isEqualTo(args(List.of()));
    }

    private static List<String> args(List<String> options) {
        NullnessConfig table =
                new NullnessConfig(null, List.of(), false, NullnessConfig.Severity.ERROR, options, false);
        return Planner.javacOptions(
                List.of("-parameters"), table.fold(new JavacConfig(Map.of(), List.of()), "com.example"));
    }

    private static Pattern pattern(List<String> args) {
        String plugin =
                args.stream().filter(a -> a.startsWith("-Xplugin:")).findFirst().orElseThrow();
        List<String> flags = List.of(plugin.split(" ")).stream()
                .filter(o -> o.startsWith(FLAG))
                .toList();
        assertThat(flags).as("Error Prone keeps the last one alone").hasSize(1);
        return Pattern.compile(flags.getFirst().substring(FLAG.length()));
    }
}
