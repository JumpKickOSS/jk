// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * {@code [[contribute.command-dependency]]} exists so a command-only tool leaves the step-key
 * vocabulary: the build provisions and keys the step lane alone, while plugin commands receive
 * both lanes. Before the split, android's {@code adb} sat in the step lane, so upgrading the
 * installed platform-tools revision invalidated every android compile and package action that
 * never touched it.
 *
 * <p>The lane cases here run against the <em>shipped</em> android manifest — the one measured
 * defect — not a fixture shaped like it, so moving {@code adb} back to the step lane turns them
 * red.
 */
class CommandDependencyLaneTest {

    private static final Path ANDROID_MANIFEST =
            RepoRoot.file(CommandDependencyLaneTest.class, "plugins/android/jk-plugin.toml");

    private static final String ANDROID_PROJECT = """
            name = "hello"
            version = "0.1.0"

            [java]
            group = "com.example"
            version = 25

            [java.android]
            namespace = "com.example.hello"
            compile-sdk = 36
            min-sdk = 24
            """;

    /** The android manifest, parsed from source and installed the way the engine installs it. */
    private static JkBuild androidBuild() throws IOException {
        PluginDescriptor manifest =
                PluginDescriptors.parse(Files.readString(ANDROID_MANIFEST), ANDROID_MANIFEST.toString());
        PluginTableRegistry.putBuiltIn(manifest, null);
        return JkBuildParser.parse(ANDROID_PROJECT);
    }

    /**
     * The measured split: of android's seven tool artifacts, the two only commands read sit in
     * the command lane; the step lane keeps the five a step or packager reads — including
     * {@code bundletool} and {@code aapt2}, which commands borrow but steps own.
     */
    @Test
    void the_android_command_only_tools_sit_in_the_command_lane() throws Exception {
        JkBuild build = androidBuild();

        assertThat(PluginContributions.stepDependencies(build, null, Map.of()))
                .extracting(PluginContributions.StepDep::artifact)
                .containsExactlyInAnyOrder("aapt2", "r8", "manifest-merger", "android-jar", "bundletool");
        assertThat(PluginContributions.commandDependencies(build, null, Map.of()))
                .extracting(PluginContributions.StepDep::artifact)
                .containsExactlyInAnyOrder("adb", "sdk-root");
    }
}
