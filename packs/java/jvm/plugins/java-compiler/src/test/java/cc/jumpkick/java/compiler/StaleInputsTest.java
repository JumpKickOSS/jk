// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * After an edit an incremental compile leaves what a clean one does, where no dependency Zinc
 * records leads from the edit to what it changes: files a processor generated from types its origin
 * leads to only through others, and a simple name that means another type from now on.
 */
class StaleInputsTest {

    /**
     * Generates {@code <Type>Gen} for each type under {@code @gen.Gen}, with one origin, from all it
     * reaches: superclasses, type arguments, the types of fields and of constructors' parameters.
     */
    private static final String WALKER = """
            package gen;
            import java.io.*;
            import java.util.*;
            import javax.annotation.processing.*;
            import javax.lang.model.SourceVersion;
            import javax.lang.model.element.*;
            import javax.lang.model.type.*;
            @SupportedAnnotationTypes("gen.Gen")
            public class GenProc extends AbstractProcessor {
                public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                    for (Element e : r.getElementsAnnotatedWith(Gen.class)) {
                        TreeMap<String, String> seen = new TreeMap<>();
                        walk(e.asType(), seen);
                        try (Writer w = processingEnv.getFiler().createSourceFile("app." + e.getSimpleName() + "Gen", e).openWriter()) {
                            w.write("package app; public class " + e.getSimpleName() + "Gen { String seen = \\"" + seen + "\\"; }");
                        } catch (IOException ex) { throw new UncheckedIOException(ex); }
                    }
                    return true;
                }
                private void walk(TypeMirror type, Map<String, String> seen) {
                    if (!(type instanceof DeclaredType t) || !(t.asElement() instanceof TypeElement e)) return;
                    t.getTypeArguments().forEach(arg -> walk(arg, seen));
                    String name = e.getQualifiedName().toString();
                    if (!name.startsWith("app.") || seen.putIfAbsent(name, "") != null) return;
                    walk(e.getSuperclass(), seen);
                    StringBuilder members = new StringBuilder();
                    for (Element m : e.getEnclosedElements()) {
                        if (m.getKind() == ElementKind.FIELD) {
                            members.append(m.getSimpleName()).append(' ');
                            walk(m.asType(), seen);
                        } else if (m.getKind() == ElementKind.CONSTRUCTOR) {
                            members.append(m).append(' ');
                            ((ExecutableElement) m).getParameters().forEach(p -> walk(p.asType(), seen));
                        }
                    }
                    seen.put(name, members.toString().trim());
                }
            }
            """;

    @TempDir
    Path dir;

    private final Map<String, String> files = new LinkedHashMap<>();
    private Path processors;

    @BeforeEach
    void processor() throws IOException {
        processors = dir.resolve("proc");
        ZincProcessorCompileTest.compile(
                processors, Map.of("gen.Gen", "package gen; public @interface Gen {}", "gen.GenProc", WALKER));
        Path services = processors.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.GenProc\n");
        // Enough beside the edit that Zinc does not take the whole for a part (half the sources).
        for (int i = 0; i < 8; i++) files.put("Aside" + i, "package app; class Aside" + i + " {}");
    }

    @ParameterizedTest
    @CsvSource({
        "a field's field,         class Root { Mid mid; },           class Mid { Leaf leaf; }",
        "an inherited field,      class Root extends Mid {},         class Mid { Leaf leaf; }",
        "a type argument,         class Root { java.util.List<Mid> all; }, class Mid extends Leaf {}",
        "a constructor parameter, class Root { Root(Mid mid) {} },   class Mid { Mid(Leaf leaf) {} }",
    })
    void what_a_processor_read_through_other_types_is_generated_again(String how, String root, String mid)
            throws IOException {
        files.put("Root", "package app; @gen.Gen " + root);
        files.put("Mid", "package app; " + mid);
        files.put("Leaf", "package app; class Leaf { int one; }");
        compile("incremental");
        assertThat(generated("incremental")).contains("one");

        files.put("Leaf", "package app; class Leaf { int two; }");
        List<String> compiled = compile("incremental");

        assertThat(generated("incremental")).contains("two").doesNotContain("one");
        assertSameAsClean();
        assertThat(compiled).as("what does not lead to the edit stays").doesNotContain("Aside1.java");
    }

