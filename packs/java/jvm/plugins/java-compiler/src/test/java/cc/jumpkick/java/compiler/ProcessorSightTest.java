// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Comparator;
import java.util.List;
import java.util.Objects;
import java.util.ServiceLoader;
import javax.annotation.processing.Processor;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A processor path found on the classpath is the whole classpath, so a sibling module's classes
 * directory sits on it beside Lombok's jar. What the processors could see of such a directory is
 * what their loader served from it and the package directories it looked a name up in: an edit
 * anywhere else in it neither reloads the processors nor recompiles every source of the module, and
 * every way it could change what they load or read does both.
 */
class ProcessorSightTest {

    private static final List<String> ERROR_PRONE = List.of("-Xplugin:ErrorProne");

    @AfterEach
    void closeIdle() {
        PluginLoaders.retireIdle();
    }

    /**
     * One case: what the processors look up on the loader during a compile ({@code look}), then a
     * change to the processor path after that compile released the loader ({@code edit}), as an
     * edit between two builds is.
     */
    private record Change(String name, boolean keeps, Look look, Edit edit) {}

    private interface Look {
        void apply(Path sibling, URLClassLoader loader) throws Exception;
    }

    private interface Edit {
        void apply(Path sibling, Path proc) throws Exception;
    }

    /** What finding the classes a path registers looks up on its loader, and loads from it. */
    private static void loadProcessors(URLClassLoader loader) {
        assertThat(ServiceLoader.load(Processor.class, loader)).hasSize(1);
    }

    private static final Look NOTHING = (sib, l) -> {};

    private static List<Change> changes() {
        return List.of(
                new Change(
                        "a sibling class rewritten",
                        true,
                        NOTHING,
                        (sib, proc) -> Files.write(sib.resolve("sib/S.class"), new byte[] {1, 2, 3})),
                new Change(
                        "a sibling class added",
                        true,
                        NOTHING,
                        (sib, proc) -> Files.write(sib.resolve("sib/T.class"), new byte[] {4})),
                new Change("a sibling package added", true, NOTHING, (sib, proc) -> {
                    Files.createDirectories(sib.resolve("other"));
                    Files.write(sib.resolve("other/U.class"), new byte[] {5});
                }),
                new Change(
                        "a sibling class removed",
                        true,
                        NOTHING,
                        (sib, proc) -> Files.delete(sib.resolve("sib/S.class"))),
                new Change(
                        "an empty directory named as the processor's package",
                        true,
                        NOTHING,
                        (sib, proc) -> Files.createDirectories(sib.resolve("gen"))),
                new Change("a class in the processor's package appears in the sibling", false, NOTHING, (sib, proc) -> {
                    Files.createDirectories(sib.resolve("gen"));
                    Files.copy(proc.resolve("gen/GenProc.class"), sib.resolve("gen/GenProc.class"));
                }),
                new Change("a class in that package spelled in another case", false, NOTHING, (sib, proc) -> {
                    Files.createDirectories(sib.resolve("GEN"));
                    Files.write(sib.resolve("GEN/Other.class"), new byte[] {7});
                }),
                new Change("the sibling registers a processor", false, NOTHING, (sib, proc) -> {
                    Path services = sib.resolve("META-INF/services/javax.annotation.processing.Processor");
                    Files.createDirectories(services.getParent());
                    Files.writeString(services, "gen.GenProc\n");
                }),
                new Change(
                        "a file in the served processor directory",
                        false,
                        NOTHING,
                        (sib, proc) -> Files.writeString(proc.resolve("note.txt"), "rewritten")),
                new Change(
                        "the processor's class rewritten",
                        false,
                        NOTHING,
                        (sib, proc) -> compileProcessor(proc, "public static int version() { return 2; }")),
                new Change("the sibling's directory removed", false, NOTHING, (sib, proc) -> {
                    try (var files = Files.walk(sib)) {
                        files.sorted(Comparator.reverseOrder())
                                .forEach(p -> p.toFile().delete());
                    }
                }),
                new Change(
                        "the sibling, after a caller asked the loader for its URLs",
                        false,
                        (sib, l) -> l.getURLs(),
                        (sib, proc) -> Files.write(sib.resolve("sib/S.class"), new byte[] {8})),
                new Change(
                        "the sibling, after a caller looked up a name with ..",
                        false,
                        (sib, l) -> l.getResource("gen/../sib/S.class"),
                        (sib, proc) -> Files.write(sib.resolve("sib/S.class"), new byte[] {9})),
                new Change(
                        "a sibling resource the processors read",
                        false,
                        (sib, l) -> {
                            Files.writeString(sib.resolve("sib/read.txt"), "one");
                            assertThat(l.getResource("sib/read.txt")).isNotNull();
                        },
                        (sib, proc) -> Files.writeString(sib.resolve("other.txt"), "anywhere in it")),
                new Change(
                        "a sibling resource the processors missed, then present",
                        false,
                        (sib, l) -> assertThat(l.getResource("sib/missing.txt")).isNull(),
                        (sib, proc) -> Files.writeString(sib.resolve("sib/missing.txt"), "now")),
                new Change(
                        "a sibling directory the processors listed",
                        false,
                        (sib, l) -> assertThat(l.getResource("sib/")).isNotNull(),
                        (sib, proc) -> Files.write(sib.resolve("sib/T.class"), new byte[] {4})));
    }

