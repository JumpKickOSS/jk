// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.testing.Symlinks;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Incremental compiles with a real annotation processor, ServiceLoader-discovered from a processor
 * path: what it generates is recorded, kept, pruned and regenerated.
 */
class ZincProcessorCompileTest {

    @Test
    void compiles_with_processor_and_reports_provenance(@TempDir Path dir) throws Exception {
        // A standalone annotation processor + annotation, compiled into procDir and
        // registered via META-INF/services so the plugin discovers it.
        Path procDir = dir.resolve("proc");
        compile(
                procDir,
                Map.of(
                        "gen.Gen", """
                        package gen;
                        import java.lang.annotation.*;
                        @Retention(RetentionPolicy.SOURCE) @Target(ElementType.TYPE)
                        public @interface Gen {}
                        """,
                        "gen.GenProc", """
                        package gen;
                        import javax.annotation.processing.*;
                        import javax.lang.model.SourceVersion;
                        import javax.lang.model.element.*;
                        import javax.tools.JavaFileObject;
                        import java.io.*;
                        import java.util.Set;
                        @SupportedAnnotationTypes("gen.Gen")
                        public class GenProc extends AbstractProcessor {
                            public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                            public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                                for (Element e : r.getElementsAnnotatedWith(Gen.class)) {
                                    if (!(e instanceof TypeElement t)) continue;
                                    String pkg = processingEnv.getElementUtils().getPackageOf(t).getQualifiedName().toString();
                                    String name = (pkg.isEmpty()?"":pkg+".") + t.getSimpleName() + "Gen";
                                    try {
                                        JavaFileObject f = processingEnv.getFiler().createSourceFile(name, t);
                                        try (Writer w = f.openWriter()) {
                                            w.write((pkg.isEmpty()?"":"package "+pkg+";\\n") + "public class " + t.getSimpleName() + "Gen {}\\n");
                                        }
                                    } catch (IOException ex) { throw new UncheckedIOException(ex); }
                                }
                                return true;
                            }
                        }
                        """));
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.GenProc\n");

        Path src = dir.resolve("src/app/Widget.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package app; @gen.Gen public class Widget {}");

        Path classOut = dir.resolve("classes");
        Path genOut = dir.resolve("gen-src");
        ZincJavaCompiler.Result r = compile(procDir, classOut, genOut, dir.resolve("zinc-work"), src);

        assertThat(r.success()).isTrue();
        assertThat(r.generated()).hasSize(1);
        r.generated().forEach((generated, origins) -> {
            assertThat(generated.toString()).contains("WidgetGen");
            assertThat(origins).singleElement().satisfies(o -> assertThat(o).endsWith(Path.of("Widget.java")));
        });
        assertThat(classOut.resolve("app/WidgetGen.class")).isRegularFile();
    }

    @Test
    void a_second_incremental_round_gets_fresh_processor_instances(@TempDir Path dir) throws Exception {
        // AbstractProcessor.init is single-shot, and Zinc calls the Java compiler once per
        // incremental round. Reusing one processor set across rounds fails the whole compile with
        // "Cannot call init more than once." — only reachable when round 1 invalidates more work,
        // which is why it survived a green first build.
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);

        Path base = dir.resolve("src/app/Base.java");
        Path user = dir.resolve("src/app/User.java");
        Files.createDirectories(base.getParent());
        Files.writeString(base, "package app; public class Base { public int n() { return 1; } }");
        Files.writeString(user, "package app; @gen.Gen public class User { long m() { return new Base().n(); } }");

        Path classOut = dir.resolve("classes");
        Path genOut = dir.resolve("gen-src");
        Path workdir = dir.resolve("zinc-work");

        assertThat(compile(procDir, classOut, genOut, workdir, base, user).success())
                .as("first compile")
                .isTrue();

        // Change Base's return type so Zinc recompiles Base, then discovers User depends on the
        // changed signature and must follow — a second javac round inside one invocation. User
        // widens to long, so it stays well-typed and only the round count differs.
        Files.writeString(base, "package app; public class Base { public long n() { return 1L; } }");

