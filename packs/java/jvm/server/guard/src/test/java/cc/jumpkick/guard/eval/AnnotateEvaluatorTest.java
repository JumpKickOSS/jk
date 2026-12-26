// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.extract.FactsExtractor;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.extract.fixture.FixtureBytes;
import cc.jumpkick.guard.extract.fixture.Sample;
import cc.jumpkick.guard.extract.fixture.Tier;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Opcodes;

class AnnotateEvaluatorTest {

    private static final String FIXTURE = "cc.jumpkick.guard.extract.fixture";

    /** The fixture package (with its {@code @NullMarked} package-info) plus this test's package (without). */
    private static FactsIndex facts(Class<?>... classes) throws IOException {
        Map<String, ClassFacts> m = new LinkedHashMap<>();
        List<Class<?>> all = new ArrayList<>(List.of(classes));
        all.addAll(List.of(Sample.Hidden.class, Sample.Gone.class, Sample.Tagged.class, Sample.Marked.class));
        for (Class<?> c : all) {
            ClassFacts f = FactsExtractor.extract(FixtureBytes.of(c));
            m.put(f.name(), f);
        }
        String res = FIXTURE.replace('.', '/') + "/package-info.class";
        try (var in = Objects.requireNonNull(Sample.class.getClassLoader().getResourceAsStream(res), res)) {
            ClassFacts info = FactsExtractor.extract(in.readAllBytes());
            m.put(info.name(), info);
        }
        return new FactsIndex(m, Map.of(), "");
    }

    private static Evaluation run(Path dir, String body, FactsIndex idx, FactsIndex... testIdx) throws Exception {
        return evaluate(dir, "[guards.r]\nkind = \"annotate\"\nwhy = \"w\"\n" + body, "r", idx, testIdx);
    }

    /** Rule {@code id} of the rules file {@code rules}, evaluated over {@code idx}. */
    private static Evaluation evaluate(Path dir, String rules, String id, FactsIndex idx, FactsIndex... testIdx)
            throws Exception {
        return evaluate(dir, rules, id, true, idx, testIdx);
    }

    /** As above; {@code jspecify} puts {@code @NullMarked} on the module's classpath. */
    private static Evaluation evaluate(
            Path dir, String rules, String id, boolean jspecify, FactsIndex idx, FactsIndex... testIdx)
            throws Exception {
        return evaluate(dir, rules, id, jspecify, List.of(), idx, testIdx);
    }

