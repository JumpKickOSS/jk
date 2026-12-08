// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A pooled processor loader goes back to its pool holding nothing of the compile that used it: the
 * static caches of the classes it defined (here laid out as Error Prone's dataflow caches are, a
 * public cache interface over a class that is not public) are emptied when the compile releases the
 * loader, which stays warm.
 */
class PluginCachesTest {

    @Test
    void a_released_loader_keeps_nothing_in_error_prones_dataflow_caches(@TempDir Path tmp) throws Exception {
        Path path = writeDataFlow(tmp.resolve("ep"));
        ProcessorLoaders.ProcessorLoad load = load(path);
        ClassLoader loader = Objects.requireNonNull(load.loader());
        Class<?> dataFlow = Class.forName("com.google.errorprone.dataflow.DataFlow", true, loader);
        dataFlow.getMethod("fill", Object.class).invoke(null, new Object());
        assertThat(dataFlow.getMethod("held").invoke(null)).isEqualTo(2);

        load.release();

        assertThat(dataFlow.getMethod("held").invoke(null))
                .as("both caches emptied when the compile handed the loader back")
                .isEqualTo(0);
        ProcessorLoaders.ProcessorLoad next = load(path);
        assertThat(next.loader()).as("the loader itself stays warm").isSameAs(loader);
        next.release();
    }

    /** A class defined after a release has its caches found and emptied at the next one. */
    @Test
    void a_cache_of_a_class_loaded_after_a_release_is_emptied_at_the_next(@TempDir Path tmp) throws Exception {
        Path path = writeDataFlow(tmp.resolve("ep"));
        ProcessorLoaders.ProcessorLoad first = load(path);
        ClassLoader loader = Objects.requireNonNull(first.loader());
        first.release();
        ProcessorLoaders.ProcessorLoad second = load(path);
        assertThat(second.loader()).isSameAs(loader);
        Class<?> dataFlow = Class.forName("com.google.errorprone.dataflow.DataFlow", true, loader);
        dataFlow.getMethod("fill", Object.class).invoke(null, new Object());

        second.release();

        assertThat(dataFlow.getMethod("held").invoke(null)).isEqualTo(0);
        ProcessorLoaders.retireIdle();
    }

    private static ProcessorLoaders.ProcessorLoad load(Path path) throws Exception {
        List<Path> p = List.of(path);
        return ProcessorLoaders.processorsFor(p, ZincWorkdir.processorDigest(p));
    }

    /** A processor path whose DataFlow holds two static caches of what a compile left, as Error Prone's does. */
    private static Path writeDataFlow(Path dir) throws Exception {
        Path cache = dir.resolve("_src/com/github/benmanes/caffeine/cache/Cache.java");
        Path impl = dir.resolve("_src/com/github/benmanes/caffeine/cache/Bounded.java");
        Path builder = dir.resolve("_src/com/github/benmanes/caffeine/cache/Caffeine.java");
        Path dataFlow = dir.resolve("_src/com/google/errorprone/dataflow/DataFlow.java");
        for (Path p : List.of(cache, impl, builder, dataFlow)) Files.createDirectories(p.getParent());
        Files.writeString(cache, """
                package com.github.benmanes.caffeine.cache;
                public interface Cache<V> { void put(V v); int size(); void invalidateAll(); }
                """);
        Files.writeString(impl, """
                package com.github.benmanes.caffeine.cache;
                final class Bounded<V> implements Cache<V> {
                    private final java.util.List<V> held = new java.util.ArrayList<>();
                    public void put(V v) { held.add(v); }
                    public int size() { return held.size(); }
                    public void invalidateAll() { held.clear(); }
                }
                """);
        Files.writeString(builder, """
                package com.github.benmanes.caffeine.cache;
                public final class Caffeine {
                    public static <V> Cache<V> build() { return new Bounded<>(); }
                }
                """);
        Files.writeString(dataFlow, """
                package com.google.errorprone.dataflow;
                import com.github.benmanes.caffeine.cache.Cache;
                import com.github.benmanes.caffeine.cache.Caffeine;
                public final class DataFlow {
                    private static final Cache<Object> cfgCache = Caffeine.build();
                    private static final Cache<Object> analysisCache = Caffeine.build();
                    public static void fill(Object compile) { cfgCache.put(compile); analysisCache.put(compile); }
                    public static int held() { return cfgCache.size() + analysisCache.size(); }
                }
                """);
        FixtureJavac.compile(dir, cache, impl, builder, dataFlow);
        return dir;
    }
}
