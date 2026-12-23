// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.JkEngineConfig;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.StatIdentity;
import cc.jumpkick.lock.ManifestPaths;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Per-job input-tree snapshot. One covering {@code walkFileTree} of {@code src/} (compact: also
 * {@code test/} and sibling suite dirs) answers nested collects as prefix filters.
 *
 * <p>Retained bytes are live, not reserved: a job may grow until {@code min(vfs-max-mb, process
 * pool remaining)}. The process pool is 75% of {@code max-heap-mb}. A job that finds the pool
 * empty at first retain is sticky stream-only. Never {@code target/}, whose one carve-out is the
 * declared scratch root inside it ({@code tmp/}) — see {@link #isBuildOutput}.
 */
public final class InputTrees {

    private InputTrees() {}

    private static final Object TABLE = new Object();

    private static final AtomicLong POOL_USED = new AtomicLong();

    public static Snapshot of(Path root) {
        return of(root, WalkSkip.ID_NONE);
    }

    public static Snapshot of(Path root, String skipId) {
        Path abs = root.toAbsolutePath().normalize();
        // Off a request nothing releases retained bytes, so never retain or charge: walk live.
        if (!RequestScope.hasRequest()) return live(abs, skipId);
        // Build output is never memoized: this job writes it, so a listing memoized at
        // one step is stale by the next. A generated-source root reached through the request
        // collectors (the groovyc compile set walks KSP and plugin-contributed roots under target/)
        // is answered live on every ask — never retained, never charged, never memoized.
        if (isBuildOutput(abs)) return new BuildOutput(abs, skipId);
        Table table = table();
        Key key = new Key(abs, skipId);
        Snapshot hit = table.byKey.get(key);
        if (hit != null) {
            table.hits.incrementAndGet();
            return hit;
        }
        // The whole miss path holds the table's monitor: one covering root is one walk and one
        // pool charge no matter how many of a job's threads ask, and bytes/nodes/streamOnly need
        // no finer discipline. Hits above stay lock-free.
        synchronized (table) {
            hit = table.byKey.get(key);
            if (hit != null) {
                table.hits.incrementAndGet();
                return hit;
            }
            decideStream(table);
            // covering holds Listing keys only, so an ancestor is a Listing or nothing.
            Snapshot ancestor = ancestor(table, abs, skipId);
            if (ancestor instanceof Listing listing) {
                Listing prefix = listing.prefix(abs);
                table.byKey.put(key, prefix);
                table.hits.incrementAndGet();
                return prefix;
            }
            table.misses.incrementAndGet();
            Snapshot loaded = load(table, abs, skipId);
            table.byKey.put(key, loaded);
            if (loaded instanceof Listing) {
                table.covering.add(key);
            }
            return loaded;
        }
    }

    /**
     * The names of the directories directly in {@code dir}, a link to one included, in listing
     * order. Inside a job the directory is listed once and every later ask is answered from that
     * listing, as the trees below it are. An absent directory has none.
     *
     * @throws UnreadableDirectory when {@code dir} is there and cannot be listed
     */
    public static List<String> childDirectoryNames(Path dir) {
        Path abs = dir.toAbsolutePath().normalize();
        if (!RequestScope.hasRequest() || isBuildOutput(abs)) return listChildDirectoryNames(abs);
        return RequestScope.current()
                .get(new ChildDirsMemo(abs), k -> listChildDirectoryNames(abs), InputTrees::nameListBytes);
    }

    private static List<String> listChildDirectoryNames(Path dir) {
        List<String> names = new ArrayList<>();
        try {
            for (Path child : PathUtil.childDirectories(dir))
                names.add(child.getFileName().toString());
        } catch (IOException e) {
            throw UnreadableDirectory.of(dir, e);
        }
        if (names.isEmpty()) UnreadableDirectory.requireKnown(dir);
        return List.copyOf(names);
    }

    /** Process pool ceiling: 75% of {@code max-heap-mb}. */
    public static long poolMaxBytes() {
        int heapMb = config().maxHeapMb();
        if (heapMb <= 0) heapMb = JkEngineConfig.DEFAULT_MAX_HEAP_MB;
        return (heapMb * 1024L * 1024L) * 3 / 4;
    }

    public sealed interface Snapshot {

        /**
         * The files whose name ends in {@code ext}; none when the root does not exist.
         *
         * @throws UnreadableDirectory when a directory of the tree is there and cannot be listed
         */
        List<Path> withExtension(String ext);
    }

    public record FileRef(Path path, String name, StatIdentity identity) {
        static FileRef from(Path file, BasicFileAttributes attrs) throws IOException {
            Path abs = file.toAbsolutePath().normalize();
            return new FileRef(abs, file.getFileName().toString(), StatIdentity.of(abs, attrs));
        }

        long estimateBytes() {
            return 96L + (long) (path.toString().length() + identity.fileKey().length()) * 2L;
        }
    }

    /**
     * A retained walk: every regular file, and every directory the walk entered with its identity
     * at the time.
     */
    public record Listing(
            Path root, String skipId, List<FileRef> files, List<Path> directoryLinks, List<FileRef> directories)
            implements Snapshot {
        Listing prefix(Path subRoot) {
            Path abs = subRoot.toAbsolutePath().normalize();
            List<FileRef> sub = new ArrayList<>();
            for (FileRef f : files) {
                if (f.path.startsWith(abs)) sub.add(f);
            }
            List<Path> links = new ArrayList<>();
            for (Path l : directoryLinks) {
                if (l.toAbsolutePath().normalize().startsWith(abs)) links.add(l);
            }
            List<FileRef> dirs = new ArrayList<>();
            for (FileRef d : directories) {
                if (d.path.startsWith(abs)) dirs.add(d);
            }
            return new Listing(abs, skipId, List.copyOf(sub), List.copyOf(links), List.copyOf(dirs));
        }

        @Override
        public List<Path> withExtension(String ext) {
            @SuppressWarnings("unchecked")
            List<Path> cached = (List<Path>) RequestScope.current()
                    .get(
                            new ExtMemo(root, skipId, List.of(ext)),
                            k -> {
                                List<Path> out = new ArrayList<>();
                                for (FileRef f : files) {
                                    if (f.name.endsWith(ext)) out.add(f.path);
                                }
                                return List.copyOf(out);
                            },
                            InputTrees::sharedListBytes);
            return cached;
        }
    }

    /**
     * The streaming shape. Queries walk live, and each distinct question is answered once per
     * request while the scope's weighed-fact bound has room: the retain budget bounds the attribute
     * tree, {@link RequestScope#MAX_WEIGHED_BYTES} these path lists.
     */
    public record Overflow(Path root, String skipId) implements Snapshot {

        @Override
        public List<Path> withExtension(String ext) {
            @SuppressWarnings("unchecked")
            List<Path> cached = (List<Path>) RequestScope.current()
                    .get(
                            new ExtMemo(root, skipId, List.of(ext)),
                            k -> livePaths(root, skipId, p -> p.getFileName()
                                    .toString()
                                    .endsWith(ext)),
                            InputTrees::ownedListBytes);
            return cached;
        }
    }

    /**
     * The build-output shape: every query walks live and nothing is memoized, because the job
     * asking is the job writing. {@link Overflow} memoizes each question per request; here the
     * same question at two steps legitimately has two answers.
     */
    private record BuildOutput(Path root, String skipId) implements Snapshot {

        @Override
        public List<Path> withExtension(String ext) {
            return livePaths(root, skipId, p -> p.getFileName().toString().endsWith(ext));
        }
    }

    static final class WalkLimitExceeded extends IOException {
        WalkLimitExceeded() {
            super("input tree exceeded vfs-max-mb");
        }
    }

    private record Key(Path root, String skipId) {}

    /** Memo key for a per-request extension query ({@code exts} in ask order). */
    private record ExtMemo(Path root, String skipId, List<String> exts) {}

    /** Memo key for a per-request listing of a directory's child directories. */
    private record ChildDirsMemo(Path dir) {}

    /** A path list over a listing's own paths: the list alone, the paths are the listing's. */
    static long sharedListBytes(List<Path> paths) {
        return 16L + 8L * paths.size();
    }

    private static long nameListBytes(List<String> names) {
        long bytes = 16L + 8L * names.size();
        for (String n : names) bytes += 40L + 2L * n.length();
        return bytes;
    }

    /** A path list a live walk made: the list and every path in it. */
    static long ownedListBytes(List<Path> paths) {
        long bytes = sharedListBytes(paths);
        for (Path p : paths) bytes += 48L + 2L * p.toString().length();
        return bytes;
    }

    /**
     * One job's memo. {@code byKey} reads are lock-free; everything else — including all writes to
     * {@code byKey} — is guarded by this table's monitor, held across the whole miss path so one
     * covering root is one walk and one pool charge regardless of thread interleaving.
     */
    private static final class Table {
        final ConcurrentHashMap<Key, Snapshot> byKey = new ConcurrentHashMap<>();
        final List<Key> covering = new ArrayList<>();
        long bytes;
        int nodes;
        final AtomicLong hits = new AtomicLong();
        final AtomicLong misses = new AtomicLong();
        final AtomicLong walks = new AtomicLong();
        boolean streamOnly;
        boolean decided;
    }

    private static Table table() {
        return RequestScope.current().get(TABLE, k -> new Table());
    }

    private static JkEngineConfig config() {
        // Resolved once for the life of the process, as the docs promise for [engine] policy:
        // resolve() scans config.toml, and this is called from walk-saving hot paths. A frozen
        // config also keeps poolMaxBytes constant — the -Xmx this process booted with cannot
        // change, so neither may the pool ceiling derived from it. Benign race: resolve() is
        // deterministic within a process.
        JkEngineConfig r = resolved;
        if (r == null) {
            r = JkEngineConfig.resolve();
            resolved = r;
        }
        return r;
    }

    private static volatile @Nullable JkEngineConfig resolved;

    /** Caller holds the table's monitor. */
    private static void decideStream(Table table) {
        if (table.decided) return;
        table.decided = true;
        int vfsMb = config().vfsMaxMb();
        if (vfsMb == 0 || POOL_USED.get() >= poolMaxBytes()) table.streamOnly = true;
    }

    /** Caller holds the table's monitor. */
    private static @Nullable Snapshot ancestor(Table table, Path abs, String skipId) {
        for (Key cov : table.covering) {
            if (cov.skipId.equals(skipId) && abs.startsWith(cov.root) && !abs.equals(cov.root)) {
                return table.byKey.get(cov);
            }
        }
        return null;
    }

    /** Caller holds the table's monitor. */
    private static Snapshot load(Table table, Path root, String skipId) {
        if (table.streamOnly) return live(root, skipId);
        long jobCap = config().vfsMaxMb() * 1024L * 1024L;
        long room = Math.min(jobCap - table.bytes, poolMaxBytes() - POOL_USED.get());
        if (room <= 0) {
            table.streamOnly = true;
            return live(root, skipId);
        }
        List<FileRef> files = new ArrayList<>();
        List<Path> links = new ArrayList<>();
        List<FileRef> dirs = new ArrayList<>();
        long[] used = {0};
        table.walks.incrementAndGet();
        try {
            PathUtil.forEachRegularFile(root, skipPred(skipId), new PathUtil.FileVisit() {
                @Override
                public void accept(Path file, BasicFileAttributes attrs) throws IOException {
                    files.add(charge(FileRef.from(file, attrs)));
                }

                @Override
                public void directory(Path dir, BasicFileAttributes attrs) throws IOException {
                    dirs.add(charge(FileRef.from(dir, attrs)));
                }

                private FileRef charge(FileRef ref) throws WalkLimitExceeded {
                    long add = ref.estimateBytes();
                    if (used[0] + add > room) throw new WalkLimitExceeded();
                    used[0] += add;
                    return ref;
                }

                @Override
                public void directoryLink(Path link) {
                    links.add(link.toAbsolutePath().normalize());
                }
            });
        } catch (WalkLimitExceeded limit) {
            files.clear();
            table.streamOnly = true;
            return new Overflow(root, skipId);
        } catch (IOException unreadable) {
            // A tree that failed to list is unknown, not empty: an authoritative empty Listing
            // would cover every nested query with "no files" and give the module fingerprint a
            // stable digest of nothing — a build skipped as fresh. The live walk each question makes
            // says which directory refused (UnreadableDirectory).
            return new Overflow(root, skipId);
        }
        // The walk of an absent root sees nothing, and so does that of one behind a directory that refuses.
        if (dirs.isEmpty()) return new Overflow(root, skipId);
        if (!tryCharge(used[0])) {
            table.streamOnly = true;
            return live(root, skipId);
        }
        table.bytes += used[0];
        table.nodes += files.size();
        return new Listing(root, skipId, List.copyOf(files), List.copyOf(links), List.copyOf(dirs));
    }

    /**
     * True when {@code abs} is a tree this job writes — a {@link BuildLayout#TARGET} segment whose
     * parent holds the {@code jk.toml} that owns it.
     *
     * <p>The manifest is the anchor. Build output is {@code <module>/target/} standalone and
     * {@code <workspace>/target/<rel>/} for a member, and in both layouts the directory holding
     * {@code target} is the one holding {@code jk.toml}. A directory merely named {@code target}
     * elsewhere — a package spelled {@code com.acme.target} under {@code src/main/java}, a resource
     * folder — is the user's input. The check is one stat per {@code target} segment, on a path
     * asked about once per root per step.
     */
    static boolean isBuildOutput(Path abs) {
        int n = abs.getNameCount();
        for (int i = 0; i < n; i++) {
            if (BuildLayout.TARGET.equals(abs.getName(i).toString()) && ownedByManifest(abs, i)) return true;
        }
        return false;
    }

    /** True when the segment at {@code i} sits in a directory that holds a {@code jk.toml}. */
    private static boolean ownedByManifest(Path abs, int i) {
        if (i == 0) return false;
        Path parent = abs.subpath(0, i);
        Path root = abs.getRoot();
        if (root != null) parent = root.resolve(parent);
        return Files.isRegularFile(parent.resolve(ManifestPaths.MANIFEST));
    }

    private static boolean tryCharge(long n) {
        if (n <= 0) return true;
        while (true) {
            long cur = POOL_USED.get();
            if (cur + n > poolMaxBytes()) return false;
            if (POOL_USED.compareAndSet(cur, cur + n)) return true;
        }
    }

    private static Predicate<Path> skipPred(String skipId) {
        return switch (skipId) {
            case WalkSkip.ID_WORKSPACE_KEY -> WalkSkip::workspaceKey;
            case WalkSkip.ID_PATH_SOURCE -> WalkSkip::pathSource;
            case WalkSkip.ID_FORMAT -> WalkSkip::formatSkip;
            default -> dir -> false;
        };
    }

    private static Snapshot live(Path root, String skipId) {
        return new Overflow(root, skipId);
    }

    private static List<Path> livePaths(Path root, String skipId, Predicate<Path> pred) {
        List<Path> out = new ArrayList<>();
        try {
            PathUtil.forEachRegularFile(root, skipPred(skipId), (file, attrs) -> {
                if (pred.test(file)) out.add(file);
            });
        } catch (IOException unreadable) {
            throw UnreadableDirectory.of(root, unreadable);
        }
        if (out.isEmpty()) UnreadableDirectory.requireKnown(root);
        return List.copyOf(out);
    }
}
