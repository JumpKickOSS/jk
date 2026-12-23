// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Session;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Variants;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Core {@code [java.variants]} resolution: dimension selection, overlay precedence, extra-src /
 * dependency folds, union lock deps, signing flatten + the secrets side channel.
 */
class VariantApplyTest {

    private static JkBuild parse(Path dir, String tail) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "app"
                version = "1.0.0"

                [java]
                group   = "com.example"
                version = 25

                [java.android]
                namespace   = "com.example.app"
                compile-sdk = 28
                min-sdk     = 24
                """ + tail);
        return JkBuildParser.parse(dir.resolve("jk.toml"));
    }

    @Test
    void default_build_type_is_debug_and_injected(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, "");
        JkBuild effective = VariantApply.applyDefaults(build, dir);
        PluginConfig config = effective.pluginConfig("android").orElseThrow();
        assertThat(config.string("build-type")).isEqualTo("debug");
    }

    @Test
    void release_overlay_wins_and_flattens_signing_with_secrets(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                [java.variants.build-type.release.android]
                application-id-suffix = ".rel"
                signing               = "release"

                [java.android.signing.release]
                store-file     = "/tmp/ks.jks"
                store-password = "env:TEST_STORE_PASSWORD"
                key-alias      = "upload"
                """);
        var applied = VariantApply.apply(
                build, dir, Variants.Selection.parse("release"), Map.of("TEST_STORE_PASSWORD", "s3cret"));
        PluginConfig config = applied.pluginConfig("android").orElseThrow();
        assertThat(config.string("build-type")).isEqualTo("release");
        assertThat(config.string("application-id-suffix")).isEqualTo(".rel");
        assertThat(config.string("signing.store-file")).isEqualTo("/tmp/ks.jks");
        assertThat(config.string("signing.key-alias")).isEqualTo("upload");
        // The secret never enters the config — it rides the side channel, resolved.
        assertThat(config.values()).doesNotContainKey("signing.store-password");
        assertThat(config.secrets()).containsExactly(Map.entry("signing.store-password", "s3cret"));
        // Groups never ride the flat config; the overlay's string REFERENCE legitimately does.
        assertThat(config.values().get("signing")).isEqualTo("release");
    }

    /**
     * A top-level {@code secret = true} key leaves the values for the plugin's own secrets, resolved
     * through {@code env:NAME} or as written, and a variant may overlay it.
     */
    @Test
    void a_top_level_secret_leaves_the_values_for_the_plugins_secrets(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "app"
                version = "1.0.0"

                [java]
                group   = "com.example"
                version = 25

                [java.jooq]
                jdbc-url      = "jdbc:postgresql://localhost:5432/app"
                jdbc-user     = "app"
                jdbc-password = "env:TEST_DB_PASSWORD"

                [java.variants.build-type.release.jooq]
                jdbc-password = "written-out"
                """);
        JkBuild build = JkBuildParser.parse(dir.resolve("jk.toml"));

        PluginConfig debug = VariantApply.apply(
                        build, dir, Variants.Selection.parse(""), Map.of("TEST_DB_PASSWORD", "s3cret"))
                .pluginConfig("jooq")
                .orElseThrow();
        assertThat(debug.values()).doesNotContainKey("jdbc-password").containsEntry("jdbc-user", "app");
        assertThat(debug.secrets()).containsExactly(Map.entry("jdbc-password", "s3cret"));
        assertThat(debug.toString()).doesNotContain("s3cret");

        PluginConfig release = VariantApply.apply(build, dir, Variants.Selection.parse("release"), Map.of())
                .pluginConfig("jooq")
                .orElseThrow();
        assertThat(release.values()).doesNotContainKey("jdbc-password");
        assertThat(release.secrets()).containsExactly(Map.entry("jdbc-password", "written-out"));
    }

    /**
     * An entry's secret string-map ({@code [generate.<name>] secret-env}) leaves each value for the
     * plugin's secrets under {@code <entry>.<key>.<variable>}, resolved through {@code env:NAME} or
     * as written; the entry keeps only each variable's secret key, so no token or describe sees it.
     */
    @Test
    void an_entrys_secret_map_leaves_its_values_for_the_plugins_secrets(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "app"
                version = "1.0.0"

                [java]
                group   = "com.example"
                version = 25

                [java.generate.api]
                tool       = "org.acme:gen:1.0"
                inputs     = ["api/openapi.yaml"]
                env        = { PROFILE = "ci" }
                secret-env = { DB_PASSWORD = "env:TEST_DB_PASSWORD", API_TOKEN = "written-out" }
                """);
        JkBuild build = JkBuildParser.parse(dir.resolve("jk.toml"));

        PluginConfig config = VariantApply.apply(
                        build, dir, Variants.Selection.parse(""), Map.of("TEST_DB_PASSWORD", "s3cret"))
                .pluginConfig("generator")
                .orElseThrow();
        Map<String, Object> api = config.entries().get("api");
        assertThat(api)
                .containsEntry("env", Map.of("PROFILE", "ci"))
                .containsEntry(
                        "secret-env",
                        Map.of(
                                "DB_PASSWORD", "api.secret-env.DB_PASSWORD",
                                "API_TOKEN", "api.secret-env.API_TOKEN"));
        assertThat(config.secrets())
                .containsOnly(
                        Map.entry("api.secret-env.DB_PASSWORD", "s3cret"),
                        Map.entry("api.secret-env.API_TOKEN", "written-out"));
        assertThat(config.toString()).doesNotContain("s3cret").doesNotContain("written-out");
        assertThat(build.pluginConfig("generator").orElseThrow().entries().get("api"))
                .as("the parsed manifest is not changed")
                .containsEntry("secret-env", Map.of("DB_PASSWORD", "env:TEST_DB_PASSWORD", "API_TOKEN", "written-out"));
    }

    @Test
    void custom_dimension_requires_a_selection_and_build_type_overlays_last(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                [java.variants.build-type.release.android]
                application-id-suffix = ".fromtype"

                [java.variants.tier.free.android]
                application-id-suffix = ".free"
                [java.variants.tier.paid.android]
                application-id-suffix = ".paid"
                """);
        assertThatThrownBy(() -> VariantApply.apply(build, dir, Variants.Selection.parse("release"), Map.of()))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("--variant tier=<value>");

        var applied = VariantApply.apply(build, dir, Variants.Selection.parse("release|tier=free"), Map.of());
        PluginConfig config = applied.pluginConfig("android").orElseThrow();
        assertThat(config.string("variant.tier")).isEqualTo("free");
        // Precedence: the build type overlays after custom dimensions.
        assertThat(config.string("application-id-suffix")).isEqualTo(".fromtype");
        // Bare-value convenience: one custom dimension, `--variant free` → *=free.
        var bare = VariantApply.apply(build, dir, Variants.Selection.parse("*=paid"), Map.of());
        assertThat(bare.pluginConfig("android").orElseThrow().string("variant.tier"))
                .isEqualTo("paid");
    }

    @Test
    void a_guard_run_takes_the_first_value_of_an_unselected_dimension(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                [java.variants.tier.paid.android]
                application-id-suffix = ".paid"
                [java.variants.tier.free.android]
                application-id-suffix = ".free"
                """);
        Variants.Selection none = Variants.Selection.parse("");
        assertThat(VariantApply.selectionError(build, none)).contains("--variant tier=<value>");
        Variants.Selection guard = VariantApply.selection("", Session.defaults().withLanesOnly(true));
        assertThat(VariantApply.selectionError(build, guard)).isNull();
        assertThat(VariantApply.apply(build, dir, guard, Map.of())
                        .pluginConfig("android")
                        .orElseThrow()
                        .string("variant.tier"))
                .as("declaration order, not alphabetical")
                .isEqualTo("paid");
        Variants.Selection chosen =
                VariantApply.selection("tier=free", Session.defaults().withLanesOnly(true));
        assertThat(VariantApply.apply(build, dir, chosen, Map.of())
                        .pluginConfig("android")
                        .orElseThrow()
                        .string("variant.tier"))
                .isEqualTo("free");
        assertThat(VariantApply.selectionError(build, Variants.Selection.parse("tier=gold")))
                .contains("no value `gold`");
    }

    @Test
    void dimension_default_makes_selection_optional(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                [java.variants.tier]
                default = "free"
                [java.variants.tier.free.android]
                application-id-suffix = ".free"
                [java.variants.tier.paid.android]
                application-id-suffix = ".paid"
                """);
        JkBuild effective = VariantApply.applyDefaults(build, dir);
        PluginConfig config = effective.pluginConfig("android").orElseThrow();
        assertThat(config.string("variant.tier")).isEqualTo("free");
        assertThat(config.string("application-id-suffix")).isEqualTo(".free");
    }

    @Test
    void extra_src_and_dependency_overlays_fold_for_the_selected_value_only(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                [java.dependencies]
                shared = { group = "com.acme", name = "shared", version = "1.0.0" }

                [java.variants.tier.free]
                extra-src = ["src/free/java"]
                [java.variants.tier.free.dependencies]
                ads = { group = "com.acme", name = "ads", version = "2.0.0" }
                [java.variants.tier.paid]
                extra-src = ["src/paid/java"]
                [java.variants.tier.paid.dependencies]
                billing = { group = "com.acme", name = "billing", version = "3.0.0" }
                """);
        JkBuild free = VariantApply.apply(build, dir, Variants.Selection.parse("tier=free"), Map.of());
        assertThat(free.build().extraSrc()).containsExactly("src/free/java");
        assertThat(free.dependencies().of(Scope.MAIN)).extracting(d -> d.name()).containsExactly("shared", "ads");

        // The lock resolves the union: both values' deps, one lockfile for every variant.
        JkBuild union = Variants.unionDependencies(build);
        assertThat(union.dependencies().of(Scope.MAIN))
                .extracting(d -> d.name())
                .containsExactly("shared", "ads", "billing");
        // Union is idempotent (lock paths may fold more than once).
        assertThat(Variants.unionDependencies(union).dependencies().of(Scope.MAIN))
                .hasSameSizeAs(union.dependencies().of(Scope.MAIN));
    }

    @Test
    void conflicting_versions_across_values_fail_the_union_loudly(@TempDir Path dir) throws Exception {
        // The resolver settles duplicate roots to the higher version, so a silent union would build
        // the "losing" value against the other value's version — fail at lock time instead.
        JkBuild build = parse(dir, """
                [java.variants.tier.free.dependencies]
                commons-lang3 = { group = "org.apache.commons", name = "commons-lang3", version = "=3.12.0" }
                [java.variants.tier.paid.dependencies]
                commons-lang3 = { group = "org.apache.commons", name = "commons-lang3", version = "=3.18.0" }
                """);
        org.assertj.core.api.Assertions.assertThatThrownBy(() -> Variants.unionDependencies(build))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("[java.variants.tier.free]")
                .hasMessageContaining("[java.variants.tier.paid]")
                .hasMessageContaining("=3.12.0")
                .hasMessageContaining("=3.18.0");
    }

    @Test
    void selection_naming_an_undeclared_dimension_is_ignored(@TempDir Path dir) throws Exception {
        // Workspace-wide selections: a module without the dimension applies only what it declares.
        JkBuild build = parse(dir, "");
        JkBuild effective = VariantApply.apply(build, dir, Variants.Selection.parse("contentType=demo"), Map.of());
        PluginConfig config = effective.pluginConfig("android").orElseThrow();
        assertThat(config.values()).doesNotContainKey("variant.contentType");
        assertThat(config.string("build-type")).isEqualTo("debug");
    }

    @Test
    void unknown_build_type_unknown_value_and_unset_env_fail_loudly(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                [java.variants.build-type.release.android]
                signing = "release"

                [java.variants.tier.free.android]
                application-id-suffix = ".free"

                [java.android.signing.release]
                store-file = "env:DEFINITELY_NOT_SET_ANYWHERE"
                key-alias  = "upload"
                """);
        assertThatThrownBy(
                        () -> VariantApply.apply(build, dir, Variants.Selection.parse("staging|tier=free"), Map.of()))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("staging");
        assertThatThrownBy(() -> VariantApply.apply(build, dir, Variants.Selection.parse("tier=premium"), Map.of()))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("premium");
        assertThatThrownBy(
                        () -> VariantApply.apply(build, dir, Variants.Selection.parse("release|tier=free"), Map.of()))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("DEFINITELY_NOT_SET_ANYWHERE");
        assertThat(VariantApply.envRefs(build)).contains("DEFINITELY_NOT_SET_ANYWHERE");
    }

    @Test
    void env_refs_name_what_env_declares_and_an_inheriting_module_asks_for_the_whole_shell() {
        JkBuild declares = JkBuildParser.parse("""
                name = "a"
                version = "1.0.0"

                [java]
                group = "ex"

                [env]
                require = ["MY_TOKEN_VALUE"]
                optional = ["FEATURE_X"]
                vars = [{ URL = "https://api.example/v1" }]
                """);
        JkBuild inherits = JkBuildParser.parse("""
                name = "b"
                version = "1.0.0"

                [java]
                group = "ex"

                [env]
                inherit = true
                """);

        assertThat(VariantApply.envRefs(declares)).containsExactlyInAnyOrder("MY_TOKEN_VALUE", "FEATURE_X");
        assertThat(VariantApply.envRefs(List.of(declares, inherits))).contains(VariantApply.WHOLE_SHELL);
    }

    @Test
    void debuggable_is_not_an_android_key(@TempDir Path dir) {
        assertThatThrownBy(() -> parse(dir, "debuggable = true\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("debuggable");
        assertThatThrownBy(() -> parse(dir, """
                [java.variants.build-type.release.android]
                debuggable = true
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("debuggable");
    }

    @Test
    void overlay_keys_validate_against_the_plugin_schema(@TempDir Path dir) {
        assertThatThrownBy(() -> parse(dir, """
                [java.variants.build-type.release.android]
                not-a-real-key = true
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("not-a-real-key");
        assertThatThrownBy(() -> parse(dir, """
                [java.variants.tier.free]
                mystery-section = { a = 1 }
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("mystery-section");
    }
}