    @Test
    void a_pooled_loader_is_kept_exactly_while_what_it_saw_holds(@TempDir Path tmp) throws Exception {
        int i = 0;
        for (Change c : changes()) {
            Path base = tmp.resolve("case" + i++);
            Path sib = writeSibling(base.resolve("sib"));
            Path proc = writeProcessor(base.resolve("proc"));
            List<Path> path = List.of(sib, proc);

            PluginLoaders.Lease first = PluginLoaders.leaseFor(path, ERROR_PRONE);
            URLClassLoader loader = Objects.requireNonNull(first.loader());
            loadProcessors(loader);
            c.look().apply(sib, loader);
            first.release();
            c.edit().apply(sib, proc);

            PluginLoaders.Lease again = PluginLoaders.leaseFor(path, ERROR_PRONE);
            assertThat(again.loader() == loader).as(c.name()).isEqualTo(c.keeps());
            again.release();
        }
    }

    /**
     * The analysis marker is not the loader's: processors read the classpath through javac too, so
     * every change to a classes directory on the path drops the analysis, even one the loader keeps.
     */
    @Test
    void the_analysis_is_dropped_on_every_change_to_the_path(@TempDir Path tmp) throws Exception {
        int i = 0;
        for (Change c : changes()) {
            Path base = tmp.resolve("case" + i++);
            Path sib = writeSibling(base.resolve("sib"));
            Path proc = writeProcessor(base.resolve("proc"));
            Path classes = Files.createDirectories(base.resolve("classes"));
            List<Path> path = List.of(sib, proc);
            PluginLoaders.Lease load = PluginLoaders.leaseFor(path, ERROR_PRONE);
            URLClassLoader loader = Objects.requireNonNull(load.loader());
            loadProcessors(loader);
            c.look().apply(sib, loader);
            Files.createDirectories(base.resolve("work"));
            ZincWorkdir work = ZincWorkdir.of(base.resolve("work"));
            work.markProcessors(path, classes, false, new ApProvenance());
            load.release();
            assertThat(work.processorsChanged(path, classes))
                    .as("%s: unchanged", c.name())
                    .isFalse();

            c.edit().apply(sib, proc);

            boolean emptyDirectory = c.name().startsWith("an empty directory");
            assertThat(work.processorsChanged(path, classes)).as(c.name()).isEqualTo(!emptyDirectory);
        }
    }

    /**
     * End to end: a module whose processor path is its classpath, a sibling's classes and Error
     * Prone's (here a plugin of its name), recompiles in full after the sibling changed (the plugin
     * may have read it through javac), on the loader it had (it loaded nothing from the sibling).
     */
    @Test
    void an_edit_of_a_sibling_recompiles_the_module_on_the_loader_it_had(@TempDir Path tmp) throws Exception {
        Path sib = writeSibling(tmp.resolve("sib"));
        Path proc = writePlugin(tmp.resolve("proc"));
        Path src = tmp.resolve("src/m");
        Files.createDirectories(src);
        Files.writeString(src.resolve("A.java"), "package m; public class A { int a() { return 1; } }");
        Files.writeString(src.resolve("B.java"), "package m; public class B { int b() { return 2; } }");
        List<Path> sources = List.of(src.resolve("A.java"), src.resolve("B.java"));
        JavaCompileJob job = new JavaCompileJob(
                sources,
                List.of(sib, proc),
                tmp.resolve("classes"),
                tmp.resolve("work"),
                tmp.resolve("gen"),
                25,
                ERROR_PRONE,
                List.of(sib, proc));

        ZincJavaCompiler.Result first = ZincJavaCompiler.compileJava(job);
        assertThat(first.success()).as("%s", first.diagnostics()).isTrue();
        PluginLoaders.Lease held = PluginLoaders.leaseFor(List.of(sib, proc), ERROR_PRONE);
        URLClassLoader loader = Objects.requireNonNull(held.loader());
        held.release();

        Path s = tmp.resolve("sib-src/sib/S.java");
        Files.writeString(s, "package sib; public class S { public int more() { return 3; } }");
        FixtureJavac.compile(sib, s);
        Files.writeString(src.resolve("A.java"), "package m; public class A { int a() { return 4; } }");
        ZincJavaCompiler.Result second = ZincJavaCompiler.compileJava(job);

        assertThat(second.success()).as("%s", second.diagnostics()).isTrue();
        assertThat(second.fullReason()).isEqualTo("annotation processors changed");
        assertThat(second.compiledSources()).containsExactlyInAnyOrderElementsOf(sources);
        PluginLoaders.Lease after = PluginLoaders.leaseFor(List.of(sib, proc), ERROR_PRONE);
        assertThat(after.loader()).as("the loader the first compile used").isSameAs(loader);
        after.release();
    }

