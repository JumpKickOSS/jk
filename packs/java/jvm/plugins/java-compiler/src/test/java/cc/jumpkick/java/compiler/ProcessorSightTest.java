// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Comparator;
import java.util.List;
import java.util.Objects;
import java.util.Set;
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

    @AfterEach
    void closeIdle() {
        ProcessorLoaders.retireIdle();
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

    private static final Look NOTHING = (sib, l) -> {};

    private static List<Change> changes() {
        return List.of(
                new Change("a sibling class rewritten", true, NOTHING, (sib, proc) -> Files.write(
                        sib.resolve("sib/S.class"), new byte[] {1, 2, 3})),
                new Change("a sibling class added", true, NOTHING, (sib, proc) -> Files.write(
                        sib.resolve("sib/T.class"), new byte[] {4})),
                new Change("a sibling package added", true, NOTHING, (sib, proc) -> {
                    Files.createDirectories(sib.resolve("other"));
                    Files.write(sib.resolve("other/U.class"), new byte[] {5});
                }),
                new Change("a sibling class removed", true, NOTHING, (sib, proc) ->
                        Files.delete(sib.resolve("sib/S.class"))),
                new Change("an empty directory named as the processor's package", true, NOTHING, (sib, proc) ->
                        Files.createDirectories(sib.resolve("gen"))),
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
                new Change("a file in the served processor directory", false, NOTHING, (sib, proc) ->
                        Files.writeString(proc.resolve("note.txt"), "rewritten")),
                new Change("the processor's class rewritten", false, NOTHING, (sib, proc) ->
                        compileProcessor(proc, "public static int version() { return 2; }")),
                new Change("the sibling's directory removed", false, NOTHING, (sib, proc) -> {
                    try (var files = Files.walk(sib)) {
                        files.sorted(Comparator.reverseOrder()).forEach(p -> p.toFile().delete());
                    }
                }),
                new Change("the sibling, after a caller asked the loader for its URLs", false,
                        (sib, l) -> l.getURLs(),
                        (sib, proc) -> Files.write(sib.resolve("sib/S.class"), new byte[] {8})),
                new Change("the sibling, after a caller looked up a name with ..", false,
                        (sib, l) -> l.getResource("gen/../sib/S.class"),
                        (sib, proc) -> Files.write(sib.resolve("sib/S.class"), new byte[] {9})),
                new Change("a sibling resource the processors read", false,
                        (sib, l) -> {
                            Files.writeString(sib.resolve("sib/read.txt"), "one");
                            assertThat(l.getResource("sib/read.txt")).isNotNull();
                        },
                        (sib, proc) -> Files.writeString(sib.resolve("other.txt"), "anywhere in it")),
                new Change("a sibling resource the processors missed, then present", false,
                        (sib, l) -> assertThat(l.getResource("sib/missing.txt")).isNull(),
                        (sib, proc) -> Files.writeString(sib.resolve("sib/missing.txt"), "now")),
                new Change("a sibling directory the processors listed", false,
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

            ProcessorLoaders.ProcessorLoad first = ProcessorLoaders.processorsFor(path);
            URLClassLoader loader = Objects.requireNonNull(first.loader());
            assertThat(ProcessorLoaders.freshProcessors(loader)).hasSize(1);
            c.look().apply(sib, loader);
            first.release();
            c.edit().apply(sib, proc);

            ProcessorLoaders.ProcessorLoad again = ProcessorLoaders.processorsFor(path);
            assertThat(again.loader() == loader).as(c.name()).isEqualTo(c.keeps());
            again.release();
        }
    }

    /** The analysis marker holds the same line: what the last compile's processors saw is what moves it. */
    @Test
    void the_analysis_is_dropped_exactly_when_what_the_processors_saw_moved(@TempDir Path tmp) throws Exception {
        int i = 0;
        for (Change c : changes()) {
            Path base = tmp.resolve("case" + i++);
            Path sib = writeSibling(base.resolve("sib"));
            Path proc = writeProcessor(base.resolve("proc"));
            Path classes = Files.createDirectories(base.resolve("classes"));
            List<Path> path = List.of(sib, proc);
            ProcessorLoaders.ProcessorLoad load = ProcessorLoaders.processorsFor(path);
            URLClassLoader loader = Objects.requireNonNull(load.loader());
            ProcessorLoaders.freshProcessors(loader);
            c.look().apply(sib, loader);
            Files.createDirectories(base.resolve("work"));
            ZincWorkdir work = ZincWorkdir.of(base.resolve("work"));
            work.markProcessors(path, load.sight(), classes, false, new ApProvenance());
            load.release();
            assertThat(work.processorsChanged(path, classes)).as("%s: unchanged", c.name()).isFalse();

            c.edit().apply(sib, proc);

            assertThat(work.processorsChanged(path, classes)).as(c.name()).isEqualTo(!c.keeps());
        }
    }

    @Test
    void without_a_sight_every_directory_counts_whole(@TempDir Path tmp) throws Exception {
        Path sib = writeSibling(tmp.resolve("sib"));
        Path proc = writeProcessor(tmp.resolve("proc"));
        Path classes = Files.createDirectories(tmp.resolve("classes"));
        Files.createDirectories(tmp.resolve("work"));
        ZincWorkdir work = ZincWorkdir.of(tmp.resolve("work"));
        List<Path> path = List.of(sib, proc);
        work.markProcessors(path, null, classes, false, new ApProvenance());

        Files.write(sib.resolve("sib/S.class"), new byte[] {1});

        assertThat(work.processorsChanged(path, classes)).isTrue();
    }

    /** A partial compile ran the processors over some sources only: what they saw before still counts. */
    @Test
    void a_partial_compile_keeps_what_the_last_one_saw(@TempDir Path tmp) throws Exception {
        Path sib = writeSibling(tmp.resolve("sib"));
        Path proc = writeProcessor(tmp.resolve("proc"));
        Path classes = Files.createDirectories(tmp.resolve("classes"));
        Files.createDirectories(tmp.resolve("work"));
        ZincWorkdir work = ZincWorkdir.of(tmp.resolve("work"));
        List<Path> path = List.of(sib, proc);
        work.markProcessors(path, new ZincWorkdir.Sight(Set.of(), Set.of("sib")), classes, false, new ApProvenance());
        work.markProcessors(path, new ZincWorkdir.Sight(Set.of(), Set.of("gen")), classes, true, new ApProvenance());

        Files.write(sib.resolve("sib/T.class"), new byte[] {1});
        assertThat(work.processorsChanged(path, classes)).as("seen by the first compile").isTrue();

        work.markProcessors(path, new ZincWorkdir.Sight(Set.of(), Set.of("gen")), classes, false, new ApProvenance());
        Files.write(sib.resolve("sib/V.class"), new byte[] {1});
        assertThat(work.processorsChanged(path, classes)).as("a full compile records only its own").isFalse();
    }

    /**
     * End to end: a module whose processor path is its classpath, a sibling's classes and the
     * processor, recompiles incrementally after the sibling changed outside what the processor saw,
     * on the loader it had.
     */
    @Test
    void an_edit_of_a_sibling_keeps_the_module_incremental_and_its_loader(@TempDir Path tmp) throws Exception {
        Path sib = writeSibling(tmp.resolve("sib"));
        Path proc = writeProcessor(tmp.resolve("proc"));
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
                List.of(),
                List.of(sib, proc));

        ZincJavaCompiler.Result first = ZincJavaCompiler.compileJava(job);
        assertThat(first.success()).as("%s", first.diagnostics()).isTrue();
        ProcessorLoaders.ProcessorLoad held = ProcessorLoaders.processorsFor(List.of(sib, proc));
        URLClassLoader loader = Objects.requireNonNull(held.loader());
        held.release();

        Path s = tmp.resolve("sib-src/sib/S.java");
        Files.writeString(s, "package sib; public class S { public int more() { return 3; } }");
        FixtureJavac.compile(sib, s);
        Files.writeString(src.resolve("A.java"), "package m; public class A { int a() { return 4; } }");
        ZincJavaCompiler.Result second = ZincJavaCompiler.compileJava(job);

        assertThat(second.success()).as("%s", second.diagnostics()).isTrue();
        assertThat(second.fullReason()).isEmpty();
        assertThat(second.compiledSources()).contains(src.resolve("A.java")).doesNotContain(src.resolve("B.java"));
        ProcessorLoaders.ProcessorLoad after = ProcessorLoaders.processorsFor(List.of(sib, proc));
        assertThat(after.loader()).as("the loader the first compile used").isSameAs(loader);
        after.release();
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
