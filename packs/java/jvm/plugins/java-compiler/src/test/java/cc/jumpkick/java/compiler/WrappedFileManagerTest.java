// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/**
 * A processor that puts a file manager of its own over the compile's, as Lombok's does: the JDK then
 * drops the origins of every file every processor writes on its way to the ledger. What an
 * incremental compile leaves is still, file for file and byte for byte, what a clean one writes.
 */
class WrappedFileManagerTest {

    /** Wraps the Filer's manager when it starts, overriding what a manager written before JDK 18 can. */
    private static final String WRAP = """
            package gen;
            import java.io.IOException;
            import javax.annotation.processing.*;
            import javax.tools.*;
            class Wrap {
                static void around(ProcessingEnvironment env) {
                    try {
                        var field = env.getFiler().getClass().getDeclaredField("fileManager");
                        field.setAccessible(true);
                        field.set(env.getFiler(), new Old((JavaFileManager) field.get(env.getFiler())));
                    } catch (ReflectiveOperationException e) { throw new IllegalStateException(e); }
                }
                static class Old extends ForwardingJavaFileManager<JavaFileManager> {
                    Old(JavaFileManager fm) { super(fm); }
                    @Override public JavaFileObject getJavaFileForOutput(
                            Location l, String name, JavaFileObject.Kind k, FileObject sibling) throws IOException {
                        return super.getJavaFileForOutput(l, name, k, sibling);
                    }
                    @Override public FileObject getFileForOutput(
                            Location l, String pkg, String name, FileObject sibling) throws IOException {
                        return super.getFileForOutput(l, pkg, name, sibling);
                    }
                }
            }
            """;

    private static final String WRAPPER = """
            package gen;
            import java.util.Set;
            import javax.annotation.processing.*;
            import javax.lang.model.SourceVersion;
            import javax.lang.model.element.TypeElement;
            @SupportedAnnotationTypes("*")
            public class Wrapper extends AbstractProcessor {
                @Override public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                @Override public synchronized void init(ProcessingEnvironment env) { super.init(env); Wrap.around(env); }
                @Override public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) { return false; }
            }
            """;

    /**
     * For each type it writes a source, unless the class path has its class already (as Dagger does),
     * a resource holding the type's members, and a class file for Widget.
     */
    private static final String WRITER = """
            package gen;
            import java.io.*;
            import java.util.*;
            import javax.annotation.processing.*;
            import javax.lang.model.SourceVersion;
            import javax.lang.model.element.*;
            import javax.tools.StandardLocation;
            @SupportedAnnotationTypes("gen.Gen")
            public class Writer extends AbstractProcessor {
                @Override public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                INIT
                @Override public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                    Filer filer = processingEnv.getFiler();
                    for (Element e : r.getElementsAnnotatedWith(Gen.class)) {
                        String name = e.getSimpleName().toString();
                        if (processingEnv.getElementUtils().getTypeElement("app.$" + name + "$Gen") != null) continue;
                        try {
                            try (var w = filer.createSourceFile("app.$" + name + "$Gen", e).openWriter()) {
                                w.write("package app; class $" + name + "$Gen { static class In {} }");
                            }
                            try (var w = filer.createResource(
                                    StandardLocation.CLASS_OUTPUT, "", "META-INF/gen/" + name, e).openWriter()) {
                                w.write(name + e.getEnclosedElements());
                            }
                            if (!name.equals("Widget")) continue;
                            try (var o = filer.createClassFile("app.WidgetDirect", e).openOutputStream()) {
                                o.write(Base64.getDecoder().decode("BYTES"));
                            }
                        } catch (IOException ex) { throw new UncheckedIOException(ex); }
                    }
                    return true;
                }
            }
            """;

    @ParameterizedTest
    @ValueSource(strings = {"gen.Writer", "gen.Wrapper gen.Writer", "gen.Writer gen.Wrapper"})
    void an_incremental_compile_leaves_what_a_clean_one_writes(String processors, @TempDir Path dir) throws Exception {
        Fixture f = new Fixture(dir, processors, "");
        f.edits();
        assertThat(FilerOrigins.reached()).isTrue();
        assertThat(f.compiled)
                .as("one source of three is compiled for an edit of its body")
                .contains(1);
    }

    /** What the last processor writes as it wraps the manager comes with no origins: the next compile is whole. */
    @Test
    void files_whose_origins_are_lost_make_the_next_compile_whole(@TempDir Path dir) throws Exception {
        Fixture f = new Fixture(
                dir,
                "gen.Writer",
                "@Override public synchronized void init(ProcessingEnvironment env) { super.init(env); Wrap.around(env); }");
        f.edits();
        assertThat(f.compiled.subList(0, 2)).containsExactly(3, 3);
    }

