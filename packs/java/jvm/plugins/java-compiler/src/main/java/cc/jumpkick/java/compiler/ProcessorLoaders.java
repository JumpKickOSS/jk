// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import com.sun.source.util.JavacTask;
import java.io.IOException;
import java.lang.reflect.Field;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.ServiceConfigurationError;
import java.util.ServiceLoader;
import javax.annotation.processing.Processor;
import org.jspecify.annotations.Nullable;

/**
 * The annotation processors' class loaders a compile worker keeps: one pool per processor path
 * and digest, leased to one compile at a time, bounded and evicting, and a fresh processor set per
 * javac task. Split from {@link ZincJavaCompiler}, which asks it for a compile's loader.
 */
final class ProcessorLoaders {

    private ProcessorLoaders() {}

    /**
     * The processor path's classloader, shared by every compile that asks for that path. Holds no
     * {@link Processor} instances: each javac round loads its own (see {@link #freshProcessors}).
     *
     * <p>Leased, because compiles share a worker: a compile {@link #acquire acquires} the loader for
     * its whole run and {@link #release releases} it at the end, and a loader the cache drops (an
     * evicted path, a path whose contents changed) is {@link #retire retired} and closes only when
     * its last lease ends, never under a compile still loading processor classes from it.
     */
    static final class ProcessorLoad {
        private static final ProcessorLoad NONE = new ProcessorLoad(false, null, null);

        private final boolean any;
        private final @Nullable PooledLoader loader;
        /** The pool this loader goes back to when its compile ends; null for {@link #none()}. */
        private final @Nullable Pool pool;

        private int leases;
        private boolean retired;

        ProcessorLoad(boolean any, @Nullable PooledLoader loader, @Nullable Pool pool) {
            this.any = any;
            this.loader = loader;
            this.pool = pool;
        }

        static ProcessorLoad none() {
            return NONE;
        }

        boolean any() {
            return any;
        }

        @Nullable
        URLClassLoader loader() {
            return loader;
        }

        /** Hold the loader for one compile; pair with {@link #release}. */
        synchronized ProcessorLoad acquire() {
            leases++;
            return this;
        }

        /**
         * End one compile's hold: back to its pool for the next compile, holding nothing of the one
         * that ended ({@link PluginCaches}), or closed if retired.
         */
        void release() {
            boolean idle;
            synchronized (this) {
                if (leases > 0) leases--;
                if (retired) {
                    if (leases == 0) close();
                    return;
                }
                idle = leases == 0;
                if (idle && loader != null) PluginCaches.empty(loader);
            }
            if (idle && pool != null) returnToPool(this);
        }

        /** The cache no longer hands this loader out: close it once nothing holds it. */
        synchronized void retire() {
            retired = true;
            if (leases == 0) close();
        }

        private void close() {
            if (loader == null) return;
            try {
                loader.close();
            } catch (IOException ignored) {
                // nothing is compiling against it any more; unload is best-effort
            }
        }
    }

    /**
     * The loaders of one processor path at one digest, idle ones waiting for the next compile. Each
     * compile holds a loader of its own: processor classes keep static state (caches, registries)
     * that compiles of different modules running at once would otherwise share. Built under the
     * cache's lock and read under it.
     */
    static final class Pool {
        final String digest;
        final ArrayDeque<ProcessorLoad> idle = new ArrayDeque<>();

        Pool(String digest) {
            this.digest = digest;
        }

        void retireAll() {
            for (ProcessorLoad l : idle) l.retire();
            idle.clear();
        }
    }

    /** Idle loaders one pool keeps; more than this many compiles at once close their extras when done. */
    private static final int IDLE_PER_POOL = 4;

    private static synchronized void returnToPool(ProcessorLoad load) {
        Pool pool = Objects.requireNonNull(load.pool);
        boolean current = PROCESSOR_LOADERS.containsValue(pool);
        if (current && pool.idle.size() < IDLE_PER_POOL) pool.idle.addFirst(load);
        else load.retire();
    }

    /**
     * How many distinct processor paths a worker keeps loaders for before evicting the oldest. A
     * workspace compiling many modules at once can have that many paths in flight; an evicted one
     * is only reloaded, never closed under a compile.
     */
    private static final int PROCESSOR_LOADER_CAP = 16;

