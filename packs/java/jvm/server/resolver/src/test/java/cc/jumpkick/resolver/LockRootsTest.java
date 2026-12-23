// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** The partition is data over the manifest: it needs no repository and no solver to be asserted. */
class LockRootsTest {

    private static final String MANIFEST = """
            name = "app"
            version = "1.0.0"

            [java]
            group = "com.example"

            [java.dependencies]
            core = { group = "com.foo", name = "core", version = "1.0" }
            mysql = { group = "com.foo", name = "mysql", version = "1.0", optional = true }

            [java.test-dependencies]
            truth = { group = "com.foo", name = "truth", version = "1.0" }

            [java.features]
            default = []
            db = { deps = ["mysql"] }
            """;

    @Test
    void declared_roots_land_in_their_graph_and_an_optional_waits_for_its_feature() throws Exception {
        JkBuild project = JkBuildParser.parse(MANIFEST);

        LockRoots.Declared plain = LockRoots.partition(project, List.of(), true);
        assertThat(plain.main().keySet()).containsExactly("com.foo:core:jar:");
        assertThat(plain.test().keySet()).containsExactly("com.foo:truth:jar:", TestEngines.LAUNCHER.packageKey());
        assertThat(plain.processor()).isEmpty();

        LockRoots.Declared withDb = LockRoots.partition(project, List.of("db"), true);
        assertThat(withDb.main().keySet()).containsExactly("com.foo:core:jar:", "com.foo:mysql:jar:");
    }

    /**
     * An optional dependency no feature names is the module's own, as a POM's {@code <optional>}
     * dependency is under Maven: it roots the module's graph like any other and only its
     * consumers leave it out.
     */
    @Test
    void an_optional_dependency_no_feature_names_roots_the_modules_own_graph() throws Exception {
        JkBuild project = JkBuildParser.parse("""
                name = "starter"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                core = { group = "com.foo", name = "core", version = "1.0" }
                mysql = { group = "com.foo", name = "mysql", version = "1.0", optional = true }
                """);

        LockRoots.Declared declared = LockRoots.partition(project, List.of(), true);

        assertThat(declared.main().keySet()).containsExactly("com.foo:core:jar:", "com.foo:mysql:jar:");
    }

    @Test
    void a_plugin_scoped_dependency_roots_no_solver_graph() throws Exception {
        // The plugin scope is written by the lock itself (a pinned plugin's SDK floor); a
        // dependency carrying it never reaches a solver, so the lock rows of that scope are the
        // floor alone.
        JkBuild project = JkBuildParser.parse(MANIFEST);
        Map<Scope, List<Dependency>> byScope =
                new LinkedHashMap<>(project.dependencies().byScope());
        byScope.put(
                Scope.PLUGIN, List.of(new Dependency("cc.jumpkick:jk-plugin-sdk", VersionSelector.parse("0.13.7"))));
        JkBuild withPlugin = project.withDependencies(new JkBuild.Dependencies(byScope));

        LockRoots.Declared declared = LockRoots.partition(withPlugin, List.of(), true);
        assertThat(LockRoots.SCOPES).doesNotContain(Scope.PLUGIN);
        assertThat(declared.main().keySet()).containsExactly("com.foo:core:jar:");
        assertThat(declared.test().keySet()).doesNotContain("cc.jumpkick:jk-plugin-sdk:jar:");
        assertThat(declared.processor()).isEmpty();
        assertThat(declared.split().declaredCount()).isEqualTo(3);
    }

    @Test
    void junit_jupiter_is_injected_only_when_the_user_declared_no_test_dependencies() throws Exception {
        JkBuild bare = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        LockRoots.Declared declared = LockRoots.partition(bare, List.of(), true);
        assertThat(declared.test().keySet())
                .containsExactly(TestEngines.LAUNCHER.packageKey(), TestEngines.JUPITER.packageKey());
        assertThat(declared.test().values())
                .allMatch(d -> "latest".equals(d.version().raw()));
    }

