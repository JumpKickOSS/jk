// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.extract.fixture.FixtureBytes;
import cc.jumpkick.guard.extract.fixture.Generics;
import cc.jumpkick.guard.extract.fixture.Sample;
import cc.jumpkick.guard.extract.fixture.Statics;
import cc.jumpkick.guard.extract.fixture.Varargs;
import cc.jumpkick.guard.extract.fixture.Versioned;
import cc.jumpkick.guard.facts.AnnotationFacts;
import cc.jumpkick.guard.facts.CallSite;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsFormat;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.facts.FieldFacts;
import cc.jumpkick.guard.facts.Fingerprints;
import cc.jumpkick.guard.facts.MethodFacts;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.Settled;
import cc.jumpkick.testing.ChildJvm;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.Opcodes;

class FactsExtractorTest {

    static byte[] classBytes(Class<?> c) throws IOException {
        return FixtureBytes.of(c);
    }

    static ClassFacts sample() throws IOException {
        return FactsExtractor.extract(classBytes(Sample.class));
    }

    @Test
    void a_repeatable_container_yields_the_container_and_each_nested_annotation() throws IOException {
        ClassFacts inner = FactsExtractor.extract(classBytes(Sample.Inner.class));
        List<String> names = new ArrayList<>();
        for (var a : inner.annotations()) names.add(a.typeName());
        assertThat(names)
                .contains(
                        "cc.jumpkick.guard.extract.fixture.Sample$Labels",
                        "cc.jumpkick.guard.extract.fixture.Sample$Label")
                .filteredOn(n -> n.endsWith("$Label"))
                .hasSize(2);
        List<String> values = new ArrayList<>();
        for (var a : inner.annotations()) if (a.typeName().endsWith("$Label")) values.addAll(a.value());
        assertThat(values).containsExactly("x", "y");
    }

    @Test
    void class_table_supers_interfaces_and_source() throws IOException {
        ClassFacts c = sample();
        assertThat(c.name()).isEqualTo("cc/jumpkick/guard/extract/fixture/Sample");
        assertThat(c.binaryName()).isEqualTo(Sample.class.getName());
        assertThat(c.packageName()).isEqualTo("cc.jumpkick.guard.extract.fixture");
        assertThat(c.superName()).isEqualTo("java/lang/Object");
        assertThat(c.interfaces()).containsExactly("java/util/function/Supplier");
        assertThat(c.sourceFile()).isEqualTo("Sample.java");
        assertThat(c.hasFlag(Opcodes.ACC_FINAL)).isTrue();
    }

    @Test
    void constants_are_the_owner_vocabulary_and_non_constants_are_not() throws IOException {
        Map<String, String> constants = new TreeMap<>();
        for (FieldFacts f : sample().fields())
            if (f.constantValue() != null) constants.put(f.name(), f.constantValue());
        assertThat(constants)
                .containsEntry("STEP", "compile-main")
                .containsEntry("LIMIT", "3")
                .containsEntry("NOT_PUBLIC", "hidden")
                .doesNotContainKey("field");
    }

    @Test
    void calls_carry_origin_line_and_the_literal_loaded_before_the_invoke() throws IOException {
        ClassFacts c = sample();
        MethodFacts get = c.methods().stream()
                .filter(m -> m.name().equals("get"))
                .findFirst()
                .orElseThrow();
        CallSite prop = get.calls().stream()
                .filter(s -> s.name().equals("getProperty"))
                .findFirst()
                .orElseThrow();
        assertThat(prop.owner()).isEqualTo("java/lang/System");
        assertThat(prop.count()).as("two getProperty calls dedupe to one site").isEqualTo(2);
        assertThat(prop.literalBefore()).isEqualTo("os.name");
        assertThat(prop.line()).isGreaterThan(0);
        CallSite lower = get.calls().stream()
                .filter(s -> s.name().equals("toLowerCase"))
                .findFirst()
                .orElseThrow();
        assertThat(lower.desc()).isEqualTo("(Ljava/util/Locale;)Ljava/lang/String;");
        assertThat(lower.literalBefore())
                .as("a field ref between the literal and the invoke clears the peephole")
                .isNull();
        MethodFacts digest = c.methods().stream()
                .filter(m -> m.name().equals("digest"))
                .findFirst()
                .orElseThrow();
        assertThat(digest.calls()).singleElement().satisfies(s -> {
            assertThat(s.target())
                    .isEqualTo(
                            "java.security.MessageDigest#getInstance(Ljava/lang/String;)Ljava/security/MessageDigest;");
            assertThat(s.literalBefore()).isEqualTo("SHA-256");
        });
    }