    /**
     * One loader per processor path, reused by every compile in the job that asks for that path.
     *
     * <p>Building it per compile means each module loads the processor's classes from its jar from
     * scratch. That is close to free on Linux and brutal on NTFS: a build was measured opening one
     * Lombok jar 14,797 times in fifteen seconds, and every open is followed by a walk of all nine
     * path components to canonicalise it, at roughly 92 µs an open against 4 µs on ext4.
     *
     * <p>Bounded and evicting, because a workspace may use several processor paths and a loader that
     * nothing will ask for again should not be held open. Access is synchronized, and the loader
     * handed out is leased ({@link ProcessorLoad#acquire}): compiles share the worker, and a loader
     * dropped from the cache closes only after the last compile using it has finished.
     */
    private static final LinkedHashMap<List<Path>, Pool> PROCESSOR_LOADERS = new LinkedHashMap<>(8, 0.75f, true) {
        @Override
        protected boolean removeEldestEntry(Map.Entry<List<Path>, Pool> eldest) {
            if (size() <= PROCESSOR_LOADER_CAP) return false;
            eldest.getValue().retireAll();
            return true;
        }
    };

    /**
     * Closes every idle loader (a loader a compile holds closes when that compile ends): what a
     * process that has stayed idle gives back. A processor's static state outlives its compile in
     * an idle loader, and some of it holds the compile's trees: Lombok's field augments
     * ({@code lombok.javac.JavacAugments}) are weak maps whose values point back at their keys, so
     * every compile that ran Lombok on the loader stayed reachable (on jk's own tree, about 260 MB
     * of javac trees and symbols after a cold build). The next compile of a path loads it afresh.
     * How many were closed.
     */
    static synchronized int retireIdle() {
        int n = 0;
        for (Pool pool : PROCESSOR_LOADERS.values()) {
            n += pool.idle.size();
            pool.retireAll();
        }
        return n;
    }

    /**
     * Closes the idle loaders of each pool but the one a compile returned last: what the end of a
     * build gives back. Each loader holds its processors' and plugins' classes (Error Prone and
     * NullAway among them, {@link SharedProcessorPath}) and their compiled code; the next edit
     * compiles on the warm one, and a wide build after it loads the rest again. How many were
     * closed.
     */
    static synchronized int retireIdleButLatest() {
        int n = 0;
        for (Pool pool : PROCESSOR_LOADERS.values()) {
            while (pool.idle.size() > 1) {
                pool.idle.pollLast().retire();
                n++;
            }
        }
        return n;
    }

    /** Test seam: how many loaders sit idle across the pools. */
    static synchronized int idleCount() {
        int n = 0;
        for (Pool pool : PROCESSOR_LOADERS.values()) n += pool.idle.size();
        return n;
    }

    /** A cached loader with the {@link ZincWorkdir#processorDigest} of the path it loaded. */

    /**
     * The loader for {@code processorPath}, built once per worker and reused while the path's
     * contents still digest to {@code processorDigest}: a processor jar is read from the immutable
     * dependency store, but a sibling module's classes directory is rewritten in place, and a loader
     * over its previous classes would generate the previous code.
     *
     * <p>Reuse is bounded by the digest, not the job: the engine keeps a worker for a short linger
     * after its build, and a later build's processor path is digested the same way, so a loader
     * outlives its build only while the path still reads as what it loaded.
     */
    static synchronized ProcessorLoad processorsFor(List<Path> processorPath, String processorDigest) {
        if (processorPath == null || processorPath.isEmpty()) return ProcessorLoad.none();
        List<Path> key = List.copyOf(processorPath);
        Pool pool = PROCESSOR_LOADERS.get(key);
        if (pool != null && !pool.digest.equals(processorDigest)) {
            pool.retireAll();
            PROCESSOR_LOADERS.remove(key);
            pool = null;
        }
        if (pool == null) {
            pool = new Pool(processorDigest);
            PROCESSOR_LOADERS.put(key, pool);
        }
        ProcessorLoad idle = pool.idle.pollFirst();
        return (idle != null ? idle : loadProcessors(key, pool)).acquire();
    }