    /** As above; {@code generated} is where the build put the sources it generated for the module. */
    private static Evaluation evaluate(
            Path dir,
            String rules,
            String id,
            boolean jspecify,
            List<Path> generated,
            FactsIndex idx,
            FactsIndex... testIdx)
            throws Exception {
        Files.writeString(dir.resolve(GuardsPresence.RULES_FILE), rules);
        LoadResult load = GuardRules.load(dir, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        Rule rule = load.rules().rule(id).orElseThrow();
        FactsIndex tests = testIdx.length == 0 ? null : testIdx[0];
        Path classpath = nullMarkedOnClasspath(dir);
        EvalContext ctx = new EvalContext(
                Lane.MODULE,
                dir,
                "m",
                dir.resolve("m"),
                List.of(dir.resolve("m")),
                () -> idx,
                () -> tests,
                () -> jspecify ? List.of(classpath) : List.of());
        FactsIndexing.Ensured main =
                new FactsIndexing.Ensured(dir.resolve("m.idx"), "m", 1, FactsIndexing.Ensured.Tier.FRESH);
        WorkspaceFacts facts =
                new WorkspaceFacts(Map.of(dir.resolve("m"), new WorkspaceFacts.Compiled(main, generated)));
        return Evaluators.forKind(rule.kind()).evaluate(rule, ctx.withWorkspace(facts));
    }

    /**
     * jspecify is compile-only here, so the annotation type is written as a class file the way a
     * library on the module's classpath would carry it: {@code @Retention(RUNTIME)}.
     */
    private static Path nullMarkedOnClasspath(Path dir) throws IOException {
        Path cp = dir.resolve("cp");
        Path file = cp.resolve("org/jspecify/annotations/NullMarked.class");
        if (Files.exists(file)) return cp;
        Files.createDirectories(file.getParent());
        ClassWriter cw = new ClassWriter(0);
        cw.visit(
                Opcodes.V17,
                Opcodes.ACC_PUBLIC | Opcodes.ACC_ANNOTATION | Opcodes.ACC_ABSTRACT | Opcodes.ACC_INTERFACE,
                "org/jspecify/annotations/NullMarked",
                null,
                "java/lang/Object",
                new String[] {"java/lang/annotation/Annotation"});
        AnnotationVisitor av = cw.visitAnnotation("Ljava/lang/annotation/Retention;", true);
        av.visitEnum("value", "Ljava/lang/annotation/RetentionPolicy;", "RUNTIME");
        av.visitEnd();
        cw.visitEnd();
        Files.write(file, cw.toByteArray());
        return cp;
    }

    @Test
    void forbid_on_field_sees_runtime_and_class_retention(@TempDir Path dir) throws Exception {
        FactsIndex idx = facts(Sample.class);
        Evaluation deprecated = run(dir, "forbid = \"java.lang.Deprecated\"\non = \"field\"\n", idx);
        assertThat(deprecated.outcome()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(deprecated.observations()).extracting(Observation::key).containsExactly(FIXTURE + ".Sample.field");
        assertThat(deprecated.observations().get(0).file())
                .isEqualTo("m/src/main/java/cc/jumpkick/guard/extract/fixture/Sample.java");
        Evaluation hidden = run(dir, "forbid = \"" + FIXTURE + ".Sample$Hidden\"\non = \"field\"\n", idx);
        assertThat(hidden.observations()).extracting(Observation::key).containsExactly(FIXTURE + ".Sample.count");
        assertThat(hidden.population()).containsEntry("elements", 5L);
    }

    @Test
    void a_source_retention_annotation_is_scanner_failed_not_clean(@TempDir Path dir) throws Exception {
        Evaluation e = run(dir, "forbid = \"" + FIXTURE + ".Sample$Gone\"\non = \"field\"\n", facts(Sample.class));
        assertThat(e.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
        assertThat(e.note()).contains("retention SOURCE");
        Evaluation unknown = run(dir, "forbid = \"com.acme.Nope\"\non = \"field\"\n", facts(Sample.class));
        assertThat(unknown.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
        assertThat(unknown.note()).contains("does not resolve");
    }

    @Test
    void require_on_method_and_parameter(@TempDir Path dir) throws Exception {
        FactsIndex idx = facts(Sample.class);
        Evaluation methods = run(dir, "require = \"" + FIXTURE + ".Sample$Hidden\"\non = \"method\"\n", idx);
        assertThat(methods.observations()).extracting(Observation::key).doesNotContain(FIXTURE + ".Sample#hidden()V");
        assertThat(methods.observations())
                .extracting(Observation::key)
                .contains(FIXTURE + ".Sample#get()Ljava/lang/String;");
        assertThat(methods.observations())
                .extracting(Observation::key)
                .noneMatch(k -> k.contains("<init>") || k.contains("lambda$"));
        Evaluation params = run(dir, "require = \"" + FIXTURE + ".Sample$Marked\"\non = \"parameter\"\n", idx);
        // the constructor's seed carries @Marked; branches(int x) does not
        assertThat(params.observations()).extracting(Observation::key).contains(FIXTURE + ".Sample#branches(I)I[0]");
        assertThat(params.observations())
                .extracting(Observation::key)
                .doesNotContain(FIXTURE + ".Sample#<init>(Ljava/lang/String;)V[0]");
    }

    @Test
    void require_on_package_reads_package_info_and_fires_for_a_package_without_one(@TempDir Path dir) throws Exception {
        FactsIndex idx = facts(Sample.class, Tier.class, AnnotateEvaluatorTest.class);
        Evaluation e = run(dir, "require = \"org.jspecify.annotations.NullMarked\"\non = \"package\"\n", idx);
        assertThat(e.population()).containsEntry("elements", 2L);
        assertThat(e.observations()).singleElement().satisfies(o -> {
            assertThat(o.key()).isEqualTo("cc.jumpkick.guard.eval");
            assertThat(o.detail()).contains("has no package-info.java");
        });
        Evaluation narrowed = run(
                dir,
                "require = \"org.jspecify.annotations.NullMarked\"\non = \"package\"\nmatching = { reside-in = \"..fixture..\" }\n",
                idx);
        assertThat(narrowed.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(narrowed.population()).containsEntry("elements", 1L);
    }

    @Test
    void a_require_whose_predicate_selects_nothing_passes_without_resolving_the_annotation(@TempDir Path dir)
            throws Exception {
        FactsIndex idx = facts(Sample.class, Tier.class);
        // The annotation is on no classpath here; with nothing in scope there is nothing to judge.
        Evaluation e = run(
                dir,
                "require = \"com.acme.Absent\"\non = \"package\"\nmatching = { reside-in = \"no.such.pkg..\" }\n",
                idx);
        assertThat(e.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(e.population()).containsEntry("elements", 0L);

        Evaluation inScope = run(dir, "require = \"com.acme.Absent\"\non = \"package\"\n", idx);
        assertThat(inScope.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
    }

    @Test
    void matching_with_value_and_allow(@TempDir Path dir) throws Exception {
        FactsIndex idx = facts(Sample.class, Sample.Inner.class, Tier.class);
        String tagged = "require = \"" + FIXTURE + ".Sample$Tagged\"\non = \"class\"\n";
        Evaluation cls = run(
                dir, tagged + "with-value = \"tier=gold\"\nmatching = { are = \"nested\", named = \"Inner\" }\n", idx);
        assertThat(cls.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(cls.population()).containsEntry("elements", 1L);
        Evaluation wrongValue = run(dir, tagged + "with-value = \"outer\"\nmatching = { named = \"Inner\" }\n", idx);
        assertThat(wrongValue.observations()).hasSize(1);
        assertThat(wrongValue.observations().get(0).detail()).contains("lacks @Tagged with outer");
        Evaluation source = run(dir, "require = \"java.lang.SuppressWarnings\"\non = \"class\"\n", idx);
        assertThat(source.outcome()).as("SuppressWarnings is SOURCE retention").isEqualTo(Outcome.SCANNER_FAILED);
        Evaluation allowed = run(
                dir,
                tagged + "matching = { are = [\"top-level\", \"!annotation\"] }\n[[guards.r.allow]]\nin = \"" + FIXTURE
                        + ".*\"\nreason = \"fixtures\"\n",
                idx);
        assertThat(allowed.outcome()).isEqualTo(Outcome.CLEAN);
        Evaluation stale = run(
                dir,
                "forbid = \"java.lang.Deprecated\"\non = \"class\"\n[[guards.r.allow]]\nin = \"" + FIXTURE
                        + ".Tier\"\nreason = \"gone\"\n",
                idx);
        assertThat(stale.outcome())
                .as("Tier is here and carries no @Deprecated")
                .isEqualTo(Outcome.STALE_ALLOW);
        Evaluation elsewhere = run(
                dir,
                "forbid = \"java.lang.Deprecated\"\non = \"class\"\n[[guards.r.allow]]\nin = \"com.acme.**\"\nreason = \"gone\"\n",
                idx);
        assertThat(elsewhere.outcome())
                .as("another module's exemption is not stale here")
                .isEqualTo(Outcome.CLEAN);
        Evaluation bad = run(dir, tagged + "matching = { colour = \"red\" }\n", idx);
        assertThat(bad.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
        assertThat(bad.note()).contains("unknown predicate `colour`");
    }

    @Test
    void test_class_reads_the_test_index(@TempDir Path dir) throws Exception {
        FactsIndex main = facts(Sample.class);
        FactsIndex tests = facts(AnnotateEvaluatorTest.class, Sample.class);
        Evaluation none = run(dir, "require = \"java.lang.Deprecated\"\non = \"test-class\"\n", main);
        assertThat(none.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(none.bites()).isFalse();
        Evaluation e = run(dir, "require = \"java.lang.Deprecated\"\non = \"test-class\"\n", main, tests);
        assertThat(e.population()).containsEntry("elements", 1L);
        assertThat(e.observations())
                .extracting(Observation::key)
                .containsExactly("cc.jumpkick.guard.eval.AnnotateEvaluatorTest");
    }

    @Test
    void test_class_sees_inherited_nested_only_and_specification_classes(@TempDir Path dir) throws Exception {
        FactsIndex main = index(compiled("a/Main", Opcodes.ACC_PUBLIC, "java/lang/Object", null));
        FactsIndex tests = testShapes();
        Evaluation e = run(dir, "require = \"java.lang.Deprecated\"\non = \"test-class\"\n", main, tests);
        assertThat(e.observations())
                .extracting(Observation::key)
                .containsExactlyInAnyOrder("a.Child", "a.Outer", "a.Outer$Inner", "a.Spec");
    }

    @Test
    void the_tests_predicate_is_the_same_rule(@TempDir Path dir) throws Exception {
        Evaluation e = run(
                dir,
                "require = \"java.lang.Deprecated\"\non = \"class\"\nmatching = { are = \"tests\" }\n",
                testShapes());
        assertThat(e.observations())
                .extracting(Observation::key)
                .containsExactlyInAnyOrder("a.Child", "a.Outer", "a.Outer$Inner", "a.Spec");
    }

    /**
     * An abstract base with the only test method, a child inheriting it, an outer class whose test
     * is in a nested class, a Spock specification with no annotation, and a helper.
     */
    private static FactsIndex testShapes() {
        return index(
                compiled(
                        "a/Base",
                        Opcodes.ACC_PUBLIC | Opcodes.ACC_ABSTRACT,
                        "java/lang/Object",
                        "Lorg/junit/jupiter/api/Test;"),
                compiled("a/Child", Opcodes.ACC_PUBLIC, "a/Base", null),
                compiled("a/Outer", Opcodes.ACC_PUBLIC, "java/lang/Object", null),
                compiled("a/Outer$Inner", Opcodes.ACC_PUBLIC, "java/lang/Object", "Lorg/junit/jupiter/api/Test;"),
                compiled("a/Spec", Opcodes.ACC_PUBLIC, "spock/lang/Specification", null),
                compiled("a/Helper", Opcodes.ACC_PUBLIC, "java/lang/Object", null));
    }

    /** Class {@code internal} with one method wearing {@code methodAnnotation}, when given. */
    private static ClassFacts compiled(
            String internal, int access, String superName, @Nullable String methodAnnotation) {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, access, internal, null, superName, null);
        var mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "m", "()V", null, null);
        if (methodAnnotation != null) mv.visitAnnotation(methodAnnotation, true).visitEnd();
        mv.visitEnd();
        cw.visitEnd();
        return FactsExtractor.extract(cw.toByteArray());
    }

    @Test
    void require_derives_its_instead(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve(GuardsPresence.RULES_FILE),
                "[guards.r]\nkind = \"annotate\"\nwhy = \"w\"\nrequire = \"org.jspecify.annotations.NullMarked\"\non = \"package\"\n");
        LoadResult load = GuardRules.load(dir, GuardsConfig.ABSENT);
        assertThat(load.rules().rule("r").orElseThrow().instead())
                .isEqualTo("annotate the package-info.java with @NullMarked");
    }

    /** A class {@code internal} as its compiler leaves it: the {@code SourceFile} attribute, and Kotlin's metadata. */
    private static ClassFacts compiledFrom(String internal, String sourceFile) {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, internal, null, "java/lang/Object", null);
        cw.visitSource(sourceFile, null);
        if (sourceFile.endsWith(".kt")) {
            cw.visitAnnotation("Lkotlin/Metadata;", true).visitEnd();
        }
        cw.visitEnd();
        return FactsExtractor.extract(cw.toByteArray());
    }

    /** {@code pkg}'s package-info, compiled from Java and carrying {@code @NullMarked}. */
    private static ClassFacts nullMarkedPackageInfo(String pkg) {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(
                Opcodes.V17,
                Opcodes.ACC_ABSTRACT | Opcodes.ACC_INTERFACE | Opcodes.ACC_SYNTHETIC,
                pkg + "/package-info",
                null,
                "java/lang/Object",
                null);
        cw.visitSource("package-info.java", null);
        cw.visitAnnotation("Lorg/jspecify/annotations/NullMarked;", true).visitEnd();
        cw.visitEnd();
        return FactsExtractor.extract(cw.toByteArray());
    }

    private static FactsIndex index(ClassFacts... classes) {
        Map<String, ClassFacts> m = new LinkedHashMap<>();
        for (ClassFacts c : classes) m.put(c.name(), c);
        return new FactsIndex(m, Map.of(), "");
    }

    @Test
    void source_language_reads_the_source_file_attribute(@TempDir Path dir) throws Exception {
        FactsIndex idx = index(
                compiledFrom("a/J", "J.java"),
                compiledFrom("a/K", "K.kt"),
                compiledFrom("a/S", "S.scala"),
                compiledFrom("a/G", "G.groovy"));
        String rule = "forbid = \"java.lang.Deprecated\"\non = \"class\"\n";
        for (String language : List.of("java", "kotlin", "scala", "groovy")) {
            Evaluation e = run(dir, rule + "matching = { source-language = \"" + language + "\" }\n", idx);
            assertThat(e.population()).as(language).containsEntry("elements", 1L);
        }
        Evaluation notJava = run(dir, rule + "matching = { source-language = \"!java\" }\n", idx);
        assertThat(notJava.population()).containsEntry("elements", 3L);
        Evaluation unknown = run(dir, rule + "matching = { source-language = \"cobol\" }\n", idx);
        assertThat(unknown.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
        assertThat(unknown.note()).contains("source-language = \"cobol\"").contains("java, kotlin, scala, groovy");
    }

    @Test
    void the_library_packs_null_marked_rule_judges_only_packages_with_a_java_class(@TempDir Path dir) throws Exception {
        String pack = Files.readString(RepoRoot.file(AnnotateEvaluatorTest.class, "../guards/library/jk-guards.toml"));
        String id = "null-marked-packages";

        FactsIndex otherLanguages = index(
                compiledFrom("com/acme/kotlin/Greeter", "Greeter.kt"),
                compiledFrom("com/acme/kotlin/GreeterKt", "Greeter.kt"),
                compiledFrom("com/acme/scala/Greeter", "Greeter.scala"),
                compiledFrom("com/acme/scala/Greeter$", "Greeter.scala"),
                compiledFrom("com/acme/groovy/Greeter", "Greeter.groovy"));
        Evaluation alone = evaluate(dir, pack, id, otherLanguages);
        assertThat(alone.outcome())
                .as("Kotlin, Scala and Groovy packages need no @NullMarked")
                .isEqualTo(Outcome.CLEAN);
        assertThat(alone.population()).containsEntry("elements", 0L);

        Evaluation java = evaluate(dir, pack, id, index(compiledFrom("com/acme/java/Greeter", "Greeter.java")));
        assertThat(java.observations()).singleElement().satisfies(o -> {
            assertThat(o.key()).isEqualTo("com.acme.java");
            assertThat(o.detail()).contains("has no package-info.java");
        });

        ClassFacts scala = compiledFrom("com/acme/mixed/Greeter", "Greeter.scala");
        ClassFacts javaBeside = compiledFrom("com/acme/mixed/Names", "Names.java");
        Evaluation mixed = evaluate(dir, pack, id, index(scala, javaBeside));
        assertThat(mixed.observations()).extracting(Observation::key).containsExactly("com.acme.mixed");
        Evaluation mixedMarked =
                evaluate(dir, pack, id, index(scala, javaBeside, nullMarkedPackageInfo("com/acme/mixed")));
        assertThat(mixedMarked.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(mixedMarked.population()).containsEntry("elements", 1L);
    }

    /**
     * A package a code generator writes (Avro, JAXB, jOOQ, DGS, protoc: a directory under the
     * module's {@code target/generated-sources} and none of its source roots) is not the user's to
     * mark, nor is one {@code [java.nullness] exclude} names; JAXB's own package-info does not bring it
     * back.
     */
    @Test
    void the_null_marked_rule_leaves_out_generated_and_nullness_excluded_packages(@TempDir Path dir) throws Exception {
        String pack = Files.readString(RepoRoot.file(AnnotateEvaluatorTest.class, "../guards/library/jk-guards.toml"));
        String id = "null-marked-packages";
        Path module = dir.resolve("m");
        // where jk's build puts them: the root's target, never the module's
        List<Path> generated =
                List.of(dir.resolve("target/m/generated-sources/avro"), dir.resolve("target/m/generated-sources/jaxb"));
        Files.createDirectories(generated.get(0).resolve("com/acme/events"));
        Files.createDirectories(generated.get(1).resolve("com/acme/order"));
        Files.createDirectories(module.resolve("src/main/java/com/acme/app"));
        Files.createDirectories(module.resolve("src/main/java/com/acme/legacy"));
        FactsIndex idx = index(
                compiledFrom("com/acme/events/Event", "Event.java"),
                compiledFrom("com/acme/order/Order", "Order.java"),
                compiledFrom("com/acme/order/package-info", "package-info.java"),
                compiledFrom("com/acme/legacy/Old", "Old.java"),
                compiledFrom("com/acme/app/App", "App.java"),
                nullMarkedPackageInfo("com/acme/app"));

        Evaluation before = evaluate(dir, pack, id, true, generated, idx);
        assertThat(before.observations())
                .as("without [java.nullness] exclude, the hand-written package is judged")
                .extracting(Observation::key)
                .containsExactly("com.acme.legacy");

        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "com.acme"

                [java.nullness]
                exclude = ["com.acme.legacy"]
                """);
        Evaluation after = evaluate(dir, pack, id, true, generated, idx);
        assertThat(after.outcome()).as(after.observations().toString()).isEqualTo(Outcome.CLEAN);
        assertThat(after.population()).containsEntry("elements", 1L);
    }

    /**
     * protoc writes its Java into the package of the hand-written Kotlin beside it: nothing there is
     * the user's to mark, and no JSpecify is needed to say so. One hand-written Java class is.
     */
    @Test
    void generated_java_beside_hand_written_kotlin_is_not_judged(@TempDir Path dir) throws Exception {
        String pack = Files.readString(RepoRoot.file(AnnotateEvaluatorTest.class, "../guards/library/jk-guards.toml"));
        String id = "null-marked-packages";
        Path written = Files.createDirectories(dir.resolve("m/src/main/java/com/acme/pb"));
        Files.writeString(written.resolve("Main.kt"), "package com.acme.pb");
        Path gen = dir.resolve("target/m/plugin/protoc/gen");
        Files.createDirectories(gen.resolve("com/acme/pb"));
        Files.writeString(gen.resolve("com/acme/pb/Messages.java"), "package com.acme.pb;");
        FactsIndex idx = index(
                compiledFrom("com/acme/pb/MainKt", "Main.kt"), compiledFrom("com/acme/pb/Messages", "Messages.java"));

        Evaluation e = evaluate(dir, pack, id, false, List.of(gen), idx);
        assertThat(e.outcome()).as(e.note()).isEqualTo(Outcome.CLEAN);

        Files.writeString(written.resolve("Names.java"), "package com.acme.pb;");
        FactsIndex mixed = index(
                compiledFrom("com/acme/pb/Messages", "Messages.java"), compiledFrom("com/acme/pb/Names", "Names.java"));
        assertThat(evaluate(dir, pack, id, true, List.of(gen), mixed).observations())
                .extracting(Observation::key)
                .containsExactly("com.acme.pb");
    }

    /**
     * A Kotlin, Groovy or Scala app carries no JSpecify; a package of Java in it that an allow
     * covers needs no annotation to resolve, and one that no allow covers names the fix.
     */
    @Test
    void an_allowed_package_needs_no_jspecify_and_an_unallowed_one_names_the_fix(@TempDir Path dir) throws Exception {
        String pack = Files.readString(RepoRoot.file(AnnotateEvaluatorTest.class, "../guards/library/jk-guards.toml"));
        String id = "null-marked-packages";
        Files.createDirectories(dir.resolve("m/src/main/java/com/acme/proto"));
        FactsIndex idx = index(
                compiledFrom("com/acme/app/Main", "Main.kt"), compiledFrom("com/acme/proto/Messages", "Messages.java"));
        String allowed =
                pack + "\n[[guards.null-marked-packages.allow]]\nin = \"com.acme.proto\"\nreason = \"protoc's\"\n";

        Evaluation e = evaluate(dir, allowed, id, false, idx);
        assertThat(e.outcome()).as(e.note()).isEqualTo(Outcome.CLEAN);

        Evaluation unallowed = evaluate(dir, pack, id, false, idx);
        assertThat(unallowed.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
        assertThat(unallowed.note()).contains("does not resolve", "[java.nullness]", "org.jspecify:jspecify");
    }

    @Test
    void package_patterns() {
        assertThat(ClassPredicates.packageMatches("..fixture..", "cc.jumpkick.guard.extract.fixture"))
                .isTrue();
        assertThat(ClassPredicates.packageMatches("..fixture..", "cc.jumpkick.guard.extract.fixture.deep"))
                .isTrue();
        assertThat(ClassPredicates.packageMatches("..fixture", "cc.jumpkick.guard.extract.fixture.deep"))
                .isFalse();
        assertThat(ClassPredicates.packageMatches("cc.jumpkick..", "cc.jumpkick"))
                .isTrue();
        assertThat(ClassPredicates.packageMatches("cc.jumpkick..", "org.cc.jumpkick"))
                .isFalse();
        assertThat(ClassPredicates.packageMatches("cc.jumpkick.guard.*", "cc.jumpkick.guard.eval"))
                .isTrue();
        assertThat(ClassPredicates.packageMatches("cc.jumpkick.guard", "cc.jumpkick.guard.eval"))
                .isFalse();
    }
}