    @Test
    void a_literal_before_a_varargs_array_stays_in_the_invokes_window() throws IOException {
        ClassFacts c = FactsExtractor.extract(classBytes(Varargs.class));
        CallSite request = c.methods().stream()
                .filter(m -> m.name().equals("call"))
                .flatMap(m -> m.calls().stream())
                .filter(s -> s.name().equals("request"))
                .findFirst()
                .orElseThrow();
        assertThat(request.literals()).containsExactly("/orders/{id}");
    }

    @Test
    void a_field_read_between_a_literal_and_its_invoke_keeps_it_in_the_window_and_a_write_ends_it() throws IOException {
        ClassFacts c = FactsExtractor.extract(classBytes(Varargs.class));
        CallSite read = c.methods().stream()
                .filter(m -> m.name().equals("callWithAField"))
                .flatMap(m -> m.calls().stream())
                .filter(s -> s.name().equals("id"))
                .findFirst()
                .orElseThrow();
        assertThat(read.literals()).containsExactly("/orders/{id}");
        assertThat(read.literalBefore())
                .as("the peephole still wants the literal right before")
                .isNull();
        CallSite written = c.methods().stream()
                .filter(m -> m.name().equals("afterAWrite"))
                .flatMap(m -> m.calls().stream())
                .filter(s -> s.name().equals("request"))
                .findFirst()
                .orElseThrow();
        assertThat(written.literals()).isEmpty();
    }

    private static CallSite requestIn(String method) throws IOException {
        return FactsExtractor.extract(classBytes(Varargs.class)).methods().stream()
                .filter(m -> m.name().equals(method))
                .flatMap(m -> m.calls().stream())
                .filter(s -> s.name().equals("request"))
                .findFirst()
                .orElseThrow();
    }

    @Test
    void the_window_ends_where_control_does_not_fall_through_and_joins_where_branches_meet() throws IOException {
        assertThat(requestIn("afterABranch").literals())
                .as("the literal is returned on the other branch")
                .isEmpty();
        assertThat(requestIn("eitherArm").literals()).containsExactlyInAnyOrder("/orders/a", "/orders/b");
    }

    @Test
    void a_concatenations_constant_parts_are_in_the_window() throws IOException {
        assertThat(requestIn("concatenated").literals()).containsExactly("/orders/", "/lines");
    }

    @Test
    void type_arguments_of_generic_signatures_are_type_references() throws IOException {
        String p = "cc/jumpkick/guard/extract/fixture/Generics$";
        ClassFacts c = FactsExtractor.extract(classBytes(Generics.class));
        assertThat(c.typeRefs())
                .as("class, field, method and local variable signatures, and an inner class of a generic")
                .contains(
                        p + "Bound",
                        p + "Supplied",
                        p + "FieldArg",
                        p + "ParamArg",
                        p + "ReturnArg",
                        p + "LocalArg",
                        p + "InnerArg",
                        p + "Outer$Inner");
        ClassFacts component = FactsExtractor.extract(classBytes(Generics.Component.class));
        assertThat(component.typeRefs())
                .as("an annotation only the record component keeps")
                .contains(p + "OnComponent", p + "ComponentArg");
    }

    @Test
    void branches_count_conditions_switch_arms_and_handlers() throws IOException {
        MethodFacts m = sample().methods().stream()
                .filter(x -> x.name().equals("branches"))
                .findFirst()
                .orElseThrow();
        // if (1) + switch arms (2 cases + default, table or lookup) + catch (1)
        assertThat(m.branches()).isBetween(4, 6);
        assertThat(m.parameterCount()).isEqualTo(1);
    }

    @Test
    void annotations_are_recorded_where_the_class_file_keeps_them() throws IOException {
        ClassFacts c = sample();
        // @SuppressWarnings is SOURCE retention: invisible by construction.
        assertThat(c.annotations()).isEmpty();
        assertThat(c.fields().stream()
                        .filter(f -> f.name().equals("field"))
                        .findFirst()
                        .orElseThrow()
                        .annotations())
                .singleElement()
                .satisfies(a -> {
                    assertThat(a.typeName()).isEqualTo("java.lang.Deprecated");
                    assertThat(a.runtimeVisible()).isTrue();
                });
        MethodFacts ctor = c.methods().stream()
                .filter(m -> m.name().equals("<init>"))
                .findFirst()
                .orElseThrow();
        assertThat(ctor.parameterAnnotations()).hasSize(1);
        assertThat(ctor.parameterAnnotations().get(0))
                .singleElement()
                .extracting(a -> a.typeName())
                .isEqualTo(Sample.Marked.class.getName());
    }