        ZincJavaCompiler.Result r = compile(procDir, classOut, genOut, workdir, base, user);
        assertThat(r.diagnostics()).noneMatch(d -> d.message().contains("Cannot call init more than once"));
        assertThat(r.success()).isTrue();
    }

    /**
     * A sibling module's processor is on the processor path as its {@code target/classes}, so an
     * edit to its codegen changes nothing Zinc records: the path string is the same and the
     * consumer's sources are untouched. The next compile must still regenerate.
     */
    @Test
    void an_in_place_edit_of_the_processor_regenerates_its_consumers(@TempDir Path dir) throws Exception {
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir, "public int version() { return 1; }");

        Path widget = dir.resolve("src/app/Widget.java");
        Files.createDirectories(widget.getParent());
        Files.writeString(widget, "package app; @gen.Gen public class Widget {}");

        Path classOut = dir.resolve("classes");
        Path genOut = dir.resolve("gen-src");
        Path workdir = dir.resolve("zinc-work");
        assertThat(compile(procDir, classOut, genOut, workdir, widget).success())
                .as("first compile")
                .isTrue();
        Path generated = genOut.resolve("app/WidgetGen.java");
        assertThat(generated).content().contains("return 1;");

        writeGenProcessor(procDir, "public int version() { return 2; }");

        ZincJavaCompiler.Result r = compile(procDir, classOut, genOut, workdir, widget);
        assertThat(r.success()).isTrue();
        assertThat(r.fullReason()).as("the whole compile says why").isEqualTo("annotation processors changed");
        assertThat(generated).content().contains("return 2;");
        assertThat(classOut.resolve("app/WidgetGen.class")).isRegularFile();

        // Nothing changed since: the analysis is kept and the compile stays incremental.
        ZincJavaCompiler.Result again = compile(procDir, classOut, genOut, workdir, widget);
        assertThat(again.success()).isTrue();
        assertThat(again.fullReason()).isEmpty();
        assertThat(generated).content().contains("return 2;");
    }

    @Test
    void a_compile_names_the_sources_it_compiled(@TempDir Path dir) throws Exception {
        Path src = dir.resolve("src/a/Hello.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package a; public class Hello { public int n() { return 1; } }");
        Path classOut = dir.resolve("classes");
        Path workdir = dir.resolve("zinc-work");

        ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(src), List.of(), classOut, workdir, dir.resolve("gen"), 25, List.of(), List.of()));

        assertThat(r.success()).isTrue();
        assertThat(r.compiledSources())
                .singleElement()
                .satisfies(p -> assertThat(p).endsWith(Path.of("Hello.java")));
        assertThat(classOut.resolve("a/Hello.class")).isRegularFile();
        assertThat(workdir.resolve("zinc")).isRegularFile();
    }

    @Test
    void a_generated_file_whose_annotation_was_removed_is_pruned(@TempDir Path dir) throws Exception {
        // GeneratedProvenance is the only thing that can do this. Generated files are not in Zinc's
        // source set, so WidgetGen.class is an unattributed product Zinc never prunes: without the
        // provenance map from the previous run, dropping @gen.Gen leaves a stale class in the jar.
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);

        Path src = dir.resolve("src/app/Widget.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package app; @gen.Gen public class Widget {}");

        Path classOut = dir.resolve("classes");
        Path genOut = dir.resolve("gen-src");
        Path workdir = dir.resolve("zinc-work");

        assertThat(compile(procDir, classOut, genOut, workdir, src).success())
                .as("first compile")
                .isTrue();
        assertThat(genOut.resolve("app/WidgetGen.java")).isRegularFile();
        assertThat(classOut.resolve("app/WidgetGen.class")).isRegularFile();
        assertThat(GeneratedProvenance.ledgerFor(classOut)).isRegularFile();

        // Same class, no annotation: the processor generates nothing this round.
        Files.writeString(src, "package app; public class Widget {}");
        assertThat(compile(procDir, classOut, genOut, workdir, src).success())
                .as("second compile")
                .isTrue();

        assertThat(genOut.resolve("app/WidgetGen.java")).doesNotExist();
        assertThat(classOut.resolve("app/WidgetGen.class")).doesNotExist();
        assertThat(classOut.resolve("app/Widget.class")).isRegularFile();
    }

    @Test
    void a_generated_file_whose_origin_was_deleted_is_pruned(@TempDir Path dir) throws Exception {
        // Deleting Widget.java hands javac nothing to recompile: Zinc drops Widget.class, but
        // WidgetGen's origin was never "recompiled", only removed. The prune must read a gone
        // origin the way it reads a recompiled one, or WidgetGen.class ships in the jar.
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);

        Path widget = dir.resolve("src/app/Widget.java");
        Path other = dir.resolve("src/app/Other.java");
        Files.createDirectories(widget.getParent());
        Files.writeString(widget, "package app; @gen.Gen public class Widget {}");
        Files.writeString(other, "package app; public class Other {}");

        Path classOut = dir.resolve("classes");
        Path genOut = dir.resolve("gen-src");
        Path workdir = dir.resolve("zinc-work");

        assertThat(compile(procDir, classOut, genOut, workdir, widget, other).success())
                .as("first compile")
                .isTrue();
        assertThat(classOut.resolve("app/WidgetGen.class")).isRegularFile();

        Files.delete(widget);
        assertThat(compile(procDir, classOut, genOut, workdir, other).success())
                .as("second compile")
                .isTrue();

        assertThat(classOut.resolve("app/Widget.class")).doesNotExist();
        assertThat(genOut.resolve("app/WidgetGen.java")).doesNotExist();
        assertThat(classOut.resolve("app/WidgetGen.class")).doesNotExist();
        assertThat(classOut.resolve("app/Other.class")).isRegularFile();
    }

    @Test
    void a_generated_file_is_pruned_when_the_output_root_is_reached_through_a_symlink(@TempDir Path dir)
            throws Exception {
        // The same prune, with one link between the build's idea of the output root and the real
        // one. javac real-paths the URIs it hands back from Filer, so provenance holds
        // <real>/gen-src/app/WidgetGen.java while the spec's sourceOutput says <link>/gen-src; a
        // containment test that compares those textually is false and the class file outlives the
        // source it was generated from. macOS gets here unaided — $TMPDIR is under the
        // /var -> /private/var link, so the test above is already this test there — which is
        // exactly why the link is explicit here: on every other platform that one is a green test
        // of a path this defect never takes.
        Path real = Files.createDirectories(dir.resolve("real"));
        Path link = Symlinks.create(dir.resolve("link"), real);

        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);

        Path src = link.resolve("src/app/Widget.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package app; @gen.Gen public class Widget {}");

        Path classOut = link.resolve("classes");
        Path genOut = link.resolve("gen-src");
        Path workdir = link.resolve("zinc-work");

        assertThat(compile(procDir, classOut, genOut, workdir, src).success())
                .as("first compile")
                .isTrue();
        assertThat(classOut.resolve("app/WidgetGen.class")).isRegularFile();

        Files.writeString(src, "package app; public class Widget {}");
        assertThat(compile(procDir, classOut, genOut, workdir, src).success())
                .as("second compile")
                .isTrue();

        // Through the link and through the real path: one file, and it is gone either way.
        assertThat(classOut.resolve("app/WidgetGen.class")).doesNotExist();
        assertThat(real.resolve("classes/app/WidgetGen.class")).doesNotExist();
        assertThat(genOut.resolve("app/WidgetGen.java")).doesNotExist();
        assertThat(classOut.resolve("app/Widget.class")).isRegularFile();
    }

    /**
     * {@code jk clean} takes {@code target/} (class output, generated sources, the generated-file
     * ledger) and leaves the compile state; an action-cache hit lays back the classes and the
     * reference index. The next edit of an unrelated source must not take the classes compiled
     * from generated sources.
     */
    @Test
    void a_generated_class_survives_an_edit_after_clean_and_a_cache_restore(@TempDir Path dir) throws Exception {
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);
        editAfterCleanAndRestore(dir, procDir, "classes", "app/WidgetGen.class");
    }

    /** The same for a test compile, whose ledger is {@code target/incremental/test-classes-generated.tsv}. */
    @Test
    void a_generated_test_class_survives_an_edit_after_clean_and_a_cache_restore(@TempDir Path dir) throws Exception {
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);
        editAfterCleanAndRestore(dir, procDir, "test-classes", "app/WidgetGen.class");
    }

    /** As above, for a class a processor writes itself through {@code Filer.createClassFile}. */
    @Test
    void a_class_a_processor_wrote_survives_an_edit_after_clean_and_a_cache_restore(@TempDir Path dir)
            throws Exception {
        Path procDir = dir.resolve("proc");
        writeClassProcessor(dir, procDir);
        editAfterCleanAndRestore(dir, procDir, "classes", "app/WidgetDirect.class");
    }

    /**
     * Without a ledger, a class output whose classes the analysis all names has nothing a sweep
     * could wrongly take: the edit after a clean and a restore stays incremental.
     */
    @Test
    void an_output_of_analysed_classes_alone_stays_incremental_without_a_ledger(@TempDir Path dir) throws Exception {
        Path procDir = dir.resolve("proc");
        writeGenProcessor(procDir);
        Path widget = dir.resolve("src/app/Widget.java");
        Path other = dir.resolve("src/app/Other.java");
        Files.createDirectories(widget.getParent());
        Files.writeString(widget, "package app; public class Widget {}");
        Files.writeString(other, "package app; public class Other {}");
        Path target = dir.resolve("module/target");
        Path classOut = target.resolve("classes");
        Path genOut = target.resolve("generated-sources/annotations");
        Path workdir = dir.resolve("cache/incremental/compile-java");
        assertThat(compile(procDir, classOut, genOut, workdir, widget, other).success())
                .as("first compile")
                .isTrue();

        cleanAndRestore(dir, target, classOut);
        Files.writeString(other, "package app; public class Other { int n() { return 1; } }");

        ZincJavaCompiler.Result r = compile(procDir, classOut, genOut, workdir, widget, other);
        assertThat(r.success()).isTrue();
        assertThat(r.fullReason()).isEmpty();
        assertThat(r.compiledSources())
                .singleElement()
                .satisfies(p -> assertThat(p).endsWith(Path.of("Other.java")));
        assertThat(classOut.resolve("app/Widget.class")).isRegularFile();
    }

    /**
     * Compile {@code Widget} (annotated) and {@code Other} into {@code target/<outName>}, clean and
     * restore, edit {@code Other}, compile again: {@code generated} is still in the output, the
     * forecast said the compile would be whole, and the ledger is written again.
     */
    private static void editAfterCleanAndRestore(Path dir, Path procDir, String outName, String generated)
            throws Exception {
        Path widget = dir.resolve("src/app/Widget.java");
        Path other = dir.resolve("src/app/Other.java");
        Files.createDirectories(widget.getParent());
        Files.writeString(widget, "package app; @gen.Gen public class Widget {}");
        Files.writeString(other, "package app; public class Other {}");

        Path target = dir.resolve("module/target");
        Path classOut = target.resolve(outName);
        Path genOut = target.resolve("generated-sources/annotations");
        Path workdir = dir.resolve("cache/incremental/compile-java");

        assertThat(compile(procDir, classOut, genOut, workdir, widget, other).success())
                .as("first compile")
                .isTrue();
        assertThat(classOut.resolve(generated)).isRegularFile();

        cleanAndRestore(dir, target, classOut);
        assertThat(GeneratedProvenance.ledgerFor(classOut)).doesNotExist();
        assertThat(classOut.resolve(generated)).isRegularFile();

        Files.writeString(other, "package app; public class Other { int n() { return 1; } }");
        ZincJavaCompiler.Plan plan = ZincJavaCompiler.planJava(job(procDir, classOut, genOut, workdir, widget, other));
        assertThat(plan.full()).isTrue();
        assertThat(plan.reason()).contains("generated files not accounted for");
        assertThat(compile(procDir, classOut, genOut, workdir, widget, other).success())
                .as("compile after the restore")
                .isTrue();

        assertThat(classOut.resolve(generated)).isRegularFile();
        assertThat(classOut.resolve("app/Widget.class")).isRegularFile();
        assertThat(classOut.resolve("app/Other.class")).isRegularFile();
        assertThat(GeneratedProvenance.ledgerFor(classOut)).isRegularFile();
    }

    /**
     * What {@code jk clean} and a cache hit leave: {@code target/} deleted, then the class output
     * and the reference index written back as fresh files; the compile state is untouched.
     */
    private static void cleanAndRestore(Path dir, Path target, Path classOut) throws IOException {
        Path saved = dir.resolve("saved");
        Path refs = References.dirFor(classOut);
        copyFresh(classOut, saved.resolve("classes"));
        copyFresh(refs, saved.resolve("refs"));
        PathUtil.deleteRecursively(target);
        copyFresh(saved.resolve("classes"), classOut);
        copyFresh(saved.resolve("refs"), refs);
        PathUtil.deleteRecursively(saved);
    }

    private static void copyFresh(Path from, Path to) throws IOException {
        if (!Files.isDirectory(from)) return;
        try (var walk = Files.walk(from)) {
            for (Path p : (Iterable<Path>) walk::iterator) {
                Path dest = to.resolve(from.relativize(p).toString());
                if (Files.isDirectory(p)) Files.createDirectories(dest);
                else Files.copy(p, dest);
            }
        }
    }

    private static void compile(Path outDir, Map<String, String> sources) throws IOException {
        Path srcDir = outDir.resolve("_src");
        Files.createDirectories(outDir);
        List<Path> files = new ArrayList<>();
        for (Map.Entry<String, String> e : sources.entrySet()) {
            Path f = srcDir.resolve(e.getKey().replace('.', '/') + ".java");
            Files.createDirectories(f.getParent());
            Files.writeString(f, e.getValue());
            files.add(f);
        }
        FixtureJavac.compile(outDir, files.toArray(Path[]::new));
    }

    /** The {@code gen.Gen} annotation + {@code gen.GenProc} processor, ServiceLoader-registered in {@code procDir}. */
    private static void writeGenProcessor(Path procDir) throws Exception {
        writeGenProcessor(procDir, "");
    }

    /** As {@link #writeGenProcessor(Path)}, with {@code members} as the body of every generated class. */
    static void writeGenProcessor(Path procDir, String members) throws Exception {
        compile(procDir, Map.of("gen.Gen", """
                        package gen;
                        import java.lang.annotation.*;
                        @Retention(RetentionPolicy.SOURCE) @Target(ElementType.TYPE)
                        public @interface Gen {}
                        """, "gen.GenProc", """
                        package gen;
                        import javax.annotation.processing.*;
                        import javax.lang.model.SourceVersion;
                        import javax.lang.model.element.*;
                        import javax.tools.JavaFileObject;
                        import java.io.*;
                        import java.util.Set;
                        @SupportedAnnotationTypes("gen.Gen")
                        public class GenProc extends AbstractProcessor {
                            public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                            public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                                for (Element e : r.getElementsAnnotatedWith(Gen.class)) {
                                    if (!(e instanceof TypeElement t)) continue;
                                    String pkg = processingEnv.getElementUtils().getPackageOf(t).getQualifiedName().toString();
                                    String name = (pkg.isEmpty()?"":pkg+".") + t.getSimpleName() + "Gen";
                                    try {
                                        JavaFileObject f = processingEnv.getFiler().createSourceFile(name, t);
                                        try (Writer w = f.openWriter()) {
                                            w.write((pkg.isEmpty()?"":"package "+pkg+";\\n") + "public class " + t.getSimpleName() + "Gen { MEMBERS }\\n");
                                        }
                                    } catch (IOException ex) { throw new UncheckedIOException(ex); }
                                }
                                return true;
                            }
                        }
                        """.replace("MEMBERS", members)));
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.GenProc\n");
    }

    /**
     * A {@code gen.Gen} processor that writes {@code app.<Simple>Direct.class} itself through {@code
     * Filer.createClassFile}, with the bytes of {@code app.WidgetDirect} compiled here.
     */
    private static void writeClassProcessor(Path dir, Path procDir) throws Exception {
        Path fixture = dir.resolve("direct");
        compile(fixture, Map.of("app.WidgetDirect", "package app; public class WidgetDirect {}"));
        String bytes =
                Base64.getEncoder().encodeToString(Files.readAllBytes(fixture.resolve("app/WidgetDirect.class")));
        compile(procDir, Map.of("gen.Gen", """
                        package gen;
                        import java.lang.annotation.*;
                        @Retention(RetentionPolicy.SOURCE) @Target(ElementType.TYPE)
                        public @interface Gen {}
                        """, "gen.ClassProc", """
                        package gen;
                        import javax.annotation.processing.*;
                        import javax.lang.model.SourceVersion;
                        import javax.lang.model.element.*;
                        import java.io.*;
                        import java.util.*;
                        @SupportedAnnotationTypes("gen.Gen")
                        public class ClassProc extends AbstractProcessor {
                            public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                            public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                                for (Element e : r.getElementsAnnotatedWith(Gen.class)) {
                                    if (!(e instanceof TypeElement t)) continue;
                                    String name = "app." + t.getSimpleName() + "Direct";
                                    try (OutputStream o = processingEnv.getFiler().createClassFile(name, t).openOutputStream()) {
                                        o.write(Base64.getDecoder().decode("BYTES"));
                                    } catch (IOException ex) { throw new UncheckedIOException(ex); }
                                }
                                return true;
                            }
                        }
                        """.replace("BYTES", bytes)));
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.ClassProc\n");
    }

    /** One compile of {@code sources} with {@code procDir}'s processor; {@code workdir} keeps Zinc incremental. */
    private static ZincJavaCompiler.Result compile(
            Path procDir, Path classOut, Path genOut, Path workdir, Path... sources) {
        return ZincJavaCompiler.compileJava(job(procDir, classOut, genOut, workdir, sources));
    }

    private static JavaCompileJob job(Path procDir, Path classOut, Path genOut, Path workdir, Path... sources) {
        return new JavaCompileJob(
                List.of(sources), List.of(procDir), classOut, workdir, genOut, 21, List.of(), List.of(procDir));
    }
}
