// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The static caches of the classes a pooled processor loader defined, emptied when the compile
 * that held the loader hands it back ({@link ProcessorLoaders}).
 *
 * <p>A pooled loader outlives its compile so that the next compile runs on the plugin and
 * processor classes already loaded and compiled by the JIT ({@link SharedProcessorPath}); their
 * static fields outlive it too. Error Prone memoizes in static caches keyed or valued by what its
 * compile made (its dataflow's control-flow graphs and analyses, its nullness inference), and each
 * entry reaches javac's symbol table, trees, log and every listener of that compile: on guava 370
 * MiB of live heap stayed in the pack host after its last compile and its test JVMs started beside
 * it (JFR's old-object samples traced 78 of 111 to one such cache, and with it emptied 75 of 107
 * to the next). A cache is a static field whose type has a public {@code invalidateAll()}
 * (Caffeine's and Guava's caches); emptying one is what a fresh loader would have started with,
 * so no compile reads what another left. Each class is scanned once, when the first release after
 * it was defined comes; other static state (a plain map, a weak map whose values point back at
 * their keys) is left to the idle settle, which closes idle loaders.
 */
final class PluginCaches {

    private PluginCaches() {}

    /**
     * Empties every static cache of the classes {@code loader} defined: those found earlier, and
     * those of classes defined since the last call, found now. Called with the loader idle (no
     * compile holds it). How many caches were emptied.
     */
    static int empty(ProcessorLoaders.PooledLoader loader) {
        for (Class<?> c : loader.definedSinceScan()) {
            for (Field f : staticCacheFields(c)) loader.caches.add(f);
        }
        int n = 0;
        for (Field f : loader.caches) {
            if (invalidate(f)) n++;
        }
        return n;
    }

    private static List<Field> staticCacheFields(Class<?> c) {
        Field[] fields;
        try {
            fields = c.getDeclaredFields();
        } catch (LinkageError | SecurityException e) {
            // A class whose field types do not resolve on the path holds no cache we could reach.
            return List.of();
        }
        List<Field> out = new ArrayList<>();
        for (Field f : fields) {
            if (!Modifier.isStatic(f.getModifiers()) || f.getType().isPrimitive()) continue;
            if (publicInvalidateAll(f.getType()) == null) continue;
            try {
                f.setAccessible(true);
                out.add(f);
            } catch (RuntimeException e) {
                // not open to this module: left to the loader's close
            }
        }
        return out;
    }

    private static boolean invalidate(Field f) {
        try {
            Object cache = f.get(null);
            if (cache == null) return false;
            Method m = publicInvalidateAll(cache.getClass());
            if (m == null) return false;
            m.invoke(cache);
            return true;
        } catch (ReflectiveOperationException | RuntimeException | LinkageError e) {
            // A cache that refuses keeps its entries until its loader closes.
            return false;
        }
    }

    /**
     * {@code invalidateAll()} as a public interface of {@code type}, or {@code type} itself when it
     * is one, declares it: a cache's own class is seldom public.
     */
    static @Nullable Method publicInvalidateAll(Class<?> type) {
        Deque<Class<?>> todo = new ArrayDeque<>();
        if (type.isInterface()) todo.add(type);
        for (Class<?> c = type; c != null; c = c.getSuperclass()) todo.addAll(List.of(c.getInterfaces()));
        while (!todo.isEmpty()) {
            Class<?> i = todo.poll();
            if (Modifier.isPublic(i.getModifiers())) {
                try {
                    Method m = i.getMethod("invalidateAll");
                    if (m.getParameterCount() == 0) return m;
                } catch (NoSuchMethodException ignored) {
                    // not on this interface; its super-interfaces may declare it
                }
            }
            todo.addAll(List.of(i.getInterfaces()));
        }
        return null;
    }
}
