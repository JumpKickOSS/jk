// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.surface;

import static cc.jumpkick.surface.DynamicSurface.Kind.JNI_TYPE;
import static cc.jumpkick.surface.DynamicSurface.Kind.PROXY_INTERFACE;
import static cc.jumpkick.surface.DynamicSurface.Kind.REFLECTIVE_TYPE;
import static cc.jumpkick.surface.DynamicSurface.Kind.RESOURCE;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.surface.DynamicSurface.Entry;
import org.junit.jupiter.api.Test;

/** Library-published Graal metadata becoming R8 keep rules, which is the point of the model. */
class NativeImageMetadataTest {

    @Test
    void an_all_declared_flag_keeps_the_whole_type() {
        String body = """
                [{"name":"com.acme.A","allDeclaredMethods":true,"methods":[{"name":"run"}]}]
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/reflect-config.json", body, "library:acme");

        assertThat(surface.of(REFLECTIVE_TYPE)).extracting(Entry::name).containsExactly("com.acme.A");
        assertThat(KeepRuleEmitter.emit(surface)).contains("-keep class com.acme.A { *; }");
    }

    @Test
    void the_unified_schema_reads_every_section() {
        // The real unified shapes: proxies are reflection entries with a map-shaped type, and
        // resources are a flat glob array.
        String body = """
                {
                  "reflection": [
                    {"type":"com.acme.R","allDeclaredMethods":true},
                    {"type":{"proxy":["com.acme.I","com.acme.J"]}}
                  ],
                  "jni": [{"type":"com.acme.N"}],
                  "resources": [{"glob":"config/*.yml"}]
                }
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/reachability-metadata.json", body, "library:acme");

        assertThat(surface.of(REFLECTIVE_TYPE)).extracting(Entry::name).containsExactly("com.acme.R");
        assertThat(surface.of(JNI_TYPE)).extracting(Entry::name).containsExactly("com.acme.N");
        // One entry per proxy declaration, carrying the whole ordered list.
        assertThat(surface.of(PROXY_INTERFACE)).extracting(Entry::name).containsExactly("com.acme.I,com.acme.J");
        assertThat(surface.of(RESOURCE)).extracting(Entry::name).containsExactly("config/*.yml");
    }

