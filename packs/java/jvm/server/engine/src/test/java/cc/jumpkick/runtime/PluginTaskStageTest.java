// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.run.BuildStage;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

/**
 * Plugin-task stage inference must agree with the edges {@link PlannerPlugin#pluginRequires} builds
 * — a plan the planner emits can never be one its own validator rejects. The Android task set is
 * the fixture because its manifest → res edge is what broke.
 */
class PluginTaskStageTest {

    /** Engine-declared task names and the stage each carries in a real module plan. */
    private static final Map<String, BuildStage> ENGINE_STAGES = Map.of(
            "parse-build", BuildStage.RESOLVE,
            "resolve-deps", BuildStage.RESOLVE,
            "ensure-jdk", BuildStage.RESOLVE,
            "build-logic-before-compile", BuildStage.GENERATE,
            "copy-resources", BuildStage.COMPILE,
            "build-logic-after-compile", BuildStage.COMPILE,
            "build-info", BuildStage.COMPILE,
            "module-services", BuildStage.COMPILE,
            "run-tests", BuildStage.TEST,
            "package-jar", BuildStage.PACKAGE);

    private static TaskDecl decl(
            String name, List<String> inputs, List<String> sources, List<String> testCp, @Nullable String stage) {
        return new TaskDecl(
                name, List.of(), inputs, List.of(), List.of(), List.of(), sources, List.of(), testCp, List.of(), null,
                stage, false, null);
    }

    /** The Android plugin's declared task set — the shape that regressed. */
    private static Map<String, TaskDecl> androidDecls() {
        Map<String, TaskDecl> m = new LinkedHashMap<>();
        m.put(
                "android-manifest",
                decl("android-manifest", List.of("project-files", "config"), List.of(), List.of(), null));
        m.put("android-res-deps", decl("android-res-deps", List.of("runtime-entries"), List.of(), List.of(), null));
        m.put(
                "android-res",
                decl(
                        "android-res",
                        List.of("project-files", "step:android-manifest", "step:android-res-deps"),
                        List.of("gen"),
                        List.of(),
                        null));
        m.put(
                "android-test-config",
                decl(
                        "android-test-config",
                        List.of("step:android-manifest", "step:android-res", "step:android-res-deps"),
                        List.of(),
                        List.of("cp"),
                        null));
        m.put("android-dex", decl("android-dex", List.of("classes", "config"), List.of(), List.of(), null));
        return m;
    }

    /** Every edge a plugin task declares must point at an equal-or-earlier stage. */
    private static void assertEdgesValidate(Map<String, TaskDecl> decls) {
        for (TaskDecl step : decls.values()) {
            BuildStage from = PlannerPlugin.pluginStage(step);
            for (String req : PlannerPlugin.pluginRequires(step, null, List.of(PlannerResources.CLASSES_WHOLE))) {
                BuildStage upstream = req.startsWith("plugin-")
                        ? PlannerPlugin.pluginStage(requireNonNull(decls.get(req.substring("plugin-".length()))))
                        : requireNonNull(ENGINE_STAGES.get(req), req);
                assertThat(from.mayRequire(upstream))
                        .as("plugin-%s (%s) requires %s (%s)", step.name(), from.wireName(), req, upstream.wireName())
                        .isTrue();
            }
        }
    }

    @Test
    void android_task_set_stages_agree_with_its_edges() {
        Map<String, TaskDecl> decls = androidDecls();

        // android-manifest runs in the pre-compile window (no classes input, no contributions),
        // so it is `generate` — not `compile` by name, which is what made android-res illegal.
        assertThat(PlannerPlugin.pluginStage(requireNonNull(decls.get("android-manifest"))))
                .isEqualTo(BuildStage.GENERATE);
        assertThat(PlannerPlugin.pluginStage(requireNonNull(decls.get("android-res-deps"))))
                .isEqualTo(BuildStage.GENERATE);
        assertThat(PlannerPlugin.pluginStage(requireNonNull(decls.get("android-res"))))
                .isEqualTo(BuildStage.GENERATE);
        assertThat(PlannerPlugin.pluginStage(requireNonNull(decls.get("android-test-config"))))
                .isEqualTo(BuildStage.TEST);
        assertThat(PlannerPlugin.pluginStage(requireNonNull(decls.get("android-dex"))))
                .isEqualTo(BuildStage.COMPILE);

        assertEdgesValidate(decls);
    }

