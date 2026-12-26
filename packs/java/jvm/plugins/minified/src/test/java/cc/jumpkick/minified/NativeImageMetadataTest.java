// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.minified;

import static cc.jumpkick.minified.DynamicSurface.Kind.JNI_TYPE;
import static cc.jumpkick.minified.DynamicSurface.Kind.PROXY_INTERFACE;
import static cc.jumpkick.minified.DynamicSurface.Kind.REFLECTIVE_MEMBER;
import static cc.jumpkick.minified.DynamicSurface.Kind.REFLECTIVE_TYPE;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.minified.DynamicSurface.Entry;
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
        // The real unified shapes: proxies are reflection entries with a map-shaped type. A
        // resource is no class, so R8 needs no rule for it.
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
        assertThat(surface.entries()).hasSize(3);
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
        assertThat(NativeImageMetadata.isMetadataFile("META-INF/native-image/g/a/resource-config.json"))
                .isFalse();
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

    @Test
    void a_type_asking_for_named_fields_becomes_a_member_entry() {
        // The real shape, taken from micronaut-http-netty's reflect-config.json.
        String body = """
                [
                  {
                    "name":"io.netty.util.internal.shaded.org.jctools.queues.MpmcArrayQueueConsumerIndexField",
                    "fields":[{"name":"consumerIndex"}]
                  }
                ]
                """;

        DynamicSurface surface = NativeImageMetadata.parse(
                "META-INF/native-image/io.micronaut/http-netty/reflect-config.json", body, "library:http-netty");

        assertThat(surface.entries()).singleElement().satisfies(e -> {
            assertThat(e.kind()).isEqualTo(REFLECTIVE_MEMBER);
            assertThat(e.members()).containsExactly("f:consumerIndex");
            assertThat(e.origin()).isEqualTo("library:http-netty");
        });
        assertThat(KeepRuleEmitter.emit(surface)).contains("*** consumerIndex;").doesNotContain("consumerIndex(...)");
    }

    @Test
    void a_multi_interface_proxy_is_one_ordered_list_and_keeps_every_interface() {
        // A proxy is registered by its exact ordered interface list, the declaration's, not sorted.
        String body = """
                [{"interfaces":["com.acme.J","com.acme.I"]}]
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/proxy-config.json", body, "lib");

        assertThat(surface.of(PROXY_INTERFACE)).extracting(Entry::name).containsExactly("com.acme.J,com.acme.I");
        assertThat(KeepRuleEmitter.emit(surface))
                .contains("-keep interface com.acme.J { *; }")
                .contains("-keep interface com.acme.I { *; }");
    }

    @Test
    void jni_members_are_members_the_native_side_looks_up() {
        String body = """
                [{"name":"com.acme.Native","methods":[{"name":"callback"}]}]
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/jni-config.json", body, "lib");

        assertThat(surface.entries()).singleElement().satisfies(e -> {
            assertThat(e.kind()).isEqualTo(DynamicSurface.Kind.JNI_MEMBER);
            assertThat(e.members()).containsExactly("m:callback");
        });
        assertThat(KeepRuleEmitter.emit(surface)).contains("-keep class com.acme.Native { *** callback(...); }");
    }

    @Test
    void a_custom_target_constructor_class_keeps_its_constructors() {
        // The declared deserialization constructor's class is invoked reflectively, so R8 keeps it too.
        String body = """
                [{"name":"com.acme.S","customTargetConstructorClass":"com.acme.Base"}]
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/serialization-config.json", body, "lib");

        assertThat(surface.entries()).singleElement().satisfies(e -> {
            assertThat(e.kind()).isEqualTo(DynamicSurface.Kind.SERIALIZATION_TYPE);
            assertThat(e.members()).containsExactly("c:com.acme.Base");
        });
        assertThat(KeepRuleEmitter.emit(surface)).contains("-keepclassmembers class com.acme.Base { <init>(...); }");
    }

    @Test
    void serialization_members_still_register_the_type_for_serialization() {
        String body = """
                [{"name":"com.acme.S","fields":[{"name":"state"}]}]
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/serialization-config.json", body, "lib");

        assertThat(surface.of(DynamicSurface.Kind.SERIALIZATION_TYPE))
                .extracting(Entry::name)
                .containsExactly("com.acme.S");
    }

    @Test
    void array_and_primitive_names_never_reach_keep_rules_verbatim() {
        // `-keep class byte[]` is not ProGuard syntax and aborts R8. Reference arrays keep their
        // element class; primitives and primitive arrays need no keeping.
        String body = """
                [
                  {"name":"byte[]"},
                  {"name":"int"},
                  {"name":"[B"},
                  {"name":"[Ljava.lang.String;"},
                  {"name":"[[Lcom/acme/Grid;"},
                  {"name":"java.lang.Object[]"}
                ]
                """;

        DynamicSurface surface = NativeImageMetadata.parse("x/reflect-config.json", body, "library:acme");

        assertThat(KeepRuleEmitter.emit(surface))
                .contains("-keep class java.lang.String { *; }")
                .contains("-keep class com.acme.Grid { *; }")
                .contains("-keep class java.lang.Object { *; }")
                .doesNotContain("byte[]")
                .doesNotContain("[B")
                .doesNotContain("-keep class int");
    }
}
