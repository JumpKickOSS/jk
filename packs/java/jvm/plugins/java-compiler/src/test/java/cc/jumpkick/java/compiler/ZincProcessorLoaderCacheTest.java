// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The processor path's classloader is held for the life of the worker instead of being rebuilt for
 * each module, because rebuilding it makes every compile reload the processor's classes from its jar.
 * A build was measured opening one Lombok jar 14,797 times in fifteen seconds, each open followed by
 * a walk of all nine path components to canonicalise it at roughly 92 µs an open on NTFS.
 *
 * <p>What has to survive that reuse is processor freshness: {@code AbstractProcessor.init} is
 * single-shot, so every Zinc cycle needs its own instances even though they now come from
 * already-loaded classes. {@code ZincProcessorLoadingTest.two_loads_share_nothing} pins that for one
 * loader; these pin that the loader is the same one next time, and that a different processor path
 * does not get handed it.
 */
class ZincProcessorLoaderCacheTest {

    @Test
    void the_same_processor_path_is_loaded_once(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));

        ProcessorLoaders.ProcessorLoad first = load(procDir);
        first.release();
        ProcessorLoaders.ProcessorLoad second = load(procDir);

        assertThat(first.any()).isTrue();
        assertThat(second.loader())
                .as("the next compile reuses the warm loader")
                .isSameAs(first.loader());
        second.release();
    }

    /**
     * Processor classes keep static state, so two compiles running at once each hold a loader of
     * their own; neither ever sees the other's.
     */
    @Test
    void compiles_running_at_once_never_share_a_loader(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));

        ProcessorLoaders.ProcessorLoad one = load(procDir);
        ProcessorLoaders.ProcessorLoad two = load(procDir);
        assertThat(two.loader()).isNotSameAs(one.loader());
        one.release();
        two.release();

        ProcessorLoaders.ProcessorLoad again = load(procDir);
        assertThat(again.loader()).as("both stay warm for later compiles").isIn(one.loader(), two.loader());
        again.release();
    }

    /** A module whose processors differ must not be handed the previous module's loader. */
    @Test
    void a_different_processor_path_gets_its_own_loader(@TempDir Path tmp) throws Exception {
        Path one = writeGeneratingProcessor(tmp.resolve("one"));
        Path two = writeGeneratingProcessor(tmp.resolve("two"));

        ProcessorLoaders.ProcessorLoad first = load(one);
        ProcessorLoaders.ProcessorLoad second = load(two);

        assertThat(second.loader()).isNotSameAs(first.loader());
    }

    /** No processor path is not a cache key: it stays the shared empty load. */
    @Test
    void no_processor_path_loads_nothing() {
        assertThat(ProcessorLoaders.processorsFor(List.of()).loader()).isNull();
        assertThat(ProcessorLoaders.processorsFor(List.of()).any()).isFalse();
    }

    /**
     * The reuse under real conditions: two compiles in this JVM against one processor path, each of
     * which must actually run the processor. If a reused loader broke processor freshness the second
     * compile would fail on {@code Cannot call init more than once}, and if it broke discovery the
     * second compile would silently generate nothing.
     */
    @Test
    void a_second_compile_through_the_reused_loader_still_generates(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));

        Path firstOut = compileOnce(tmp, procDir, "first", "a");
        Path secondOut = compileOnce(tmp, procDir, "second", "b");

        assertThat(firstOut.resolve("gen/Generated.class")).exists();
        assertThat(secondOut.resolve("gen/Generated.class")).exists();
    }

    /** A processor whose classes were rewritten under the same path is loaded again, not served from the cache. */
    @Test
    void a_processor_rewritten_in_place_gets_a_fresh_loader(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));
        ProcessorLoaders.ProcessorLoad first = load(procDir);

        Files.writeString(procDir.resolve("note.txt"), "rewritten");

        assertThat(load(procDir).loader()).isNotSameAs(first.loader());
    }

    /**
     * Compiles share a worker: a loader the cache replaces while one compile still holds it must stay
     * open for that compile, and close once its hold ends.
     */
    @Test
    void a_replaced_loader_stays_open_until_the_compile_holding_it_releases_it(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));
        ProcessorLoaders.ProcessorLoad held = load(procDir);
        Files.writeString(procDir.resolve("note.txt"), "rewritten");
        ProcessorLoaders.ProcessorLoad replacement = load(procDir);
        assertThat(replacement.loader()).isNotSameAs(held.loader());

        URLClassLoader heldLoader = Objects.requireNonNull(held.loader());
        // Still loadable: the holder can keep resolving processor classes after the swap.
        assertThat(heldLoader.getResource("META-INF/services/javax.annotation.processing.Processor"))
                .isNotNull();
        held.release();
        assertThat(heldLoader.getResource("META-INF/services/javax.annotation.processing.Processor"))
                .as("closed once its last holder released it")
                .isNull();
        replacement.release();
    }

    /**
     * An idle process closes its idle loaders (their processors' static state can hold the last
     * compiles' trees); a loader a compile still holds stays open, and goes back to the pool when
     * that compile ends; a closed one is never handed out again.
     */
    @Test
    void an_idle_process_closes_its_idle_loaders_and_the_next_compile_loads_afresh(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));
        ProcessorLoaders.ProcessorLoad idle = load(procDir);
        ProcessorLoaders.ProcessorLoad held = load(procDir);
        idle.release();
        URLClassLoader idleLoader = Objects.requireNonNull(idle.loader());
        URLClassLoader heldLoader = Objects.requireNonNull(held.loader());

        assertThat(ProcessorLoaders.retireIdle()).isGreaterThanOrEqualTo(1);
        assertThat(ProcessorLoaders.idleCount()).isZero();
        assertThat(idleLoader.getResource("META-INF/services/javax.annotation.processing.Processor"))
                .as("the idle loader is closed")
                .isNull();
        assertThat(heldLoader.getResource("META-INF/services/javax.annotation.processing.Processor"))
                .as("the held one is not")
                .isNotNull();
        held.release();
        ProcessorLoaders.ProcessorLoad next = load(procDir);
        ProcessorLoaders.ProcessorLoad another = load(procDir);
        assertThat(next.loader()).isSameAs(heldLoader);
        assertThat(another.loader()).as("loaded afresh").isNotSameAs(idleLoader).isNotSameAs(heldLoader);
        assertThat(another.any()).isTrue();
        next.release();
        another.release();
    }

    /**
     * The end of a build keeps one idle loader per processor path, the one a compile returned last,
     * for the next edit, and closes the others: each holds its processors' and plugins' classes.
     */
    @Test
    void a_trim_keeps_the_latest_idle_loader_of_a_path_and_closes_the_others(@TempDir Path tmp) throws Exception {
        Path procDir = writeGeneratingProcessor(tmp.resolve("proc"));
        ProcessorLoaders.ProcessorLoad older = load(procDir);
        ProcessorLoaders.ProcessorLoad latest = load(procDir);
        older.release();
        latest.release();
        URLClassLoader olderLoader = Objects.requireNonNull(older.loader());
        URLClassLoader latestLoader = Objects.requireNonNull(latest.loader());

        ZincJavaCompiler.trimResident();

        assertThat(olderLoader.getResource("META-INF/services/javax.annotation.processing.Processor"))
                .as("the older idle loader is closed")
                .isNull();
        ProcessorLoaders.ProcessorLoad next = load(procDir);
        assertThat(next.loader())
                .as("the next compile gets the latest, still open")
                .isSameAs(latestLoader);
        assertThat(latestLoader.getResource("META-INF/services/javax.annotation.processing.Processor"))
                .isNotNull();
        next.release();
    }

    private static ProcessorLoaders.ProcessorLoad load(Path procDir) throws Exception {
        List<Path> path = List.of(procDir);
        return ProcessorLoaders.processorsFor(path);
    }

    /** One compile of a single source in its own package, returning the class output directory. */
    private static Path compileOnce(Path tmp, Path procDir, String name, String pkg) throws Exception {
        Path src = tmp.resolve(name + "-src/" + pkg + "/A.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, "package " + pkg + "; public class A {}");
        Path classes = tmp.resolve(name + "-classes");
        ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(src),
                List.of(),
                classes,
                tmp.resolve(name + "-work"),
                tmp.resolve(name + "-gen"),
                25,
                List.of(),
                List.of(procDir)));
        assertThat(r.success())
                .as("%s compile failed: %s", name, r.diagnostics())
                .isTrue();
        return classes;
    }

    /**
     * A processor registered through {@code META-INF/services}, generating {@code gen.Generated} on
     * its first round so that whether it ran is observable in the class output. Each call writes its
     * own directory, so two of them are genuinely different processor paths.
     */
    private static Path writeGeneratingProcessor(Path procDir) throws Exception {
        Files.createDirectories(procDir);
        Path src = procDir.resolve("_src/gen/GenProc.java");
        Files.createDirectories(src.getParent());
        Files.writeString(src, """
                package gen;
                import javax.annotation.processing.*;
                import javax.lang.model.SourceVersion;
                import javax.lang.model.element.TypeElement;
                import java.io.Writer;
                import java.util.Set;
                @SupportedAnnotationTypes("*")
                public class GenProc extends AbstractProcessor {
                    private boolean done;
                    public SourceVersion getSupportedSourceVersion() { return SourceVersion.latestSupported(); }
                    public boolean process(Set<? extends TypeElement> a, RoundEnvironment r) {
                        if (done || r.processingOver()) return false;
                        done = true;
                        try (Writer w = processingEnv.getFiler().createSourceFile("gen.Generated").openWriter()) {
                            w.write("package gen; public class Generated {}");
                        } catch (Exception e) {
                            throw new RuntimeException(e);
                        }
                        return false;
                    }
                }
                """);
        FixtureJavac.compile(procDir, src);
        Path services = procDir.resolve("META-INF/services/javax.annotation.processing.Processor");
        Files.createDirectories(services.getParent());
        Files.writeString(services, "gen.GenProc\n");
        return procDir;
    }

    /** A processor path that takes long to load holds up no compile on another path. */
    @Test
    void a_slow_load_does_not_hold_up_another_path(@TempDir Path tmp) throws Exception {
        Path started = tmp.resolve("started");
        Path go = tmp.resolve("go");
        Path slow = Files.createDirectories(tmp.resolve("slow"));
        Path source = Files.writeString(tmp.resolve("Slow.java"), """
                import java.nio.file.*;
                public class Slow extends javax.annotation.processing.AbstractProcessor {
                    static {
                        try {
                            Files.createFile(Path.of("%s"));
                            while (!Files.exists(Path.of("%s"))) Thread.sleep(10);
                        } catch (Exception e) {
                            throw new IllegalStateException(e);
                        }
                    }
                    public boolean process(java.util.Set<? extends javax.lang.model.element.TypeElement> a,
                            javax.annotation.processing.RoundEnvironment r) {
                        return false;
                    }
                }
                """.formatted(
                        started.toString().replace("\\", "/"), go.toString().replace("\\", "/")));
        assertThat(ToolProvider.getSystemJavaCompiler()
                        .run(null, null, null, "-proc:none", "-d", slow.toString(), source.toString()))
                .isZero();
        Path services = Files.createDirectories(slow.resolve("META-INF/services"));
        Files.writeString(services.resolve("javax.annotation.processing.Processor"), "Slow\n");
        Path quick = writeGeneratingProcessor(tmp.resolve("quick"));
        ExecutorService compiles = Executors.newFixedThreadPool(2);
        try {
            Future<ProcessorLoaders.ProcessorLoad> first = compiles.submit(() -> load(slow));
            try {
                while (!Files.exists(started) && !first.isDone()) Thread.sleep(10);
                compiles.submit(() -> load(quick)).get(60, TimeUnit.SECONDS).release();
                assertThat(first.isDone()).isFalse();
            } finally {
                Files.createFile(go);
            }
            first.get(60, TimeUnit.SECONDS).release();
        } finally {
            compiles.shutdownNow();
        }
    }
}
