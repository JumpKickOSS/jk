// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.extract.FactsExtractor;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;

class TiersEvaluatorTest {

    private static final String MANIFEST = """
            name = "ws"
            version = "0.0.1"

            [java]
            group = "t"
            jdk = { version = "25" }
            [test.suites.slow]
            tags = ["slow"]

            [test.suites.e2e]
            tags = ["e2e"]
            """;

    /** A JUnit test class in package {@code p} whose one field has type {@code fieldType}, tagged as given. */
    private static ClassFacts testClass(String simple, String fieldType, String... tags) {
        return testClassFrom(simple, simple + ".java", fieldType, tags);
    }

    private static ClassFacts testClassFrom(String simple, String sourceFile, String fieldType, String... tags) {
        return classFacts(simple, sourceFile, Opcodes.ACC_PUBLIC, "java/lang/Object", true, fieldType, tags);
    }

    /** A class in package {@code p} extending {@code superName}, with one {@code @Test} method when {@code test}. */
    private static ClassFacts classFacts(
            String simple,
            String sourceFile,
            int access,
            String superName,
            boolean test,
            String fieldType,
            String... tags) {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, access, "p/" + simple, null, superName, null);
        cw.visitSource(sourceFile, null);
        for (String tag : tags) {
            AnnotationVisitor av = cw.visitAnnotation("Lorg/junit/jupiter/api/Tag;", true);
            av.visit("value", tag);
            av.visitEnd();
        }
        if (fieldType != null)
            cw.visitField(Opcodes.ACC_PRIVATE, "c", "L" + fieldType + ";", null, null)
                    .visitEnd();
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "runs", "()V", null, null);
        if (test) mv.visitAnnotation("Lorg/junit/jupiter/api/Test;", true).visitEnd();
        mv.visitCode();
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 1);
        mv.visitEnd();
        cw.visitEnd();
        return FactsExtractor.extract(cw.toByteArray());
    }

    private static FactsIndex index(ClassFacts... classes) {
        Map<String, ClassFacts> m = new LinkedHashMap<>();
        for (ClassFacts c : classes) m.put(c.name(), c);
        return new FactsIndex(m, Map.of(), "t");
    }

    private static void source(Path root, String suite, String simple) throws IOException {
        source(root, suite, "java", simple + ".java");
    }

    private static void source(Path root, String suite, String language, String file) throws IOException {
        Path f = root.resolve("m/src/" + suite + "/" + language + "/p/" + file);
        Files.createDirectories(f.getParent());
        Files.writeString(f, "package p; class " + file.substring(0, file.indexOf('.')) + " {}\n");
    }

    private static LoadResult load(Path root, String body) throws IOException {
        Files.writeString(root.resolve("jk.toml"), MANIFEST);
        Files.writeString(
                root.resolve(GuardsPresence.RULES_FILE), "[guards.r]\nkind = \"tiers\"\nwhy  = \"w\"\n" + body);
        return GuardRules.load(root, GuardsConfig.ABSENT);
    }

    private static Rule rule(Path root, String body) throws IOException {
        LoadResult load = load(root, body);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        return load.rules().rule("r").orElseThrow();
    }

    private static Evaluation eval(Path root, Rule rule, FactsIndex tests) throws Exception {
        EvalContext ctx = new EvalContext(
                Lane.MODULE,
                root,
                "m",
                root.resolve("m"),
                List.of(root.resolve("m")),
                () -> FactsIndex.EMPTY,
                () -> tests,
                List::of);
        return Evaluators.forKind(rule.kind()).evaluate(rule, ctx);
    }

    @Test
    void a_container_test_in_the_unit_suite_fires_and_the_same_class_under_integration_passes(@TempDir Path root)
            throws Exception {
        ClassFacts container = testClass("ContainerTest", "org/testcontainers/containers/GenericContainer");
        ClassFacts plain = testClass("PlainTest", "java/util/List");
        source(root, "test", "ContainerTest");
        source(root, "test", "PlainTest");
        Rule r = rule(root, "uses  = [\"org.testcontainers.**\"]\nsuite = \"integration\"\n");
        assertThat(Evaluators.laneOf(r)).isEqualTo(Lane.MODULE);
        assertThat(r.instead()).isEqualTo("move the class to src/integration/java");
        Evaluation e = eval(root, r, index(container, plain));
        assertThat(e.outcome()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(e.observations()).singleElement().satisfies(o -> {
            assertThat(o.key()).isEqualTo("p.ContainerTest");
            assertThat(o.file()).isEqualTo("m/src/test/java/p/ContainerTest.java");
            assertThat(o.detail())
                    .contains("uses org.testcontainers.containers.GenericContainer")
                    .contains("src/test")
                    .contains("src/integration");
        });
        assertThat(e.population()).containsEntry("test-classes", 2L);

        Files.delete(root.resolve("m/src/test/java/p/ContainerTest.java"));
        source(root, "integration", "ContainerTest");
        Evaluation moved = eval(root, r, index(container, plain));
        assertThat(moved.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(moved.population()).containsEntry("test-classes", 2L);
    }

    @Test
    void an_allow_entry_exempts_its_classes_and_one_that_matches_nothing_is_stale(@TempDir Path root) throws Exception {
        ClassFacts container = testClass("ContainerTest", "org/testcontainers/containers/GenericContainer");
        source(root, "e2e", "ContainerTest");
        String rule = "uses  = [\"org.testcontainers.**\"]\nsuite = \"integration\"\n";
        Evaluation allowed = eval(
                root,
                rule(root, rule + "allow = [{ in = \"p.**\", reason = \"the browser tier needs the database\" }]\n"),
                index(container));
        assertThat(allowed.outcome()).isEqualTo(Outcome.CLEAN);

        ClassFacts plain = testClass("PlainTest", "java/util/List");
        source(root, "test", "PlainTest");
        Evaluation stale = eval(
                root,
                rule(root, rule + "allow = [{ in = \"p.PlainTest\", reason = \"it no longer uses a container\" }]\n"),
                index(container, plain));
        assertThat(stale.outcome()).isEqualTo(Outcome.STALE_ALLOW);
    }

    @Test
    void a_site_names_the_source_root_that_holds_the_class(@TempDir Path root) throws Exception {
        ClassFacts kotlin = testClassFrom(
                "KtContainerTest", "KtContainerTest.kt", "org/testcontainers/containers/GenericContainer");
        source(root, "test", "kotlin", "KtContainerTest.kt");
        Rule r = rule(root, "uses  = [\"org.testcontainers.**\"]\nsuite = \"integration\"\n");
        Evaluation e = eval(root, r, index(kotlin));
        assertThat(e.observations()).singleElement().satisfies(o -> {
            assertThat(o.file()).isEqualTo("m/src/test/kotlin/p/KtContainerTest.kt");
            assertThat(o.detail()).contains("lives in src/test");
        });
    }

    @Test
    void a_slow_tagged_unit_test_must_live_in_the_named_suite_and_a_used_type_can_demand_a_tag(@TempDir Path root)
            throws Exception {
        ClassFacts slow = testClass("SlowTest", "java/util/List", "slow");
        ClassFacts quick = testClass("QuickTest", "java/util/List");
        source(root, "test", "SlowTest");
        source(root, "test", "QuickTest");
        Evaluation e = eval(root, rule(root, "tagged = [\"slow\"]\nsuite  = \"e2e\"\n"), index(slow, quick));
        assertThat(e.observations()).extracting(Observation::key).containsExactly("p.SlowTest");
        assertThat(e.observations().get(0).detail())
                .contains("is tagged \"slow\"")
                .contains("not src/e2e");

        ClassFacts spring = testClass("BootTest", "org/springframework/boot/test/context/SpringBootTest");
        ClassFacts tagged = testClass("TaggedBootTest", "org/springframework/boot/test/context/SpringBootTest", "slow");
        source(root, "test", "BootTest");
        source(root, "test", "TaggedBootTest");
        Rule byTag = rule(root, "uses = [\"org.springframework.boot.test.**\"]\ntag  = \"slow\"\n");
        assertThat(byTag.instead()).isEqualTo("add @Tag(\"slow\") to the class");
        Evaluation t = eval(root, byTag, index(spring, tagged, quick));
        assertThat(t.observations()).extracting(Observation::key).containsExactly("p.BootTest");
        assertThat(t.observations().get(0).detail()).contains("carries no @Tag(\"slow\")");
    }

    @Test
    void a_helper_must_live_in_the_suite_but_need_not_carry_the_tag(@TempDir Path root) throws Exception {
        ClassFacts helper = classFacts(
                "BootSupport",
                "BootSupport.java",
                Opcodes.ACC_PUBLIC,
                "java/lang/Object",
                false,
                "org/springframework/boot/test/context/SpringBootTest");
        source(root, "test", "BootSupport");
        Evaluation bySuite = eval(
                root, rule(root, "uses  = [\"org.springframework.boot.test.**\"]\nsuite = \"e2e\"\n"), index(helper));
        assertThat(bySuite.observations()).extracting(Observation::key).containsExactly("p.BootSupport");

        Evaluation byTag = eval(
                root, rule(root, "uses = [\"org.springframework.boot.test.**\"]\ntag  = \"slow\"\n"), index(helper));
        assertThat(byTag.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(byTag.population()).containsEntry("test-classes", 1L);
    }

    @Test
    void a_base_test_class_carries_the_tag_its_subclasses_inherit(@TempDir Path root) throws Exception {
        String boot = "org/springframework/boot/test/context/SpringBootTest";
        Rule byTag = rule(root, "uses = [\"org.springframework.boot.test.**\"]\ntag  = \"slow\"\n");
        ClassFacts untaggedBase = classFacts(
                "BootBase",
                "BootBase.java",
                Opcodes.ACC_PUBLIC | Opcodes.ACC_ABSTRACT,
                "java/lang/Object",
                false,
                boot);
        ClassFacts child = classFacts("ChildTest", "ChildTest.java", Opcodes.ACC_PUBLIC, "p/BootBase", true, boot);
        source(root, "test", "BootBase");
        source(root, "test", "ChildTest");
        assertThat(eval(root, byTag, index(untaggedBase, child)).observations())
                .extracting(Observation::key)
                .containsExactly("p.BootBase", "p.ChildTest");

        ClassFacts taggedBase = classFacts(
                "BootBase",
                "BootBase.java",
                Opcodes.ACC_PUBLIC | Opcodes.ACC_ABSTRACT,
                "java/lang/Object",
                false,
                boot,
                "slow");
        assertThat(eval(root, byTag, index(taggedBase, child)).outcome()).isEqualTo(Outcome.CLEAN);

        Evaluation bySuite =
                eval(root, rule(root, "tagged = [\"slow\"]\nsuite  = \"e2e\"\n"), index(taggedBase, child));
        assertThat(bySuite.observations()).extracting(Observation::key).containsExactly("p.BootBase", "p.ChildTest");
    }

    @Test
    void a_composed_annotation_carries_the_tag_it_is_meta_annotated_with(@TempDir Path root) throws Exception {
        String boot = "org/springframework/boot/test/context/SpringBootTest";
        ClassWriter aw = new ClassWriter(0);
        aw.visit(
                Opcodes.V17,
                Opcodes.ACC_PUBLIC | Opcodes.ACC_ANNOTATION | Opcodes.ACC_INTERFACE | Opcodes.ACC_ABSTRACT,
                "p/Slow",
                null,
                "java/lang/Object",
                new String[] {"java/lang/annotation/Annotation"});
        aw.visitSource("Slow.java", null);
        AnnotationVisitor tag = aw.visitAnnotation("Lorg/junit/jupiter/api/Tag;", true);
        tag.visit("value", "slow");
        tag.visitEnd();
        aw.visitEnd();
        ClassFacts slow = FactsExtractor.extract(aw.toByteArray());

        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "p/BootTest", null, "java/lang/Object", null);
        cw.visitSource("BootTest.java", null);
        cw.visitAnnotation("Lp/Slow;", true).visitEnd();
        cw.visitField(Opcodes.ACC_PRIVATE, "c", "L" + boot + ";", null, null).visitEnd();
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "runs", "()V", null, null);
        mv.visitAnnotation("Lorg/junit/jupiter/api/Test;", true).visitEnd();
        mv.visitCode();
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 1);
        mv.visitEnd();
        cw.visitEnd();
        ClassFacts test = FactsExtractor.extract(cw.toByteArray());
        source(root, "test", "Slow");
        source(root, "test", "BootTest");

        Rule byTag = rule(root, "uses = [\"org.springframework.boot.test.**\"]\ntag  = \"slow\"\n");
        assertThat(eval(root, byTag, index(slow, test)).outcome()).isEqualTo(Outcome.CLEAN);

        Evaluation bySuite = eval(root, rule(root, "tagged = [\"slow\"]\nsuite  = \"e2e\"\n"), index(slow, test));
        assertThat(bySuite.observations()).extracting(Observation::key).containsExactly("p.BootTest", "p.Slow");
    }

    @Test
    void a_nested_class_carries_the_tag_of_the_class_enclosing_it(@TempDir Path root) throws Exception {
        String boot = "org/springframework/boot/test/context/SpringBootTest";
        ClassFacts outer = testClassFrom("OuterTest", "OuterTest.java", "java/util/List", "slow");
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "p/OuterTest$Inner", null, "java/lang/Object", null);
        cw.visitSource("OuterTest.java", null);
        cw.visitAnnotation("Lorg/junit/jupiter/api/Nested;", true).visitEnd();
        cw.visitField(Opcodes.ACC_PRIVATE, "c", "L" + boot + ";", null, null).visitEnd();
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "runs", "()V", null, null);
        mv.visitAnnotation("Lorg/junit/jupiter/api/Test;", true).visitEnd();
        mv.visitCode();
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 1);
        mv.visitEnd();
        cw.visitEnd();
        ClassFacts inner = FactsExtractor.extract(cw.toByteArray());
        source(root, "test", "OuterTest");

        Rule byTag = rule(root, "uses = [\"org.springframework.boot.test.**\"]\ntag  = \"slow\"\n");
        assertThat(eval(root, byTag, index(outer, inner)).outcome()).isEqualTo(Outcome.CLEAN);
    }

    @Test
    void a_composed_tag_annotation_is_read_from_the_test_classpath(@TempDir Path root) throws Exception {
        ClassWriter aw = new ClassWriter(0);
        aw.visit(
                Opcodes.V17,
                Opcodes.ACC_PUBLIC | Opcodes.ACC_ANNOTATION | Opcodes.ACC_INTERFACE | Opcodes.ACC_ABSTRACT,
                "lib/Slow",
                null,
                "java/lang/Object",
                new String[] {"java/lang/annotation/Annotation"});
        AnnotationVisitor tag = aw.visitAnnotation("Lorg/junit/jupiter/api/Tag;", true);
        tag.visit("value", "slow");
        tag.visitEnd();
        aw.visitEnd();
        Path jar = root.resolve("test-only.jar");
        try (var out = new JarOutputStream(Files.newOutputStream(jar))) {
            out.putNextEntry(new JarEntry("lib/Slow.class"));
            out.write(aw.toByteArray());
            out.closeEntry();
        }

        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, "p/BootTest", null, "java/lang/Object", null);
        cw.visitSource("BootTest.java", null);
        cw.visitAnnotation("Llib/Slow;", true).visitEnd();
        cw.visitField(Opcodes.ACC_PRIVATE, "c", "Lorg/springframework/boot/test/context/SpringBootTest;", null, null)
                .visitEnd();
        MethodVisitor mv = cw.visitMethod(Opcodes.ACC_PUBLIC, "runs", "()V", null, null);
        mv.visitAnnotation("Lorg/junit/jupiter/api/Test;", true).visitEnd();
        mv.visitCode();
        mv.visitInsn(Opcodes.RETURN);
        mv.visitMaxs(0, 1);
        mv.visitEnd();
        cw.visitEnd();
        FactsIndex tests = index(FactsExtractor.extract(cw.toByteArray()));
        source(root, "test", "BootTest");

        Rule byTag = rule(root, "uses = [\"org.springframework.boot.test.**\"]\ntag  = \"slow\"\n");
        EvalContext ctx = new EvalContext(
                Lane.MODULE,
                root,
                "m",
                root.resolve("m"),
                List.of(root.resolve("m")),
                () -> FactsIndex.EMPTY,
                () -> tests,
                List::of,
                () -> List.of(jar),
                WorkspaceFacts.NONE,
                RuleSet.EMPTY);
        try {
            assertThat(Evaluators.forKind(byTag.kind()).evaluate(byTag, ctx).outcome())
                    .isEqualTo(Outcome.CLEAN);
        } finally {
            ctx.closeHierarchy();
        }
    }

    @Test
    void no_test_classes_is_not_evaluated_and_an_unknown_tag_is_a_load_error(@TempDir Path root) throws Exception {
        Rule r = rule(root, "uses  = [\"org.testcontainers.**\"]\nsuite = \"integration\"\n");
        EvalContext ctx = new EvalContext(
                Lane.MODULE,
                root,
                "m",
                root.resolve("m"),
                List.of(root.resolve("m")),
                () -> FactsIndex.EMPTY,
                () -> null,
                List::of);
        Evaluation none = Evaluators.forKind(r.kind()).evaluate(r, ctx);
        assertThat(none.outcome()).isEqualTo(Outcome.CLEAN);
        assertThat(none.bites()).isFalse();

        LoadResult bad = load(root, "tagged = [\"slow\", \"nightly\"]\nsuite  = \"e2e\"\n");
        assertThat(bad.hasErrors()).isTrue();
        assertThat(bad.problems().get(0).render())
                .contains("nightly")
                .contains("vocabulary")
                .contains("slow");
        LoadResult badTag = load(root, "uses = [\"org.testcontainers.**\"]\ntag  = \"docker\"\n");
        assertThat(badTag.hasErrors()).isTrue();
        assertThat(badTag.problems().get(0).render()).contains("`docker`");
        // a profile's tags are vocabulary too
        assertThat(load(root, "uses = [\"org.testcontainers.**\"]\ntag  = \"e2e\"\n")
                        .hasErrors())
                .isFalse();
    }

    @Test
    void type_globs_match_whole_packages_or_one_segment() {
        assertThat(TiersEvaluator.typeGlob("org.testcontainers.**")
                        .matcher("org.testcontainers.containers.GenericContainer")
                        .matches())
                .isTrue();
        assertThat(TiersEvaluator.typeGlob("org.testcontainers.*")
                        .matcher("org.testcontainers.containers.GenericContainer")
                        .matches())
                .isFalse();
        assertThat(TiersEvaluator.typeGlob("org.testcontainers.*")
                        .matcher("org.testcontainers.Testcontainers")
                        .matches())
                .isTrue();
        assertThat(TiersEvaluator.typeGlob("*.SpringBootTest")
                        .matcher("org.springframework.SpringBootTest")
                        .matches())
                .isFalse();
        assertThat(TiersEvaluator.typeGlob("**.SpringBootTest")
                        .matcher("org.springframework.SpringBootTest")
                        .matches())
                .isTrue();
    }
}