    /**
     * Processors read the classpath through javac as well as through their loader: a resource
     * through the Filer and a package's classes through the Elements. Neither passes the loader, so
     * a sibling's edit outside what the loader saw still regenerates what they wrote.
     */
    @Test
    void a_processor_reading_a_sibling_through_javac_sees_its_edits(@TempDir Path tmp) throws Exception {
        Path proc = tmp.resolve("proc");
        Path src = proc.resolveSibling("proc-src/gen");
        Files.createDirectories(src);
        Files.writeString(src.resolve("Gen.java"), "package gen; public @interface Gen {}");
        Files.writeString(src.resolve("ReadProc.java"), """
                package gen;
                import java.io.*;
                import java.util.*;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.*;
                import javax.tools.*;
                @SupportedAnnotationTypes("gen.Gen")
                public class ReadProc extends AbstractProcessor {
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public boolean process(Set<? extends TypeElement> anns, RoundEnvironment env) {
                        for (Element e : env.getElementsAnnotatedWith(Gen.class)) {
                            String v;
                            try {
                                v = processingEnv.getFiler().getResource(StandardLocation.CLASS_PATH, "", "cfg/value.txt")
                                        .getCharContent(true).toString().trim();
                            } catch (IOException x) {
                                v = "none";
                            }
                            PackageElement p = processingEnv.getElementUtils().getPackageElement("sib");
                            int n = p == null ? -1 : p.getEnclosedElements().size();
                            String name = e.getSimpleName() + "Gen";
                            try (Writer w = processingEnv.getFiler().createSourceFile("app." + name, e).openWriter()) {
                                w.write("package app; public class " + name + " { public static final String VALUE = \\\"" + v
                                        + "\\\"; public static final int SIB = " + n + "; }");
                            } catch (IOException x) {
                                throw new UncheckedIOException(x);
                            }
                        }
                        return true;
                    }
                }
                """);
        Files.createDirectories(proc);
        FixtureJavac.compile(proc, src.resolve("Gen.java"), src.resolve("ReadProc.java"));
        Path services = proc.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.ReadProc\n");

        Path sib = writeSibling(tmp.resolve("sib"));
        Files.createDirectories(sib.resolve("cfg"));
        Files.writeString(sib.resolve("cfg/value.txt"), "one");
        Path a = tmp.resolve("src/app/A.java");
        Files.createDirectories(a.getParent());
        Files.writeString(a, "package app; @gen.Gen public class A { String v = AGen.VALUE; }");
        List<Path> cp = List.of(proc, sib);
        JavaCompileJob job = new JavaCompileJob(
                List.of(a), cp, tmp.resolve("out"), tmp.resolve("wd"), tmp.resolve("gensrc"), 17, List.of(), cp);
        Path generated = tmp.resolve("gensrc/app/AGen.java");

        ZincJavaCompiler.Result first = ZincJavaCompiler.compileResident(job);
        assertThat(first.success()).as("%s", first.diagnostics()).isTrue();
        assertThat(Files.readString(generated)).contains("VALUE = \"one\"", "SIB = 1;");

        Files.writeString(sib.resolve("cfg/value.txt"), "two");
        ZincJavaCompiler.Result second = ZincJavaCompiler.compileResident(job);
        assertThat(second.success()).as("%s", second.diagnostics()).isTrue();
        assertThat(Files.readString(generated))
                .as("the resource read through the Filer")
                .contains("VALUE = \"two\"");

        Path t = tmp.resolve("sib-src/sib/T.java");
        Files.writeString(t, "package sib; public class T {}");
        FixtureJavac.compile(sib, t);
        ZincJavaCompiler.Result third = ZincJavaCompiler.compileResident(job);
        assertThat(third.success()).as("%s", third.diagnostics()).isTrue();
        assertThat(Files.readString(generated))
                .as("the package listed through the Elements")
                .contains("SIB = 2;");
    }

