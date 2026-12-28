// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.lang.reflect.Field;
import java.net.URISyntaxException;
import java.net.URL;
import java.net.URLClassLoader;
import java.net.URLConnection;
import java.nio.charset.StandardCharsets;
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
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * The class loaders a compile worker keeps for Error Prone: one pool per processor path and digest,
 * leased to one compile at a time, bounded and evicting. Its classes and NullAway's are most of what
 * a compile that runs them loads and has the JIT compile, so a compile that found them warm costs
 * half as much ({@link SharedProcessorPath}).
 *
 * <p>Only Error Prone's: a loader that is used again hands the next compile the static fields the
 * last one left. Error Prone's and NullAway's hold caches and constants, and the caches are emptied
 * between compiles ({@link PluginCaches}). What another plugin or an annotation processor keeps in
 * its own is not known, and some of it decides what the next compile generates, so those load afresh
 * for every javac task ({@link TaskProcessors}), from a loader of their own even where Error Prone is
 * on the same path.
 */
final class PluginLoaders {

    private PluginLoaders() {}

    /** Error Prone's name to {@code -Xplugin}. */
    private static final String ERROR_PRONE = "-Xplugin:ErrorProne";

    /** Where a processor path registers the checks Error Prone runs beside its own. */
    private static final String CHECKERS = "META-INF/services/com.google.errorprone.bugpatterns.BugChecker";

    /** The packages of the checks whose static state is known to carry nothing from compile to compile. */
    private static final List<String> KNOWN_CHECKERS = List.of("com.google.errorprone.", "com.uber.nullaway.");

    /** Whether Error Prone is the one plugin {@code options} run: only its classes are kept. */
    private static boolean runsErrorProneAlone(List<String> options) {
        boolean runs = false;
        for (String o : options) {
            if (!o.startsWith("-Xplugin:")) continue;
            if (!o.equals(ERROR_PRONE) && !o.startsWith(ERROR_PRONE + " ")) return false;
            runs = true;
        }
        return runs;
    }

    /** Whether every check {@code loader}'s path registers is one of {@link #KNOWN_CHECKERS}. */
    private static boolean knownCheckers(PooledLoader loader) throws IOException {
        for (URL url : Collections.list(loader.findResources(CHECKERS))) {
            URLConnection at = url.openConnection();
            // The JDK's cache of jars would hold this one open for the life of the process.
            at.setUseCaches(false);
            try (BufferedReader names =
                    new BufferedReader(new InputStreamReader(at.getInputStream(), StandardCharsets.UTF_8))) {
                boolean known = names.lines()
                        .map(l -> l.replaceFirst("#.*", "").strip())
                        .filter(l -> !l.isEmpty())
                        .allMatch(l -> KNOWN_CHECKERS.stream().anyMatch(l::startsWith));
                if (!known) return false;
            }
        }
        return true;
    }

    /**
     * One compile's hold on a loader of the pool.
     *
     * <p>Leased, because compiles share a worker: a compile {@link #acquire acquires} the loader for
     * its whole run and {@link #release releases} it at the end, and a loader the cache drops (an
     * evicted path, a path whose contents changed) is {@link #retire retired} and closes only when
     * its last lease ends, never under a compile still loading classes from it.
     */
    static final class Lease {
        private static final Lease NONE = new Lease(null, null);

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

        Lease(@Nullable PooledLoader loader, @Nullable Pool pool) {
            this.loader = loader;
            this.pool = pool;
        }

        static Lease none() {
            return NONE;
        }

        /** The loader Error Prone's classes come from; null when this compile runs on no kept one. */
        @Nullable
        URLClassLoader loader() {
            return loader;
        }

        /**
         * What the classes on this loader could see of its path so far ({@link
         * PooledLoader#sight}); null, everything, for {@link #none()}.
         */
        ZincWorkdir.@Nullable Sight sight() {
            return loader == null ? null : loader.sight();
        }