    @Test
    void a_declared_junit4_brings_the_vintage_engine_into_the_test_graph() throws Exception {
        JkBuild junit4 = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.test-dependencies]
                junit = { group = "junit", name = "junit", version = "4.13.2" }
                """);
        LockRoots.Declared declared = LockRoots.partition(junit4, List.of(), true);
        assertThat(declared.test().keySet())
                .containsExactly(
                        "junit:junit:jar:",
                        TestEngines.LAUNCHER.packageKey(),
                        TestEngines.JUNIT4.engine().packageKey());
        assertThat(requireNonNull(
                                declared.test().get(TestEngines.JUNIT4.engine().packageKey()))
                        .version()
                        .raw())
                .as("the engine rides the launcher's selector so both land on one Platform line")
                .isEqualTo(TestEngines.LAUNCHER.version().raw());
        assertThat(TestEngines.declaredTriggerPins(junit4)).containsExactly(Map.entry("junit:junit", "4.13.2"));

        JkBuild jupiterOnly = JkBuildParser.parse(MANIFEST);
        assertThat(LockRoots.partition(jupiterOnly, List.of(), true).test().keySet())
                .doesNotContain(TestEngines.JUNIT4.engine().packageKey());
        assertThat(TestEngines.declaredTriggerPins(jupiterOnly)).isEmpty();
    }

    @Test
    void the_injected_launcher_and_engines_follow_the_declared_jupiters_platform_line() throws Exception {
        JkBuild old = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.test-dependencies]
                junit-jupiter = { group = "org.junit.jupiter", name = "junit-jupiter", version = "5.9.0" }  # off the train: an old Jupiter line is the point of this fixture
                junit         = { group = "junit", name = "junit", version = "4.13.2" }
                """);
        LockRoots.Declared declared = LockRoots.partition(old, List.of(), true);
        assertThat(requireNonNull(declared.test().get(TestEngines.LAUNCHER.packageKey()))
                        .version()
                        .raw())
                .as("Jupiter 5.9.0 ships with Platform 1.9.0")
                .isEqualTo("1.9.0");
        assertThat(requireNonNull(
                                declared.test().get(TestEngines.JUNIT4.engine().packageKey()))
                        .version()
                        .raw())
                .as("Vintage shares Jupiter's own line")
                .isEqualTo("5.9.0");

        JkBuild caret = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.test-dependencies]
                junit-jupiter-api = { group = "org.junit.jupiter", name = "junit-jupiter-api", version = "^5.10" }
                """);
        assertThat(requireNonNull(LockRoots.partition(caret, List.of(), true)
                                .test()
                                .get(TestEngines.LAUNCHER.packageKey()))
                        .version()
                        .raw())
                .isEqualTo("^1.10");

        JkBuild six = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.test-dependencies]
                junit-jupiter = { group = "org.junit.jupiter", name = "junit-jupiter", version = "6.1.3" }
                """);
        assertThat(requireNonNull(
                                LockRoots.partition(six, List.of(), true).test().get(TestEngines.LAUNCHER.packageKey()))
                        .version()
                        .raw())
                .as("from Jupiter 6 the two share one number")
                .isEqualTo("6.1.3");
        assertThat(requireNonNull(LockRoots.partition(JkBuildParser.parse(MANIFEST), List.of(), true)
                                .test()
                                .get(TestEngines.LAUNCHER.packageKey()))
                        .version()
                        .raw())
                .as("no Jupiter declared: the launcher stays at latest")
                .isEqualTo("latest");
    }

    @Test
    void a_declared_vintage_engine_is_the_users_and_a_floating_junit4_pins_nothing() throws Exception {
        JkBuild own = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.test-dependencies]
                junit          = { group = "junit", name = "junit", version = "^4.12" }
                vintage-engine = { group = "org.junit.vintage", name = "junit-vintage-engine", version = "6.1.3" }
                """);
        LockRoots.Declared declared = LockRoots.partition(own, List.of(), true);
        assertThat(requireNonNull(
                                declared.test().get(TestEngines.JUNIT4.engine().packageKey()))
                        .version()
                        .raw())
                .isEqualTo("6.1.3");
        assertThat(TestEngines.declaredTriggerPins(own)).isEmpty();
    }

    @Test
    void a_junit4_pin_below_the_vintage_floor_is_refused_in_one_sentence() throws Exception {
        JkBuild junit3 = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.test-dependencies]
                junit = { group = "junit", name = "junit", version = "3.8.2" }
                """);
        assertThatThrownBy(() -> LockRoots.partition(junit3, List.of(), true))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessage("[java.test-dependencies] junit:junit 3.8.2 is too old for"
                        + " org.junit.vintage:junit-vintage-engine; raise it to 4.13.2");
    }

    @Test
    void a_platform_managed_junit4_row_is_not_judged_against_the_floor_and_pins_nothing() throws Exception {
        JkBuild managed = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.platform-dependencies]
                spring-boot-dependencies = "org.springframework.boot:spring-boot-dependencies:4.1.0"

                [java.test-dependencies]
                junit = "junit:junit"
                """);
        LockRoots.Declared declared = LockRoots.partition(managed, List.of(), true);
        assertThat(declared.test())
                .as("the Vintage engine is injected for the managed row")
                .containsKey(TestEngines.JUNIT4.engine().packageKey());
        assertThat(TestEngines.declaredTriggerPins(managed))
                .as("the BOM's version is the pin; the marker is not one")
                .isEmpty();
    }

    @Test
    void a_feature_naming_a_non_optional_dependency_is_refused_in_one_sentence() throws Exception {
        JkBuild project = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                core = { group = "com.foo", name = "core", version = "1.0" }

                [java.features]
                default = []
                fast = { deps = ["core"] }
                """);
        assertThatThrownBy(() -> LockRoots.partition(project, List.of("fast"), true))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessage(
                        "feature dependency 'core' is not optional; add `optional = true` to it in [java.dependencies]");
    }

    /**
     * A feature name the manifest declares nowhere is a workspace edge the merge dropped before the
     * solve — a sibling has no lock row — so the feature's other dependencies still enter and
     * nothing is refused.
     */
    @Test
    void a_feature_naming_a_dropped_workspace_edge_activates_the_rest() throws Exception {
        JkBuild written = JkBuildParser.parse("""
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                extra = { group = "com.foo", name = "extra", version = "1.0", optional = true }
                sibling = { path = "../sibling", optional = true }

                [java.test-dependencies]
                sibling-tests = { path = "../sibling-testkit", optional = true }

                [java.features]
                default = []
                noshade = { deps = ["sibling", "sibling-tests", "extra"] }
                """);
        // What the workspace merge hands the lock: the sibling edges gone, the feature unchanged.
        Map<Scope, List<Dependency>> kept = new LinkedHashMap<>();
        written.dependencies()
                .byScope()
                .forEach((scope, deps) ->
                        kept.put(scope, deps.stream().filter(d -> !d.isPath()).toList()));
        JkBuild project = written.withDependencies(new JkBuild.Dependencies(kept));
        LockRoots.Declared declared = LockRoots.partition(project, List.of("noshade"), true);
        assertThat(declared.main().values()).extracting(Dependency::module).containsExactly("com.foo:extra");
    }

    @Test
    void split_moves_file_dependencies_out_of_every_graph_once() {
        Dependency jar = new Dependency("com.foo:core", VersionSelector.parse("=1.0"));
        Dependency local = Dependency.file("thing", "com.local:thing", "1.0", "ab".repeat(32));
        LinkedHashMap<String, Dependency> main =
                new LinkedHashMap<>(Map.of(jar.packageKey(), jar, local.packageKey(), local));
        LinkedHashMap<String, Dependency> test = new LinkedHashMap<>(Map.of(local.packageKey(), local));

        LockRoots.Roots roots = new LockRoots.Declared(main, test, new LinkedHashMap<>()).split();

        assertThat(roots.main()).containsExactly(jar);
        assertThat(roots.test()).isEmpty();
        assertThat(roots.fileDeps()).containsExactly(local);
        assertThat(roots.declaredCount()).isEqualTo(2);
    }
}