    /**
     * A javac plugin on the processor path, as Error Prone and NullAway are, reads a sibling's
     * annotations through javac's symbols: annotating the sibling's class reruns it over the
     * module's sources, which here fails the compile.
     */
    @Test
    void a_plugin_reading_a_sibling_annotation_through_javac_reruns(@TempDir Path tmp) throws Exception {
        Path plugin = tmp.resolve("plugin");
        Path src = plugin.resolveSibling("plugin-src/chk/SibCheck.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package chk;
                import com.sun.source.util.*;
                import javax.lang.model.element.*;
                import javax.tools.Diagnostic;
                public class SibCheck implements Plugin {
                    public String getName() { return "SibCheck"; }
                    public void init(JavacTask task, String... args) {
                        task.addTaskListener(new TaskListener() {
                            public void finished(TaskEvent e) {
                                if (e.getKind() != TaskEvent.Kind.ANALYZE) return;
                                TypeElement s = task.getElements().getTypeElement("sib.S");
                                if (s == null) return;
                                for (AnnotationMirror m : s.getAnnotationMirrors()) {
                                    if (m.getAnnotationType().toString().equals("sib.Bad")) {
                                        Trees.instance(task).printMessage(Diagnostic.Kind.ERROR,
                                                "sib.S is @Bad", e.getCompilationUnit(), e.getCompilationUnit());
                                    }
                                }
                            }
                        });
                    }
                }
                """);
        Files.createDirectories(plugin);
        FixtureJavac.compile(plugin, src);
        Path services = plugin.resolve("META-INF/services/com.sun.source.util.Plugin");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "chk.SibCheck\n");

        Path sib = writeSibling(tmp.resolve("sib"));
        Path m = tmp.resolve("src/m/M.java");
        Files.createDirectories(m.getParent());
        Files.writeString(m, "package m; public class M {}");
        List<Path> cp = List.of(plugin, sib);
        JavaCompileJob job = new JavaCompileJob(
                List.of(m),
                cp,
                tmp.resolve("out"),
                tmp.resolve("wd"),
                tmp.resolve("gensrc"),
                17,
                List.of("-Xplugin:SibCheck"),
                cp);

        ZincJavaCompiler.Result first = ZincJavaCompiler.compileResident(job);
        assertThat(first.success()).as("%s", first.diagnostics()).isTrue();

        Path sibSrc = tmp.resolve("sib-src/sib");
        Files.writeString(sibSrc.resolve("Bad.java"), "package sib; public @interface Bad {}");
        Files.writeString(sibSrc.resolve("S.java"), "package sib; @Bad public class S {}");
        FixtureJavac.compile(sib, sibSrc.resolve("Bad.java"), sibSrc.resolve("S.java"));
        ZincJavaCompiler.Result second = ZincJavaCompiler.compileResident(job);

        assertThat(second.success())
                .as("the plugin ran again and saw the annotation")
                .isFalse();
        assertThat(second.diagnostics().toString()).contains("sib.S is @Bad");
    }

    /** A sibling module's classes directory: one class in package {@code sib}. */
    private static Path writeSibling(Path dir) throws Exception {
        Path src = dir.resolveSibling(dir.getFileName() + "-src/sib/S.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package sib; public class S {}");
        Files.createDirectories(dir);
        FixtureJavac.compile(dir, src);
        return dir;
    }

    /** A processor in package {@code gen} that claims nothing: loaded and run, it writes nothing. */
    private static Path writeProcessor(Path dir) throws Exception {
        compileProcessor(dir, "");
        Path services = dir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.GenProc\n");
        return dir;
    }

    /** A javac plugin of Error Prone's name that does nothing. */
    private static Path writePlugin(Path dir) throws Exception {
        Path src = dir.resolveSibling(dir.getFileName() + "-src/chk/Noop.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package chk;
                public class Noop implements com.sun.source.util.Plugin {
                    public String getName() { return "ErrorProne"; }
                    public void init(com.sun.source.util.JavacTask task, String... args) {}
                }
                """);
        Files.createDirectories(dir);
        FixtureJavac.compile(dir, src);
        Path services = dir.resolve("META-INF/services/com.sun.source.util.Plugin");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "chk.Noop\n");
        return dir;
    }

    /** The processor's class into {@code dir}, with {@code member} in its body. */
    private static void compileProcessor(Path dir, String member) throws Exception {
        Path src = dir.resolveSibling(dir.getFileName() + "-src/gen/GenProc.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package gen;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.TypeElement;
                import java.util.Set;
                @SupportedAnnotationTypes("gen.None")
                public class GenProc extends AbstractProcessor {
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        return false;
                    }
                    MEMBER
                }
                """.replace("MEMBER", member));
        Files.createDirectories(dir);
        FixtureJavac.compile(dir, src);
    }
}