        /** Hold the loader for one compile; pair with {@link #release}. */
        synchronized Lease acquire() {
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
        private Lease handedOut(List<Path> path, @Nullable String digest) {
            acquiredSight = sight();
            try {
                acquired = digest != null ? digest : ZincWorkdir.sightDigest(path, acquiredSight);
            } catch (IOException | RuntimeException unreadable) {
                acquired = null;
            }
            return acquire();
        }

        /** Whether the path still reads, as far as this loader's classes could see, as it did when it was released. */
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
     * compile holds a loader of its own: static caches would otherwise be shared by compiles of
     * different modules running at once. Read and changed under the cache's lock.
     */
    static final class Pool {
        final List<Path> path;
        final ArrayDeque<Lease> idle = new ArrayDeque<>();

        Pool(List<Path> path) {
            this.path = path;
        }

        void retireAll() {
            for (Lease l : idle) l.retire();
            idle.clear();
        }
    }

    /** Idle loaders one pool keeps; more than this many compiles at once close their extras when done. */
    private static final int IDLE_PER_POOL = 4;

    private static synchronized void returnToPool(Lease lease) {
        Pool pool = Objects.requireNonNull(lease.pool);
        boolean current = POOLS.containsValue(pool);
        if (current && pool.idle.size() < IDLE_PER_POOL) pool.idle.addFirst(lease);
        else lease.retire();
    }

    /**
     * How many distinct processor paths a worker keeps loaders for before evicting the oldest. A
     * workspace compiling many modules at once can have that many paths in flight; an evicted one
     * is only reloaded, never closed under a compile.
     */
    private static final int POOL_CAP = 16;

    /**
     * The pools, by processor path. Bounded and evicting, because a workspace may use several
     * processor paths and a loader that nothing will ask for again should not be held open.
     */
    private static final LinkedHashMap<List<Path>, Pool> POOLS = new LinkedHashMap<>(8, 0.75f, true) {
        @Override
        protected boolean removeEldestEntry(Map.Entry<List<Path>, Pool> eldest) {
            if (size() <= POOL_CAP) return false;
            eldest.getValue().retireAll();
            return true;
        }
    };

    /**
     * Closes every idle loader (a loader a compile holds closes when that compile ends): what a
     * process that has stayed idle gives back. The next compile of a path loads it afresh. How many
     * were closed.
     */
    static synchronized int retireIdle() {
        int n = 0;
        for (Pool pool : POOLS.values()) {
            n += pool.idle.size();
            pool.retireAll();
        }
        return n;
    }

    /**
     * Closes the idle loaders of each pool but the one a compile returned last: what the end of a
     * build gives back. Each loader holds Error Prone's and NullAway's classes ({@link
     * SharedProcessorPath}) and their compiled code; the next edit compiles on the warm one, and a
     * wide build after it loads the rest again. How many were closed.
     */
    static synchronized int retireIdleButLatest() {
        int n = 0;
        for (Pool pool : POOLS.values()) {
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
        for (Pool pool : POOLS.values()) n += pool.idle.size();
        return n;
    }

    /**
     * A kept loader of {@code processorPath} for a compile with {@code options}, or {@link
     * Lease#none()} when the compile runs anything but Error Prone and checks known to keep nothing.
     * The loader is reused while the path still reads, as far as its classes could see it ({@link
     * PooledLoader#sight}), as it did when its last compile ended: a plugin's jar is read from the
     * immutable dependency store, but a sibling module's classes directory is rewritten in place. A
     * classes directory the loader served nothing from moves it only where a name it looked up could
     * now be found; an edit of a module on a classpath that is the processor path too keeps the
     * loader. Only the loader: what a plugin reads through javac rather than through it (the
     * Elements) is the analysis's to judge, on every directory whole ({@link
     * ZincWorkdir#processorDigest(List, Path)}).
     *
     * <p>Reuse is bounded by that digest, not the job: a later build's processor path is digested
     * the same way, so a loader outlives its build only while the path still reads as what it loaded.
     *
     * <p>The cache's lock is held only to take a loader from its pool: reading a path takes long,
     * and a compile on another path does not wait for it.
     */
    static Lease leaseFor(List<Path> processorPath, List<String> options) throws IOException {
        if (processorPath.isEmpty() || !runsErrorProneAlone(options) || !SharedProcessorPath.javacReadsPath(options))
            return Lease.none();
        List<Path> key = List.copyOf(processorPath);
        Pool pool = pool(key);
        for (Lease idle; (idle = takeIdle(pool)) != null; ) {
            if (idle.stillSees(key)) return idle.handedOut(key, idle.released);
            idle.retire();
        }
        PooledLoader loader = new PooledLoader(TaskProcessors.urls(key), key);
        if (!knownCheckers(loader)) {
            loader.close();
            return Lease.none();
        }
        // A pool evicted meanwhile takes this loader back no more: it closes with its compile.
        return new Lease(loader, pool).handedOut(key, null);
    }

    private static synchronized Pool pool(List<Path> key) {
        Pool pool = POOLS.get(key);
        if (pool == null) {
            pool = new Pool(key);
            POOLS.put(key, pool);
        }
        return pool;
    }

    /** A loader of {@code pool} no compile holds, now the caller's; null when none is idle. */
    private static synchronized @Nullable Lease takeIdle(Pool pool) {
        return pool.idle.pollFirst();
    }

    /**
     * A processor path's loader that outlives its compile. Its parent is the platform loader, as a
     * {@link TaskProcessors} loader's is.
     *
     * <p>It keeps the classes it defined so that a released compile's static caches can be emptied
     * ({@link PluginCaches}), and what its classes could see of the classes directories on its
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
         * What the loaded classes could see of the path so far: every directory when a caller could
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