    @Test
    void a_reference_to_an_own_method_is_a_call_and_an_own_lambda_body_is_not() throws IOException {
        ClassFacts c = sample();
        MethodFacts own = c.methods().stream()
                .filter(m -> m.name().equals("ownReference"))
                .findFirst()
                .orElseThrow();
        assertThat(own.calls()).anySatisfy(s -> assertThat(s.target()).startsWith(Sample.class.getName() + "#hidden"));
        MethodFacts lambda = c.methods().stream()
                .filter(m -> m.name().equals("lambda"))
                .findFirst()
                .orElseThrow();
        assertThat(lambda.calls()).noneSatisfy(s -> assertThat(s.target()).contains("#lambda$"));
        assertThat(FactsExtractor.lambdaBody("lambda$run$0")).isTrue();
        assertThat(FactsExtractor.lambdaBody("run$lambda$0")).isTrue();
        assertThat(FactsExtractor.lambdaBody("hidden")).isFalse();
    }

    @Test
    void method_references_inside_lambdas_are_calls_and_type_refs_feed_package_edges() throws IOException {
        ClassFacts c = sample();
        MethodFacts lambda = c.methods().stream()
                .filter(m -> m.name().startsWith("lambda$lambda$"))
                .findFirst()
                .orElseThrow();
        assertThat(lambda.calls()).anySatisfy(s -> assertThat(s.target()).startsWith("java.io.PrintStream#println"));
        assertThat(c.typeRefs())
                .contains(
                        "java/util/List",
                        "java/util/Locale",
                        "java/security/MessageDigest",
                        "java/lang/NumberFormatException");
        assertThat(Fingerprints.normalise("a.B#lambda$run$3()V")).isEqualTo("a.B#lambda$run$()V");
        assertThat(Fingerprints.normalise("a.B$1#run()V")).isEqualTo("a.B$#run()V");
    }

    @Test
    void a_primitive_array_annotation_value_is_recorded_element_wise() throws IOException {
        ClassFacts c = FactsExtractor.extract(classBytes(Versioned.class));
        AnnotationFacts meta = c.annotations().stream()
                .filter(a -> a.typeName().equals(Versioned.Meta.class.getName()))
                .findFirst()
                .orElseThrow();
        assertThat(meta.values().get("mv")).containsExactly("2", "1", "0");
        assertThat(meta.values().get("flags")).containsExactly("true", "false");
        assertThat(meta.values().get("d1")).containsExactly("a", "b");
        assertThat(meta.values().get("k")).containsExactly("1");
    }

    /**
     * A guard lane keys on the facts digest, so the digest is a function of the class bytes alone:
     * the same in a fresh JVM, whose identity hashes and {@code Set.copyOf} salt are its own
     * (an {@code int[]} annotation value read as {@code [I@3e36122f}, type refs written in
     * a per-JVM order).
     */
    @Test
    void the_facts_digest_is_the_same_in_a_fresh_jvm() throws Exception {
        String here = DigestInFreshJvm.digest();
        List<String> there = new ArrayList<>();
        for (int i = 0; i < 2; i++) {
            Path java = Path.of(System.getProperty("java.home"), "bin", Os.isWindows() ? "java.exe" : "java");
            Processes.Captured run = Processes.capture(
                    ChildJvm.plain(new ProcessBuilder(
                            java.toString(),
                            "-cp",
                            System.getProperty("java.class.path"),
                            DigestInFreshJvm.class.getName())),
                    Duration.ofSeconds(60));
            assertThat(run.exit()).as(run.output() + run.error()).isZero();
            there.add(run.output().strip());
        }
        assertThat(there).containsOnly(here);
    }

    /** Prints the facts digest of the fixture classes; run in a JVM of its own. */
    static final class DigestInFreshJvm {
        static String digest() throws IOException {
            Map<String, ClassFacts> classes = new HashMap<>();
            for (Class<?> c : List.of(Sample.class, Sample.Inner.class, Statics.class, Versioned.class)) {
                ClassFacts f = FactsExtractor.extract(classBytes(c));
                classes.put(f.name(), f);
            }
            return FactsFormat.digestOf(new FactsIndex(classes, Map.of(), ""));
        }

        public static void main(String[] args) throws IOException {
            System.out.println(digest());
        }
    }