    /** A generated file that is gone is not written by an incremental compile: only a whole one brings it back. */
    @Test
    void a_generated_file_that_is_missing_makes_the_compile_whole(@TempDir Path dir) throws Exception {
        Fixture f = new Fixture(dir, "gen.Writer", "");
        f.same("first");
        Files.delete(f.out.resolve("classes/META-INF/gen/Gadget"));
        f.write("Other", "package app; public class Other { int n() { return 1; } }");
        f.same("after the loss");
    }

    private static final class Fixture {
        final Path dir;
        final Path src;
        final Path out;
        final Path processors;
        final List<Integer> compiled = new ArrayList<>();
        int clean;

        Fixture(Path dir, String registered, String init) throws Exception {
            this.dir = dir;
            this.src = Files.createDirectories(dir.resolve("src/app"));
            this.out = dir.resolve("out");
            this.processors = dir.resolve("proc");
            Path direct = javac(dir.resolve("direct"), Map.of("WidgetDirect", "package app; class WidgetDirect {}"));
            String bytes =
                    Base64.getEncoder().encodeToString(Files.readAllBytes(direct.resolve("app/WidgetDirect.class")));
            javac(
                    processors,
                    Map.of(
                            "Gen",
                            "package gen; public @interface Gen {}",
                            "Wrap",
                            WRAP,
                            "Wrapper",
                            WRAPPER,
                            "Writer",
                            WRITER.replace("BYTES", bytes).replace("INIT", init)));
            Path services = processors.resolve("META-INF/services/javax.annotation.processing.Processor");
            Files.createDirectories(services.getParent());
            Files.writeString(services, registered.replace(' ', '\n') + "\n");
            write("Widget", "package app; @gen.Gen public class Widget {}");
            write("Gadget", "package app; @gen.Gen public class Gadget {}");
            write("Other", "package app; public class Other {}");
        }

        void edits() throws Exception {
            same("first");
            write("Other", "package app; public class Other { int n() { return 1; } }");
            same("a body");
            write("Gadget", "package app; @gen.Gen public class Gadget { int n; }");
            same("a field");
            write("Gadget", "package app; @gen.Gen public class Gadget { int never; }");
            write("Extra", "package app; @gen.Gen public class Extra {}");
            write("Other", "package app; public class Other { int n() { return null; } }");
            assertThat(compile(out).success()).isFalse();
            write("Gadget", "package app; @gen.Gen public class Gadget { int n; }");
            Files.delete(src.resolve("Extra.java"));
            write("Other", "package app; public class Other { int n() { return 2; } }");
            same("an edit that failed and was undone");
            write("Widget", "package app; public class Widget {}");
            same("the annotation taken off");
            Files.delete(src.resolve("Gadget.java"));
            same("a source deleted");
        }

        void write(String name, String text) throws IOException {
            Files.writeString(src.resolve(name + ".java"), text);
        }

        /** Compiles incrementally, and again from nothing elsewhere: the same files, with the same bytes. */
        void same(String when) throws IOException {
            ZincJavaCompiler.Result r = compile(out);
            assertThat(r.success()).as("%s: %s", when, r.diagnostics()).isTrue();
            compiled.add(r.compiledSources().size());
            Path afresh = dir.resolve("clean" + clean++);
            assertThat(compile(afresh).success()).as(when).isTrue();
            for (String tree : List.of("classes", "gen")) {
                assertThat(files(out.resolve(tree)))
                        .as("%s after %s", tree, when)
                        .isEqualTo(files(afresh.resolve(tree)));
            }
        }

        private ZincJavaCompiler.Result compile(Path to) throws IOException {
            List<Path> sources = new ArrayList<>();
            PathUtil.forEachRegularFile(src, (file, attrs) -> sources.add(file));
            sources.sort(null);
            ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                    sources,
                    List.of(processors),
                    to.resolve("classes"),
                    to.resolve("zinc"),
                    to.resolve("gen"),
                    21,
                    List.of(),
                    List.of(processors)));
            return r;
        }

        private static Map<String, String> files(Path root) throws IOException {
            Map<String, String> files = new TreeMap<>();
            PathUtil.forEachRegularFile(
                    root,
                    (file, attrs) -> files.put(
                            PathUtil.slashedUnder(root, file),
                            Base64.getEncoder().encodeToString(Files.readAllBytes(file))));
            return files;
        }

        private static Path javac(Path to, Map<String, String> sources) throws IOException {
            Path at = Files.createDirectories(to.resolve("_src"));
            List<Path> files = new ArrayList<>();
            for (Map.Entry<String, String> e : sources.entrySet()) {
                files.add(Files.writeString(at.resolve(e.getKey() + ".java"), e.getValue()));
            }
            FixtureJavac.compile(to, files.toArray(Path[]::new));
            return to;
        }
    }
}
