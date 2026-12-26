// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** The android and the minified plugin run one R8: {@code ${r8.version}}, which neither manifest writes out. */
class R8PinTest {

    private static final String R8 = "com.android.tools:r8";

    private static final String MINIFIED = "[java.application]\nmain = \"com.example.App\"\nminified = true\n";

    @Test
    void the_android_and_the_minified_plugin_run_the_one_pinned_r8() {
        assertThat(PluginContributions.stepDependencies(
                        project("[java.android]\nnamespace = \"com.example\"\ncompile-sdk = 36\nmin-sdk = 24\n"),
                        null,
                        Map.of()))
                .extracting(PluginContributions.StepDep::coordinateSpec)
                .contains(R8 + ":" + Interpolation.R8_VERSION);
        assertThat(minifiedR8("")).isEqualTo(Interpolation.R8_VERSION);
    }

    @Test
    void a_project_may_still_name_the_r8_its_minified_jar_is_shrunk_with() {
        assertThat(minifiedR8("\n[java.minified]\nr8-version = \"9.5.28\"\n")).isEqualTo("9.5.28");
    }

    private static String minifiedR8(String table) {
        return PluginContributions.packagerDependencies(project(MINIFIED + table), Path.of("."), Map.of()).stream()
                .filter(d -> R8.equals(d.module()))
                .findFirst()
                .orElseThrow()
                .version();
    }

    private static JkBuild project(String table) {
        return JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                """ + table);
    }
}