    @Test
    void the_identity_digests_every_class_the_extractor_visits_with() {
        assertThat(Hashing.isHex(FactsExtractor.identity(), 64)).isTrue();
        assertThat(FactsExtractor.identity()).isEqualTo(FactsExtractor.identity());
        assertThat(Arrays.stream(FactsExtractor.class.getNestMembers()).map(Class::getName))
                .as("the anonymous visitors are nest members, so an edit to one moves the digest")
                .anyMatch(n -> n.matches(".*\\$\\d+$"));
    }

    @Test
    void a_jar_index_another_extractor_cached_is_not_read(@TempDir Path dir) throws IOException {
        Path jar = dir.resolve("api.jar");
        try (ZipOutputStream zip = new ZipOutputStream(Files.newOutputStream(jar))) {
            zip.putNextEntry(new ZipEntry("cc/jumpkick/guard/extract/fixture/Sample.class"));
            zip.write(classBytes(Sample.class));
            zip.closeEntry();
        }
        Path cache = Files.createDirectories(dir.resolve("cache"));
        Files.writeString(cache.resolve(Hashing.sha256Hex(jar) + ".idx"), "an index under the old key");

        FactsIndex index = JarFacts.of(jar, cache);
        assertThat(index.classes()).containsOnlyKeys(sample().name());
        assertThat(JarFacts.of(jar, cache).classes()).isEqualTo(index.classes());
    }

    /** Every lane compares with the same release: its jar is hashed once, and again when it changes. */
    @Test
    void a_jar_is_hashed_once_until_it_changes(@TempDir Path dir) throws IOException {
        Path jar = Files.writeString(dir.resolve("api.jar"), "one");
        Settled.aheadForTests(Duration.ofSeconds(10));
        try {
            int held = JarFacts.digestsHeld();
            assertThat(JarFacts.digest(jar)).isEqualTo(Hashing.sha256Hex(jar));
            assertThat(JarFacts.digestsHeld()).isEqualTo(held + 1);
            Files.writeString(jar, "another");
            assertThat(JarFacts.digest(jar)).isEqualTo(Hashing.sha256Hex(jar));
            assertThat(JarFacts.digestsHeld()).isEqualTo(held + 1);
        } finally {
            Settled.aheadForTests(null);
        }
    }

    @Test
    void the_binary_format_round_trips_and_its_digest_is_content_derived(@TempDir Path dir) throws IOException {
        ClassFacts s = sample();
        ClassFacts inner = FactsExtractor.extract(classBytes(Sample.Inner.class));
        FactsIndex idx = new FactsIndex(Map.of(s.name(), s, inner.name(), inner), Map.of("x.class", "1:2"), "");
        String digest = FactsFormat.digestOf(idx);
        FactsFormat.write(dir.resolve("g.idx"), idx.withStamps(idx.stamps(), digest));
        FactsIndex back = FactsFormat.read(dir.resolve("g.idx"));
        assertThat(back.classes()).isEqualTo(idx.classes());
        assertThat(back.stamps()).containsEntry("x.class", "1:2");
        assertThat(back.bodyDigest()).isEqualTo(digest);
        assertThat(FactsFormat.readHeader(dir.resolve("g.idx")))
                .get()
                .extracting(FactsFormat.Header::bodyDigest)
                .isEqualTo(digest);
        // Stamps are local bookkeeping; the digest is about the classes only.
        assertThat(FactsFormat.digestOf(idx.withStamps(Map.of("y.class", "9:9"), "")))
                .isEqualTo(digest);
    }

    @Test
    void a_static_field_carries_the_last_call_its_static_initializer_made_before_assigning_it() throws IOException {
        ClassFacts c = FactsExtractor.extract(classBytes(Statics.class));
        Map<String, String> init = new HashMap<>();
        for (FieldFacts f : c.fields()) init.put(f.name(), f.initializer());
        assertThat(init)
                .containsEntry("MUTABLE", "java/util/concurrent/ConcurrentHashMap#<init>")
                .containsEntry("FIXED", "java/util/List#of")
                .containsEntry("WRAPPED", "java/util/Collections#unmodifiableMap")
                .containsEntry("PATTERN", "java/util/regex/Pattern#compile")
                .containsEntry("CONSTANT", null)
                .containsEntry("ARRAY", null)
                .containsEntry("lazy", null);

        FactsIndex idx = new FactsIndex(Map.of(c.name(), c), Map.of(), "");
        assertThat(FactsFormat.read(new ByteArrayInputStream(FactsFormat.toBytes(idx)))
                        .classes()
                        .get(c.name()))
                .as("the initializer survives the index format")
                .isEqualTo(c);
    }
}