    @Test
    void a_body_edit_generates_nothing_again() throws IOException {
        files.put("Root", "package app; @gen.Gen class Root { Leaf leaf; }");
        files.put("Leaf", "package app; class Leaf { int n() { return 1; } }");
        compile("incremental");

        files.put("Leaf", "package app; class Leaf { int n() { return 2; } }");
        assertThat(compile("incremental")).containsExactly("Leaf.java");
        assertSameAsClean();
    }

    @Test
    void a_new_type_that_hides_a_name_of_java_lang_compiles_its_users_again() throws IOException {
        files.put("Counter", "package app; class Counter { Object n() { return new Integer(1); } }");
        compile("incremental");

        files.put("Integer", "package app; class Integer { Integer(int n) {} }");
        assertThat(compile("incremental")).containsExactlyInAnyOrder("Counter.java", "Integer.java");
        assertSameAsClean();
    }

    @Test
    void a_new_type_in_another_members_classes_compiles_the_users_of_its_name_again() throws IOException {
        Path sibling = Files.createDirectories(dir.resolve("sibling"));
        files.put("Counter", "package app; class Counter { Object n() { return new Integer(1); } }");
        ZincProcessorCompileTest.compile(sibling, Map.of("app.Other", "package app; public class Other {}"));
        compile("incremental", sibling);

        ZincProcessorCompileTest.compile(
                sibling, Map.of("app.Integer", "package app; public class Integer { public Integer(int n) {} }"));
        assertThat(compile("incremental", sibling)).containsExactly("Counter.java");
        assertSameAsClean(sibling);
    }

    private void assertSameAsClean(Path... classpath) throws IOException {
        compile("clean", classpath);
        assertThat(tree("incremental")).isEqualTo(tree("clean"));
    }

    private String generated(String home) throws IOException {
        return Files.readString(dir.resolve(home).resolve("gen/app/RootGen.java"));
    }

    /** Compiles what {@link #files} says in {@code home}; the names of the sources compiled. */
    private List<String> compile(String home, Path... classpath) throws IOException {
        Path at = dir.resolve(home);
        for (Map.Entry<String, String> file : files.entrySet()) {
            Path source = at.resolve("src/app").resolve(file.getKey() + ".java");
            Files.createDirectories(source.getParent());
            if (Files.exists(source) && Files.readString(source).equals(file.getValue())) continue;
            Files.writeString(source, file.getValue());
        }
        List<Path> sources;
        try (Stream<Path> walk = Files.walk(at.resolve("src"))) {
            sources = walk.filter(Files::isRegularFile).sorted().toList();
        }
        List<Path> cp =
                Stream.concat(Stream.of(processors), Stream.of(classpath)).toList();
        ZincJavaCompiler.Result result = ZincJavaCompiler.compileJava(new JavaCompileJob(
                sources,
                cp,
                at.resolve("classes"),
                at.resolve("work"),
                at.resolve("gen"),
                25,
                List.of(),
                List.of(processors),
                null,
                Map.of()));
        assertThat(result.success()).as(result.diagnostics().toString()).isTrue();
        return result.compiledSources().stream()
                .map(source -> source.getFileName().toString())
                .toList();
    }

    /** The class files of {@code home}, by name, as text of their bytes. */
    private Map<String, String> tree(String home) throws IOException {
        Path classes = dir.resolve(home).resolve("classes");
        Map<String, String> out = new LinkedHashMap<>();
        try (Stream<Path> walk = Files.walk(classes)) {
            for (Path file :
                    walk.filter(f -> f.toString().endsWith(".class")).sorted().toList()) {
                out.put(classes.relativize(file).toString(), HexFormat.of().formatHex(Files.readAllBytes(file)));
            }
        }
        return out;
    }
}
