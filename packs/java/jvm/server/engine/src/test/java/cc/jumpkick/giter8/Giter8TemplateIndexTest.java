// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.giter8;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class Giter8TemplateIndexTest {

    @Test
    void scans_lang_framework_name_and_resolves(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "java", "none", "hello", "Hello app", "\"simple\"");
        writeTemplate(temp, "kotlin", "none", "hello", "Hello app", "\"simple\"");
        writeTemplate(temp, "java", "spring-boot", "hello", "Boot hello", "\"traditional\"");
        writeTemplate(temp, "groovy", "grails", "hello", "Grails hello", "\"custom\"");

        var list = Giter8TemplateIndex.picker(List.of(temp));
        assertThat(list.stream().map(TemplateSpec::id))
                .contains("java/hello", "kotlin/hello", "java/spring-boot/hello", "groovy/grails/hello");

        assertThat(Giter8TemplateIndex.resolve("hello", "java", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("java/hello");
        assertThat(Giter8TemplateIndex.resolve("hello", "kotlin", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("kotlin/hello");
        assertThat(Giter8TemplateIndex.resolve("spring-boot/hello", "java", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("java/spring-boot/hello");
        assertThat(Giter8TemplateIndex.resolve("grails/hello", "java", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("groovy/grails/hello");
        assertThat(Giter8TemplateIndex.resolve("java/spring-boot/hello", null, List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("java/spring-boot/hello");
    }

    @Test
    void source_clones_with_arbitrary_cache_keys_are_scanned(@TempDir Path temp) throws Exception {
        // [templates.sources] clones land under the cache root named by their cache key; a
        // non-GitHub host produces keys like this, which a name allowlist would have skipped.
        Path clone = temp.resolve("git.example_corp_starters_main");
        writeTemplate(clone, "java", "none", "corp-starter", "Corp starter", "\"traditional\"");

        assertThat(Giter8TemplateIndex.resolve("corp-starter", "java", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("java/corp-starter");
    }

    @Test
    void picker_is_sorted_by_id_and_disk_beats_plugins(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "kotlin", "none", "zeta", "Z", "\"traditional\"");
        writeTemplate(temp, "java", "spring-boot", "alpha", "A", "\"traditional\"");
        writeTemplate(temp, "java", "none", "midway", "M", "\"traditional\"");

        var ids = Giter8TemplateIndex.picker(List.of(temp)).stream()
                .map(TemplateSpec::id)
                .toList();
        assertThat(ids)
                .as("deterministic id order on every filesystem")
                .isSorted()
                .contains("java/midway", "java/spring-boot/alpha", "kotlin/zeta");
    }

    @Test
    void bare_name_resolves_across_languages_and_frameworks(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "kotlin", "none", "ktor-3", "Ktor", "\"traditional\"");
        writeTemplate(temp, "java", "spring-boot", "webmvc", "WebMVC", "\"traditional\"");
        writeTemplate(temp, "kotlin", "spring-boot", "webmvc", "WebMVC", "\"traditional\"");

        // Kotlin-only bare name, no --lang: must not be invisible behind a java default.
        assertThat(Giter8TemplateIndex.resolve("ktor-3", null, List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("kotlin/ktor-3");
        // Bare name under one framework, restricted by lang → unambiguous.
        assertThat(Giter8TemplateIndex.resolve("webmvc", "java", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("java/spring-boot/webmvc");
        assertThat(Giter8TemplateIndex.resolve("webmvc", "kotlin", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("kotlin/spring-boot/webmvc");
        // No lang: java is the default language, so the java template wins over kotlin's.
        assertThat(Giter8TemplateIndex.resolve("webmvc", null, List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("java/spring-boot/webmvc");
    }

    @Test
    void bare_name_under_two_frameworks_of_one_language_is_ambiguous(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "java", "spring-boot", "webapp", "Boot", "\"traditional\"");
        writeTemplate(temp, "java", "quarkus", "webapp", "Quarkus", "\"traditional\"");
        writeTemplate(temp, "kotlin", "spring-boot", "webapp", "Boot", "\"traditional\"");
        assertThatThrownBy(() -> Giter8TemplateIndex.resolve("webapp", null, List.of(temp)))
                .hasMessageContaining("ambiguous")
                .hasMessageContaining("java/quarkus/webapp")
                .hasMessageContaining("java/spring-boot/webapp")
                .hasMessageNotContaining("kotlin/");
        assertThatThrownBy(() -> Giter8TemplateIndex.resolve("webapp", "java", List.of(temp)))
                .hasMessageContaining("ambiguous");
        assertThat(Giter8TemplateIndex.resolve("webapp", "kotlin", List.of(temp)))
                .get()
                .extracting(TemplateSpec::id)
                .isEqualTo("kotlin/spring-boot/webapp");
    }

    @Test
    void bare_framework_name_lists_templates(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "java", "spring-boot", "hello", "h", "\"traditional\"");
        writeTemplate(temp, "java", "spring-boot", "webmvc", "w", "\"traditional\"");
        assertThatThrownBy(() -> Giter8TemplateIndex.resolve("spring-boot", "java", List.of(temp)))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("is a framework")
                .hasMessageContaining("hello")
                .hasMessageContaining("webmvc");
    }

    @Test
    void metadata_mismatch_is_skipped(@TempDir Path temp) throws Exception {
        Path g8 = temp.resolve("java/hello.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve(".jk-template.toml"), """
                language = "kotlin"
                name = "hello"
                description = "wrong lang"
                """);
        Files.writeString(g8.resolve("default.properties"), "name=x\n");
        var list = Giter8TemplateIndex.picker(List.of(temp));
        assertThat(list.stream().map(TemplateSpec::id)).doesNotContain("java/hello");
    }

    @Test
    void a_template_that_fails_lint_is_left_out_of_the_catalogue(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "java", "none", "linted-ok", "fine", "\"traditional\"");
        writeTemplate(temp, "java", "none", "linted-bad", "undeclared property", "\"traditional\"");
        Path bad = temp.resolve("java/linted-bad.g8");
        Files.writeString(bad.resolve("default.properties"), "name=x\nflavour=sweet\n");

        assertThat(JkTemplateToml.loadOrRefuse(bad)).isEmpty();
        Giter8TemplateIndex.invalidate();
        assertThat(Giter8TemplateIndex.picker(List.of(temp)).stream().map(TemplateSpec::id))
                .contains("java/linted-ok")
                .doesNotContain("java/linted-bad");
    }

    /** A template with no framework sits at {@code <lang>/<name>.g8}, and its id has no framework. */
    @Test
    void a_template_with_no_framework_sits_beside_the_framework_directories(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "java", "none", "cli", "plain", "\"traditional\"");
        writeTemplate(temp, "java", "spring-boot", "webapp", "boot", "\"traditional\"");
        assertThat(Files.isDirectory(temp.resolve("java/cli.g8"))).isTrue();
        Giter8TemplateIndex.invalidate();

        assertThat(Giter8TemplateIndex.picker(List.of(temp)).stream()
                        .filter(s -> TemplateSpec.SOURCE_CATALOG.equals(s.source()))
                        .map(TemplateSpec::id))
                .containsExactly("java/cli", "java/spring-boot/webapp");
        assertThat(Giter8TemplateIndex.resolve("java/cli", null, List.of(temp)))
                .hasValueSatisfying(s -> assertThat(s.framework()).isEqualTo(TemplateSpec.FRAMEWORK_NONE));
        assertThat(Giter8TemplateIndex.resolve("cli", "java", List.of(temp)).map(TemplateSpec::id))
                .contains("java/cli");
        assertThat(Giter8TemplateIndex.resolve("java/none/cli", null, List.of(temp))
                        .map(TemplateSpec::id))
                .contains("java/cli");
    }

    /**
     * {@code lang/name} names a language first, never a framework: a framework is not named after a
     * language, and {@code lang/name} finds that language's one framework template of the name when
     * it has none without a framework.
     */
    @Test
    void lang_slash_name_is_language_and_name(@TempDir Path temp) throws Exception {
        writeTemplate(temp, "java", "spring-boot", "storefront", "boot", "\"traditional\"");
        writeTemplate(temp, "kotlin", "none", "storefront", "plain kotlin", "\"traditional\"");
        writeTemplate(temp, "java", "kotlin", "trap", "a framework named after a language", "\"traditional\"");
        // A name no template the pack ships has (it ships java/ and kotlin/spring-boot/webapp).
        Giter8TemplateIndex.invalidate();

        assertThat(Giter8TemplateIndex.resolve("java/storefront", null, List.of(temp))
                        .map(TemplateSpec::id))
                .contains("java/spring-boot/storefront");
        assertThat(Giter8TemplateIndex.resolve("kotlin/storefront", null, List.of(temp))
                        .map(TemplateSpec::id))
                .contains("kotlin/storefront");
        assertThat(Giter8TemplateIndex.resolve("spring-boot/storefront", "kotlin", List.of(temp))
                        .map(TemplateSpec::id))
                .contains("java/spring-boot/storefront");
        assertThat(Giter8TemplateIndex.picker(List.of(temp)).stream().map(TemplateSpec::id))
                .noneMatch(id -> id.contains("trap"));
    }

    /** The layout before frameworks became optional, {@code <lang>/none/<name>.g8}, still reads. */
    @Test
    void a_none_directory_still_reads_as_no_framework(@TempDir Path temp) throws Exception {
        Path g8 = temp.resolve("java/none/cli.g8");
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve("default.properties"), "name=cli\n");
        Files.writeString(g8.resolve(".jk-template.toml"), """
                language = "java"
                framework = "none"
                name = "cli"
                description = "old spot"
                """);
        Giter8TemplateIndex.invalidate();
        assertThat(Giter8TemplateIndex.resolve("java/cli", null, List.of(temp)))
                .hasValueSatisfying(s -> assertThat(s.description()).isEqualTo("old spot"));
    }

    @Test
    void default_lang_prefers_java_then_kotlin_then_groovy_then_scala() {
        assertThat(Giter8ShortNames.defaultLang(List.of("groovy", "kotlin", "java")))
                .contains("java");
        assertThat(Giter8ShortNames.defaultLang(List.of("groovy", "kotlin"))).contains("kotlin");
        assertThat(Giter8ShortNames.defaultLang(List.of("scala", "groovy"))).contains("groovy");
        assertThat(Giter8ShortNames.defaultLang(List.of(" Scala "))).contains("scala");
        assertThat(Giter8ShortNames.defaultLang(List.of("clojure"))).isEmpty();
        assertThat(Giter8ShortNames.defaultLang(List.of())).isEmpty();
    }

    private static void writeTemplate(Path root, String lang, String fw, String name, String desc, String layouts)
            throws Exception {
        Path g8 = root.resolve(TemplateLayout.relativeDir(lang, fw, name));
        Files.createDirectories(g8.resolve("src/main/g8"));
        Files.writeString(g8.resolve(".jk-template.toml"), """
                language = "%s"
                framework = "%s"
                name = "%s"
                description = "%s"
                layouts = [%s]
                """.formatted(lang, fw, name, desc, layouts));
        Files.writeString(g8.resolve("default.properties"), "name=" + name + "\n");
        Files.writeString(g8.resolve("src/main/g8/jk.toml"), "name = \"$name$\"\n");
    }
}