    @Test
    void a_step_that_reads_the_classes_waits_for_every_writer_of_the_tree() {
        // [java.build-info] and module-services write into the classes tree after the compile; a step
        // keyed on the tree before they land is keyed on a tree the next build no longer sees, and
        // runs again there (Spring AOT beside build-info's git.properties).
        List<String> writers = PlannerResources.lastClassesWriters(true, true);
        TaskDecl aot = decl("spring-aot", List.of("classes", "config"), List.of(), List.of(), null);
        assertThat(PlannerPlugin.pluginRequires(aot, null, writers))
                .contains("build-info", "module-services")
                .doesNotContain(PlannerResources.CLASSES_WHOLE);
        TaskDecl testOnly = decl("test-agent", List.of("classes"), List.of(), List.of("cp"), null);
        assertThat(PlannerPlugin.pluginRequires(testOnly, null, writers)).contains("build-info", "module-services");
        assertThat(PlannerPlugin.pluginRequires(aot, null, PlannerResources.lastClassesWriters(false, false)))
                .as("with neither, the tree is whole after the compile")
                .contains(PlannerResources.CLASSES_WHOLE);
        Map<String, TaskDecl> decls = new LinkedHashMap<>();
        decls.put("spring-aot", aot);
        for (TaskDecl step : decls.values()) {
            BuildStage from = PlannerPlugin.pluginStage(step);
            for (String req : PlannerPlugin.pluginRequires(step, null, writers)) {
                assertThat(from.mayRequire(requireNonNull(ENGINE_STAGES.get(req), req)))
                        .isTrue();
            }
        }
    }

    @Test
    void run_tests_contributors_never_land_downstream_of_test() {
        // A test-classpath contributor that also emits classes is not `testOnly`, so it rides the
        // compile window — run-tests (TEST) still requires it, so it may not claim a later stage.
        TaskDecl step = new TaskDecl(
                "boot-testjars",
                List.of(),
                List.of("classes"),
                List.of(),
                List.of("out"),
                List.of(),
                List.of(),
                List.of(),
                List.of("cp"),
                List.of(),
                null,
                null,
                false,
                null);
        assertThat(PlannerPlugin.pluginStage(step)).isEqualTo(BuildStage.COMPILE);
        assertThat(BuildStage.TEST.mayRequire(PlannerPlugin.pluginStage(step))).isTrue();
    }

    @Test
    void declared_stage_may_sharpen_the_fold_within_the_window() {
        TaskDecl dex = decl("android-dex", List.of("classes", "config"), List.of(), List.of(), "package");
        assertThat(PlannerPlugin.pluginStage(dex)).isEqualTo(BuildStage.PACKAGE);
        assertThat(BuildStage.PACKAGE.mayRequire(BuildStage.COMPILE)).isTrue();
    }

    @Test
    void unknown_declared_stage_is_an_error_not_a_silent_other() {
        TaskDecl typo = decl("mystery", List.of("config"), List.of(), List.of(), "packge");
        assertThatThrownBy(() -> PlannerPlugin.pluginStage(typo))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("mystery")
                .hasMessageContaining("packge")
                .hasMessageContaining("`package`");
    }

    @Test
    void declared_stage_earlier_than_the_window_names_the_plugin_task() {
        TaskDecl bad = decl("late-codegen", List.of("classes"), List.of(), List.of(), "generate");
        assertThatThrownBy(() -> PlannerPlugin.pluginStage(bad))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("late-codegen")
                .hasMessageContaining("must be between `compile`");
    }

    @Test
    void declared_stage_after_test_is_rejected_for_a_test_classpath_contributor() {
        TaskDecl bad = decl("fixtures", List.of("config"), List.of(), List.of("cp"), "package");
        assertThatThrownBy(() -> PlannerPlugin.pluginStage(bad))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("fixtures")
                .hasMessageContaining("run-tests");
    }

    @Test
    void declared_stage_after_package_is_rejected_for_a_package_time_task() {
        // package-jar (PACKAGE) requires every packageTime() task unconditionally
        // (PackageSteps#packageRequires) — mirrors the run-tests/TEST case above for PACKAGE.
        TaskDecl bad = decl("dex-native", List.of("classes", "config"), List.of(), List.of(), "native");
        assertThatThrownBy(() -> PlannerPlugin.pluginStage(bad))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("dex-native")
                .hasMessageContaining("package");
    }

    @Test
    void package_time_task_may_declare_up_to_package_stage() {
        TaskDecl ok = decl("dex-native", List.of("classes", "config"), List.of(), List.of(), "package");
        assertThat(PlannerPlugin.pluginStage(ok)).isEqualTo(BuildStage.PACKAGE);
    }
}
