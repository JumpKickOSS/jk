// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.lang.ref.WeakReference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * An annotation processor starts each javac task as in a JVM of its own: what it keeps in static
 * fields, as Lombok does and lombok-mapstruct-binding reads, never reaches the next compile, nor
 * the next cycle of the same one.
 */
class TaskProcessorsTest {

    private static final String REGISTRATION = "META-INF/services/javax.annotation.processing.Processor";

    @Test
    void two_loads_share_nothing(@TempDir Path tmp) throws Exception {
        Path path = writeCountingProcessor(tmp.resolve("proc"));
        try (TaskProcessors first = TaskProcessors.load(List.of(path));
                TaskProcessors second = TaskProcessors.load(List.of(path))) {
            assertThat(first.processors()).hasSize(1);
            assertThat(second.processors()).hasSize(1);
            // Defined by this loader, not a Processor the worker's own classpath happens to carry.
            assertThat(first.processors().get(0).getClass().getClassLoader()).isSameAs(first.loader());
            assertThat(second.processors().get(0).getClass())
                    .isNotSameAs(first.processors().get(0).getClass());
        }
    }

    @Test
    void a_broken_non_first_services_entry_fails_as_a_runtime_exception(@TempDir Path tmp) throws Exception {
        Path path = writeCountingProcessor(tmp.resolve("proc"));
        // hasNext() validates only the first; the missing second entry would escape mid-compile as a
        // raw ServiceConfigurationError (an Error, past every catch).
        Files.writeString(path.resolve(REGISTRATION), "gen.CountProc\nmissing.NoSuchProc\n");
        assertThatThrownBy(() -> TaskProcessors.load(List.of(path)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("annotation processor registration");
    }

    /** Maven's annotationProcessors: the class named runs, registered or not, and nothing else. */
    @Test
    void processors_named_by_class_are_the_only_ones_loaded(@TempDir Path tmp) throws Exception {
        Path path = writeCountingProcessor(tmp.resolve("proc"));
        Files.writeString(path.resolve(REGISTRATION), "missing.NoSuchProc\n");
        try (TaskProcessors named = TaskProcessors.load(List.of(path), "-Xlint", "-processor", "gen.CountProc")) {
            assertThat(named.processors())
                    .extracting(p -> p.getClass().getName())
                    .containsExactly("gen.CountProc");
        }
    }

    /** Two modules on one worker, one after the other: the second's processor has run nothing before. */
    @Test
    void a_second_module_finds_no_static_state_of_the_first(@TempDir Path tmp) throws Exception {
        Path path = writeCountingProcessor(tmp.resolve("proc"));

        for (String module : List.of("first", "second")) {
            Path src = source(tmp.resolve(module), "A", "@gen.Count public class A {}");
            compile(tmp.resolve(module), List.of(src), path);
            assertThat(count(tmp.resolve(module), "A")).as(module).isEqualTo(1);
        }
    }

    /**
     * One module compiled again, where Zinc runs a javac task for the edited source and another for
     * the source its changed interface invalidates: each task's processor starts anew.
     */
    @Test
    void a_second_cycle_of_one_compile_finds_no_static_state_of_the_first(@TempDir Path tmp) throws Exception {
        Path path = writeCountingProcessor(tmp.resolve("proc"));
        Path a = source(tmp, "A", "@gen.Count public class A { public int v() { return 1; } }");
        Path b = source(tmp, "B", "@gen.Count public class B { int w() { return new A().v(); } }");
        compile(tmp, List.of(a, b), path);

        source(tmp, "A", "@gen.Count public class A { public int v() { return 1; } public int u() { return 2; } }");
        ZincJavaCompiler.Result again = compile(tmp, List.of(a, b), path);

        assertThat(again.compiledSources()).containsExactlyInAnyOrder(a, b);
        assertThat(count(tmp, "A")).isEqualTo(1);
        assertThat(count(tmp, "B")).isEqualTo(1);
    }

    /** A task's loader is garbage when its task ends: processors never add up in metaspace. */
    @Test
    void the_loaders_of_past_compiles_are_collected(@TempDir Path tmp) throws Exception {
        Path path = writeCountingProcessor(tmp.resolve("proc"));
        List<WeakReference<ClassLoader>> past = new ArrayList<>();
        for (int i = 0; i < 3; i++) {
            Path module = tmp.resolve("m" + i);
            compile(module, List.of(source(module, "A", "@gen.Count public class A {}")), path);
            past.add(new WeakReference<>(lastLoader()));
            System.getProperties().remove("gen.CountProc.loader");
        }
        for (int i = 0; i < 100 && past.stream().anyMatch(r -> r.get() != null); i++) {
            System.gc();
            Thread.sleep(20);
        }
        assertThat(past).allSatisfy(r -> assertThat(r.get()).isNull());
    }

    private static ClassLoader lastLoader() {
        return (ClassLoader)
                Objects.requireNonNull(System.getProperties().get("gen.CountProc.loader"), "the processor did not run");
    }

    private static Path source(Path module, String name, String text) throws Exception {
        Path src = module.resolve("src/" + name + ".java");
        Files.createDirectories(src.getParent());
        return Files.writeString(src, text);
    }

    private static ZincJavaCompiler.Result compile(Path module, List<Path> sources, Path processors) throws Exception {
        ZincJavaCompiler.Result r = ZincJavaCompiler.compileResident(new JavaCompileJob(
                sources,
                List.of(processors),
                module.resolve("classes"),
                module.resolve("work"),
                module.resolve("gen"),
                25,
                List.of(),
                List.of(processors)));
        assertThat(r.success()).as("%s", r.diagnostics()).isTrue();
        return r;
    }

    /** The javac tasks the processor's static state had seen when it generated {@code name}'s class. */
    private static int count(Path module, String name) throws Exception {
        String generated = Files.readString(module.resolve("gen/" + name + "Count.java"));
        return Integer.parseInt(generated.replaceAll("(?s).*TASKS = (\\d+);.*", "$1"));
    }

    /** A processor that counts in a static field how often it was initialised, and generates the count. */
    private static Path writeCountingProcessor(Path dir) throws Exception {
        Path src = dir.resolveSibling(dir.getFileName() + "-src/gen");
        Files.createDirectories(src);
        Path annotation = Files.writeString(src.resolve("Count.java"), "package gen; public @interface Count {}");
        Path processor = Files.writeString(src.resolve("CountProc.java"), """
                package gen;
                import java.io.*;
                import java.util.Set;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.*;
                @SupportedAnnotationTypes("gen.Count")
                public class CountProc extends AbstractProcessor {
                    private static int tasks;
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public synchronized void init(ProcessingEnvironment env) {
                        super.init(env);
                        tasks++;
                        System.getProperties().put("gen.CountProc.loader", getClass().getClassLoader());
                    }
                    public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        for (Element e : r.getElementsAnnotatedWith(Count.class)) {
                            String name = e.getSimpleName() + "Count";
                            try (Writer w = processingEnv.getFiler().createSourceFile(name, e).openWriter()) {
                                w.write("class " + name + " { static final int TASKS = " + tasks + "; }");
                            } catch (IOException x) {
                                throw new UncheckedIOException(x);
                            }
                        }
                        return true;
                    }
                }
                """);
        Files.createDirectories(dir);
        FixtureJavac.compile(dir, annotation, processor);
        Path services = dir.resolve(REGISTRATION);
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.CountProc\n");
        return dir;
    }
}
