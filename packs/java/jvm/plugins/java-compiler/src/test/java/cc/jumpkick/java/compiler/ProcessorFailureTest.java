// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A processor that throws fails every compile that needs it, in the same words. The processor here
 * does what Lombok does: it lives without a class it finds uninitialisable, and only warns.
 */
class ProcessorFailureTest {

    @ParameterizedTest
    @CsvSource({"init, failed to start", "process, failed on JDK"})
    void every_compile_fails_in_the_same_words(String when, String said, @TempDir Path tmp) throws Exception {
        Path proc = writeProcessor(tmp.resolve("proc"), when);

        ZincJavaCompiler.Result first = compile(tmp, proc, "first");
        ZincJavaCompiler.Result second = compile(tmp, proc, "second");
        ZincJavaCompiler.Result again = compile(tmp, proc, "first");

        assertThat(first.success()).isFalse();
        assertThat(first.diagnostics()).singleElement().satisfies(d -> {
            assertThat(d.kind()).isEqualTo("ERROR");
            assertThat(d.message())
                    .startsWith("the annotation processor old.OldProc " + said)
                    .contains("java.lang.IllegalStateException: this JDK is too new")
                    .contains("move to a version of it that supports JDK")
                    .doesNotContain("the compiler worker failed");
        });
        assertThat(second.success()).as("%s", second.diagnostics()).isFalse();
        assertThat(second.diagnostics()).isEqualTo(first.diagnostics());
        assertThat(again.diagnostics()).isEqualTo(first.diagnostics());
        assertThat(tmp.resolve("second-classes/a/A.class")).doesNotExist();
    }

    /** A constructor that throws is the same failure: the processor is named, and so is what it threw. */
    @Test
    void a_processor_that_cannot_be_made_is_named_with_its_cause(@TempDir Path tmp) throws Exception {
        Path proc = writeProcessor(tmp.resolve("proc"), "construct");

        ZincJavaCompiler.Result first = compile(tmp, proc, "first");

        assertThat(first.success()).isFalse();
        assertThat(first.diagnostics())
                .singleElement()
                .satisfies(d -> assertThat(d.message())
                        .contains("old.OldProc")
                        .contains("this JDK is too new")
                        .contains("move to a version of it"));
        assertThat(compile(tmp, proc, "second").diagnostics()).isEqualTo(first.diagnostics());
    }

    private static ZincJavaCompiler.Result compile(Path tmp, Path proc, String name) throws Exception {
        Path src = tmp.resolve("src/a/A.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package a; public class A {}");
        return ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(src),
                List.of(),
                tmp.resolve(name + "-classes"),
                tmp.resolve(name + "-work"),
                tmp.resolve(name + "-gen"),
                25,
                List.of(),
                List.of(proc)));
    }

    /** A processor that touches a class whose initialiser throws, at {@code when} in its life. */
    private static Path writeProcessor(Path dir, String when) throws Exception {
        Path src = dir.resolve("_src/old/OldProc.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package old;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.TypeElement;
                import javax.tools.Diagnostic;
                import java.util.Set;
                @SupportedAnnotationTypes("*")
                public class OldProc extends AbstractProcessor {
                    static class Handlers {
                        static final int N = find();
                        static int find() { throw new IllegalStateException("this JDK is too new"); }
                    }
                    private void touch(String now) {
                        if (!now.equals("%s")) return;
                        try {
                            System.identityHashCode(Handlers.N);
                        } catch (NoClassDefFoundError e) {
                            if (processingEnv != null) processingEnv.getMessager()
                                    .printMessage(Diagnostic.Kind.WARNING, "a class loader problem; going on");
                        }
                    }
                    public OldProc() { touch("construct"); }
                    @Override public synchronized void init(ProcessingEnvironment env) {
                        super.init(env);
                        touch("init");
                    }
                    @Override public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    @Override public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        touch("process");
                        return false;
                    }
                }
                """.formatted(when));
        FixtureJavac.compile(dir, src);
        Path services = dir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "old.OldProc\n");
        return dir;
    }
}