    private static ProcessorLoad loadProcessors(List<Path> processorPath, Pool pool) {
        if (processorPath == null || processorPath.isEmpty()) return ProcessorLoad.none();
        URL[] urls = new URL[processorPath.size()];
        for (int i = 0; i < processorPath.size(); i++) {
            try {
                urls[i] = processorPath.get(i).toUri().toURL();
            } catch (MalformedURLException e) {
                throw new IllegalArgumentException("bad processor path entry: " + processorPath.get(i), e);
            }
        }
        PooledLoader loader = processorClassLoader(urls);
        // Full iteration, not a hasNext() probe: hasNext validates only the FIRST services entry
        // (it loads the provider class without instantiating), so a jar whose second entry is
        // broken would otherwise blow up mid-Zinc-compile as a raw ServiceConfigurationError.
        // Fail fast here instead, where compile()'s RuntimeException catch turns it into a
        // diagnosed Result. The instances are discarded — per-cycle sets come from
        // freshProcessors, because AbstractProcessor.init is single-shot.
        boolean any;
        try {
            any = false;
            for (Processor ignored : ServiceLoader.load(Processor.class, loader)) any = true;
        } catch (ServiceConfigurationError e) {
            try {
                loader.close();
            } catch (IOException ignored) {
                // loader teardown is best-effort on the failure path
            }
            throw new IllegalStateException("broken annotation processor registration: " + e.getMessage(), e);
        } catch (LinkageError e) {
            try {
                loader.close();
            } catch (IOException ignored) {
                // loader teardown is best-effort on the failure path
            }
            throw unlinkable(e);
        }
        return new ProcessorLoad(any, loader, pool);
    }

    /**
     * A new {@link Processor} instance set per Zinc cycle (each cycle is its own {@link JavacTask};
     * within one task javac's real annotation rounds correctly reuse these instances, per the
     * processor contract). {@link javax.annotation.processing.AbstractProcessor#init} is single-shot
     * — it throws {@code "Cannot call init more than once."} — so a set handed to one task is never
     * reusable by the next cycle. Do not move this inside the task. Package-private so a test can
     * pin that two loads share nothing.
     */
    static List<Processor> freshProcessors(URLClassLoader loader) {
        List<Processor> processors = new ArrayList<>();
        try {
            for (Processor p : ServiceLoader.load(Processor.class, loader)) processors.add(p);
        } catch (ServiceConfigurationError e) {
            // SCE extends Error and would sail past every catch in compile(), potentially after a
            // cycle already wrote class files without persistAnalysis. loadProcessors fails fast
            // for entries broken at load time; this guards ones that break mid-compile (a jar
            // rewritten under us).
            throw new IllegalStateException("broken annotation processor registration: " + e.getMessage(), e);
        } catch (LinkageError e) {
            throw unlinkable(e);
        }
        return processors;
    }

    /**
     * A processor whose class does not link on the processor path (a class it needs is on no entry
     * of it): named, as a compile failure, not an {@link Error} past every catch of the compile.
     */
    static IllegalStateException unlinkable(LinkageError e) {
        return new IllegalStateException(
                "an annotation processor on the processor path cannot load (" + e + "): a class it needs is"
                        + " not on the processor path; add its dependency there, or turn processing off"
                        + " with -proc:none",
                e);
    }

    /**
     * Processor-path loader. Parent is the platform loader so {@link Processor} resolves, but
     * {@link ServiceLoader} does not inherit {@code META-INF/services} registrations from the
     * worker classpath — those are not on the user's {@code -processorpath}.
     */
    static PooledLoader processorClassLoader(URL[] urls) {
        return new PooledLoader(urls);
    }

    /**
     * A processor path's loader, which keeps the classes it defined so that a released compile's
     * static caches can be emptied ({@link PluginCaches}).
     */
    static final class PooledLoader extends URLClassLoader {
        static {
            ClassLoader.registerAsParallelCapable();
        }

        private final List<Class<?>> defined = new ArrayList<>();
        private int scanned;
        /** The static cache fields found in {@link #defined} up to {@link #scanned}; read and grown by {@link PluginCaches} only. */
        final List<Field> caches = new ArrayList<>();

        PooledLoader(URL[] urls) {
            super(urls, ClassLoader.getPlatformClassLoader());
        }

        @Override
        protected Class<?> findClass(String name) throws ClassNotFoundException {
            Class<?> c = super.findClass(name);
            synchronized (defined) {
                defined.add(c);
            }
            return c;
        }

        /** The classes defined since the last call, now counted as scanned. */
        List<Class<?>> definedSinceScan() {
            synchronized (defined) {
                List<Class<?>> fresh = List.copyOf(defined.subList(scanned, defined.size()));
                scanned = defined.size();
                return fresh;
            }
        }
    }
}
