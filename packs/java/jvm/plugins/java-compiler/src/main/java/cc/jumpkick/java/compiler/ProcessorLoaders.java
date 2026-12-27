// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import com.sun.source.util.JavacTask;
import java.io.IOException;
import java.lang.reflect.Field;
import java.net.MalformedURLException;
import java.net.URISyntaxException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.CodeSource;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.ServiceConfigurationError;
import java.util.ServiceLoader;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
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
        /**
         * {@link ZincWorkdir#sightDigest} of the path over the loader's {@link PooledLoader#sight}
         * when its last compile ended: the next compile is handed this loader only while the path
         * still digests to it. Null until a compile has released it.
         */
        private @Nullable String released;
        /** What the loader had seen when its compile was handed it, and the path's digest over that. */
        private ZincWorkdir.@Nullable Sight acquiredSight;

        private @Nullable String acquired;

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

        /**
         * What the processors on this loader could see of its path so far ({@link
         * PooledLoader#sight}); null, everything, for {@link #none()}.
         */
        ZincWorkdir.@Nullable Sight sight() {
            return loader == null ? null : loader.sight();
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
            if (!idle || pool == null) return;
            try {
                // A path that moved under the compile, as far as the loader had seen it then, may
                // have left it holding what is no longer there: it goes.
                if (acquired == null || !acquired.equals(ZincWorkdir.sightDigest(pool.path, acquiredSight))) {
                    retire();
                    return;
                }
                released = ZincWorkdir.sightDigest(pool.path, sight());
            } catch (IOException | RuntimeException unreadable) {
                retire();
                return;
            }
            returnToPool(this);
        }

        /** Note what the loader has seen as its compile is handed it, and the path's digest over that. */
        private ProcessorLoad handedOut(List<Path> path, @Nullable String digest) {
            acquiredSight = sight();
            try {
                acquired = digest != null ? digest : ZincWorkdir.sightDigest(path, acquiredSight);
            } catch (IOException | RuntimeException unreadable) {
                acquired = null;
            }
            return acquire();
        }

        /** Whether the path still reads, as far as this loader's processors could see, as it did when it was released. */
        private boolean stillSees(List<Path> path) {
            if (released == null) return false;
            try {
                return released.equals(ZincWorkdir.sightDigest(path, sight()));
            } catch (IOException | RuntimeException unreadable) {
                return false;
            }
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
     * that compiles of different modules running at once would otherwise share. Read and
     * changed under the cache's lock.
     */
    static final class Pool {
        final List<Path> path;
        final ArrayDeque<ProcessorLoad> idle = new ArrayDeque<>();

        Pool(List<Path> path) {
            this.path = path;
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

    /**
     * The loader for {@code processorPath}, built once per worker and reused while the path still
     * reads, as far as the loader's processors could see it ({@link PooledLoader#sight}), as it did
     * when its last compile ended: a processor jar is read from the immutable dependency store, but
     * a sibling module's classes directory is rewritten in place, and a loader that defined a class
     * from its previous content would generate the previous code. A classes directory the loader
     * served nothing from moves it only where a name it looked up could now be found; an edit of a
     * module on a classpath that holds Lombok, the whole of which is then the processor path, keeps
     * the loader. Only the loader: what the processors read through javac rather than through it
     * (the Filer, the Elements) is the analysis's to judge, on every directory whole ({@link
     * ZincWorkdir#processorDigest(List, Path)}).
     *
     * <p>Reuse is bounded by that digest, not the job: the engine keeps a worker for a short linger
     * after its build, and a later build's processor path is digested the same way, so a loader
     * outlives its build only while the path still reads as what it loaded.
     *
     * <p>The cache's lock is held only to take a loader from its pool: reading a path and loading
     * its processors take long, and a compile on another path does not wait for them.
     */
    static ProcessorLoad processorsFor(List<Path> processorPath) {
        if (processorPath == null || processorPath.isEmpty()) return ProcessorLoad.none();
        List<Path> key = List.copyOf(processorPath);
        Pool pool = pool(key);
        for (ProcessorLoad idle; (idle = takeIdle(pool)) != null; ) {
            if (idle.stillSees(key)) return idle.handedOut(key, idle.released);
            idle.retire();
        }
        // A pool evicted meanwhile takes this loader back no more: it closes with its compile.
        return loadProcessors(key, pool).handedOut(key, null);
    }

    private static synchronized Pool pool(List<Path> key) {
        Pool pool = PROCESSOR_LOADERS.get(key);
        if (pool == null) {
            pool = new Pool(key);
            PROCESSOR_LOADERS.put(key, pool);
        }
        return pool;
    }

    /** A loader of {@code pool} no compile holds, now the caller's; null when none is idle. */
    private static synchronized @Nullable ProcessorLoad takeIdle(Pool pool) {
        return pool.idle.pollFirst();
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
        PooledLoader loader = new PooledLoader(urls, processorPath);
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
            throw unusable(e);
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
            throw unusable(e);
        } catch (LinkageError e) {
            throw unlinkable(e);
        }
        return processors;
    }

    /** A processor that is registered and not there, or whose constructor or class initialiser threw. */
    private static IllegalStateException unusable(ServiceConfigurationError e) {
        Throwable cause = e.getCause();
        return new IllegalStateException(
                "broken annotation processor registration: " + e.getMessage()
                        + (cause == null ? "" : ProcessorFailure.wayOut() + "\n" + ZincJavaCompiler.trace(cause)),
                e);
    }

    /**
     * A processor whose class does not link on the processor path (a class it needs is on no entry
     * of it): named, as a compile failure, not an {@link Error} past every catch of the compile.
     */
    static IllegalStateException unlinkable(LinkageError e) {
        if (e instanceof UnsupportedClassVersionError) {
            return new IllegalStateException(
                    "an annotation processor on the processor path is built for a newer JDK than the one that"
                            + " compiles (" + e.getMessage() + "): take a version of it for JDK "
                            + Runtime.version().feature(),
                    e);
        }
        return new IllegalStateException(
                "an annotation processor on the processor path cannot load (" + e + "): a class it needs is"
                        + " not on the processor path; add its dependency there, or turn processing off"
                        + " with -proc:none",
                e);
    }

    /**
     * A processor path's loader. Parent is the platform loader so {@link Processor} resolves, but
     * {@link ServiceLoader} does not inherit {@code META-INF/services} registrations from the worker
     * classpath — those are not on the user's {@code -processorpath}.
     *
     * <p>It keeps the classes it defined so that a released compile's static caches can be emptied
     * ({@link PluginCaches}), and what its processors could see of the classes directories on its
     * path ({@link #sight}): the directories it served a class or a resource from, and the package
     * directories it looked a name up in. A class or resource it is asked for comes from the first
     * entry that has it, so a directory it served nothing from changes what it would load only where
     * one of those names appears. A caller that asks for its URLs could read any entry itself, and
     * a name it cannot place in one package directory ({@code ..}, a leading slash) could be any
     * file: either counts every directory as served.
     */
    static final class PooledLoader extends URLClassLoader {
        static {
            ClassLoader.registerAsParallelCapable();
        }

        private final List<Class<?>> defined = new ArrayList<>();
        private int scanned;
        /** The static cache fields found in {@link #defined} up to {@link #scanned}; read and grown by {@link PluginCaches} only. */
        final List<Field> caches = new ArrayList<>();

        /** The classes directories on the path, absolute and normal. */
        private final List<Path> dirs;
        /** The directories a class or resource was served from. */
        private final Set<Path> served = ConcurrentHashMap.newKeySet();
        /** The package directories a name was looked up in, lower-cased ({@link ZincWorkdir.Sight}). */
        private final Set<String> packages = ConcurrentHashMap.newKeySet();
        /** Whether a caller could have read any entry itself. */
        private volatile boolean unbounded;

        PooledLoader(URL[] urls, List<Path> path) {
            super(urls, ClassLoader.getPlatformClassLoader());
            List<Path> d = new ArrayList<>();
            for (Path p : path) {
                if (Files.isDirectory(p)) d.add(p.toAbsolutePath().normalize());
            }
            this.dirs = List.copyOf(d);
        }

        @Override
        protected Class<?> findClass(String name) throws ClassNotFoundException {
            lookedUp(name.replace('.', '/') + ".class");
            Class<?> c = super.findClass(name);
            CodeSource source = c.getProtectionDomain().getCodeSource();
            if (source != null) servedFrom(source.getLocation());
            synchronized (defined) {
                defined.add(c);
            }
            return c;
        }

        @Override
        public @Nullable URL findResource(String name) {
            lookedUp(name);
            URL url = super.findResource(name);
            servedFrom(url);
            return url;
        }

        @Override
        public Enumeration<URL> findResources(String name) throws IOException {
            lookedUp(name);
            List<URL> found = Collections.list(super.findResources(name));
            for (URL url : found) servedFrom(url);
            return Collections.enumeration(found);
        }

        @Override
        public URL[] getURLs() {
            unbounded = true;
            return super.getURLs();
        }

        /**
         * What the processors could see of the path so far: every directory when a caller could
         * have read past the loader, else the directories served from and the packages looked in.
         */
        ZincWorkdir.@Nullable Sight sight() {
            if (unbounded) return null;
            return new ZincWorkdir.Sight(Set.copyOf(served), Set.copyOf(packages));
        }

        private void lookedUp(String name) {
            if (dirs.isEmpty()) return;
            String n = name.endsWith("/") ? name.substring(0, name.length() - 1) : name;
            if (n.startsWith("/")
                    || n.contains("//")
                    || n.contains("\\")
                    || ("/" + n + "/").contains("/../")
                    || ("/" + n + "/").contains("/./")) {
                unbounded = true;
                return;
            }
            int slash = n.lastIndexOf('/');
            packages.add((slash < 0 ? "" : n.substring(0, slash)).toLowerCase(Locale.ROOT));
            // A name may be a directory's: what is under it is what a caller would list.
            if (name.endsWith("/") || !n.contains(".")) packages.add(n.toLowerCase(Locale.ROOT));
        }

        private void servedFrom(@Nullable URL url) {
            if (url == null || dirs.isEmpty() || !"file".equals(url.getProtocol())) return;
            Path at;
            try {
                at = Path.of(url.toURI()).toAbsolutePath().normalize();
            } catch (URISyntaxException | IllegalArgumentException unplaceable) {
                unbounded = true;
                return;
            }
            for (Path d : dirs) {
                if (at.startsWith(d)) served.add(d);
            }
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