    @Test
    void the_legacy_reflection_proxies_section_is_still_read() {
        // Files jk emitted before  put proxies in a top-level "reflection-proxies" array
        // and resources under {"resources":{"includes":[...]}} — keep reading both.
        String body = """
                {
                  "reflection-proxies": [{"interfaces":["com.acme.I"]}],
                  "resources": {"includes":[{"glob":"config/*.yml"}]}
                }
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/reachability-metadata.json", body, "old");

        assertThat(surface.of(PROXY_INTERFACE)).extracting(Entry::name).containsExactly("com.acme.I");
        assertThat(surface.of(RESOURCE)).extracting(Entry::name).containsExactly("config/*.yml");
    }

    @Test
    void glob_to_regex_converts_exactly() {
        assertThat(NativeImageMetadata.globToRegex("secrets/**")).isEqualTo("\\Qsecrets/\\E.*");
        assertThat(NativeImageMetadata.globToRegex("config/*.yml")).isEqualTo("\\Qconfig/\\E[^/]*\\Q.yml\\E");
        assertThat(NativeImageMetadata.globToRegex("application.yml")).isEqualTo("\\Qapplication.yml\\E");
    }

    @Test
    void regex_to_glob_translates_only_the_faithful_forms() {
        assertThat(NativeImageMetadata.regexToGlob("\\Qapplication.yml\\E")).isEqualTo("application.yml");
        assertThat(NativeImageMetadata.regexToGlob("\\Qconfig/\\E.*")).isEqualTo("config/**");
        assertThat(NativeImageMetadata.regexToGlob("config/.*")).isEqualTo("config/**");
        assertThat(NativeImageMetadata.regexToGlob(".*")).isEqualTo("**");
        assertThat(NativeImageMetadata.regexToGlob(".*\\Q/app.yml\\E")).isEqualTo("**/app.yml");
        assertThat(NativeImageMetadata.regexToGlob("application\\.yml")).isEqualTo("application.yml");
        // A `.*` glued to a non-slash neighbour cannot become `**` (GraalVM requires ** to be a
        // whole level) and `*` would stop crossing directories — untranslatable.
        assertThat(NativeImageMetadata.regexToGlob("\\Qmessages\\E.*")).isNull();
        // A bare `.` matches any character; a quoted `*` has no glob escape; classes stay regex.
        assertThat(NativeImageMetadata.regexToGlob("application.yml")).isNull();
        assertThat(NativeImageMetadata.regexToGlob("\\Qweird*name\\E")).isNull();
        assertThat(NativeImageMetadata.regexToGlob("[abc]+")).isNull();
        assertThat(NativeImageMetadata.regexToGlob("\\d+")).isNull();
    }

    @Test
    void the_tracing_agent_writes_resources_as_a_bare_list() {
        // What `-agentlib:native-image-agent` actually produces, as opposed to the nested
        // {"resources": {"includes": [...]}} the split schema uses.
        String body = """
                {"reflection": [], "resources": [{"glob":"META-INF/micronaut"},{"glob":"application.properties"}]}
                """;

        assertThat(NativeImageMetadata.parse("x/reachability-metadata.json", body, "train")
                        .of(RESOURCE))
                .extracting(Entry::name)
                .containsExactly("META-INF/micronaut", "application.properties");
    }

    @Test
    void jni_and_serialization_files_map_to_their_own_kinds() {
        assertThat(NativeImageMetadata.parse("x/jni-config.json", "[{\"name\":\"com.acme.N\"}]", "lib")
                        .of(JNI_TYPE))
                .hasSize(1);
        assertThat(NativeImageMetadata.parse("x/serialization-config.json", "[{\"name\":\"com.acme.S\"}]", "lib")
                        .of(DynamicSurface.Kind.SERIALIZATION_TYPE))
                .hasSize(1);
    }

    @Test
    void the_serialization_wrapper_form_is_unwrapped() {
        // Newer tracing agents write a map root; the legacy form is a flat array.
        String body = """
                {
                  "types": [{"name":"com.acme.S"}],
                  "lambdaCapturingTypes": [{"name":"com.acme.L"}],
                  "proxies": [["com.acme.I","com.acme.J"]]
                }
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/serialization-config.json", body, "train");

        assertThat(surface.of(DynamicSurface.Kind.SERIALIZATION_TYPE))
                .extracting(Entry::name)
                .containsExactly("com.acme.L", "com.acme.S");
        assertThat(surface.of(PROXY_INTERFACE)).extracting(Entry::name).containsExactly("com.acme.I,com.acme.J");
    }

    @Test
    void a_malformed_file_is_skipped_rather_than_failing_the_build() {
        assertThat(NativeImageMetadata.parse("x/reflect-config.json", "{ not json", "lib")
                        .entries())
                .isEmpty();
    }

    @Test
    void only_known_metadata_files_are_read() {
        assertThat(NativeImageMetadata.isMetadataFile("META-INF/native-image/g/a/reflect-config.json"))
                .isTrue();
        assertThat(NativeImageMetadata.isMetadataFile("META-INF/native-image/g/a/reachability-metadata.json"))
                .isTrue();
        // native-image.properties carries build flags, not surface; it is not ours to interpret.
        assertThat(NativeImageMetadata.isMetadataFile("META-INF/native-image/g/a/native-image.properties"))
                .isFalse();
        assertThat(NativeImageMetadata.isMetadataFile("META-INF/other/reflect-config.json"))
                .isFalse();
        assertThat(NativeImageMetadata.isMetadataFile("META-INF/native-image/g/a/"))
                .isFalse();
    }

    @Test
    void an_entry_without_a_name_is_ignored() {
        assertThat(NativeImageMetadata.parse("x/reflect-config.json", "[{\"fields\":[{\"name\":\"f\"}]}]", "lib")
                        .entries())
                .isEmpty();
    }

    /**
     * This input is a third party's jar entry, so it is untrusted. The module's own recursive-descent
     * parser had no nesting cap and overflowed the stack on it — and {@code StackOverflowError} is an
     * {@link Error}, so the {@code catch (RuntimeException)} that makes a broken metadata file a
     * no-op did not catch it and the whole package step died. Reading through the one tree codec
     * means its depth cap applies here too.
     */
    @Test
    void a_deeply_nested_metadata_file_is_skipped_rather_than_overflowing_the_stack() {
        String body = "[".repeat(20_000) + "]".repeat(20_000);

        assertThat(NativeImageMetadata.parse("x/reflect-config.json", body, "lib")
                        .entries())
                .isEmpty();
    }
}
