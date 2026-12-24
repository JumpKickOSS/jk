// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import cc.jumpkick.host.time.Clock;
import java.io.File;
import java.io.IOException;
import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.net.URI;
import java.net.URLDecoder;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.StandardCharsets;
import java.nio.file.AccessDeniedException;
import java.nio.file.DirectoryStream;
import java.nio.file.FileSystemException;
import java.nio.file.FileSystems;
import java.nio.file.FileVisitResult;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.LinkOption;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.SimpleFileVisitor;
import java.nio.file.StandardCopyOption;
import java.nio.file.attribute.BasicFileAttributes;
import java.nio.file.attribute.DosFileAttributeView;
import java.nio.file.attribute.FileTime;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collection;
import java.util.EnumSet;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.ForkJoinPool;
import java.util.concurrent.ForkJoinTask;
import java.util.concurrent.RecursiveAction;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.LongAdder;
import java.util.function.Predicate;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/** Shared filesystem helpers. */
public final class PathUtil {

    private PathUtil() {}

    /**
     * Resolve a user-typed workspace/project path to an absolute, normalized {@link Path}.
     *
     * <ul>
     *   <li>{@code ~} and {@code ~/…} (or {@code ~\} on Windows) expand via {@code user.home}
     *   <li>relative paths resolve against {@code user.home} (engine CWD is not the home dir)
     *   <li>absolute paths are normalized as-is
     * </ul>
     *
     * <p>So {@code src/oss/jk} and {@code ~/src/oss/jk} both become {@code $HOME/src/oss/jk}.
     *
     * @throws IllegalArgumentException if {@code raw} is null/blank
     */
    public static Path resolveUserPath(String raw) {
        if (raw == null || raw.isBlank()) {
            throw new IllegalArgumentException("path is empty");
        }
        String s = raw.strip();
        Path home = userHome();
        if (s.equals("~")) {
            return home;
        }
        // Only the shell-style home prefix — "~other" is not expanded (not a multi-user lookup).
        if (s.startsWith("~/") || s.startsWith("~\\")) {
            String rest = s.substring(2);
            return rest.isEmpty() ? home : home.resolve(rest).normalize();
        }
        Path p = Path.of(s);
        if (p.isAbsolute()) {
            return p.normalize();
        }
        return home.resolve(p).normalize();
    }

    /** {@code user.home} as an absolute normalized path (falls back to {@code user.dir}). */
    public static Path userHome() {
        String home = System.getProperty("user.home");
        if (home == null || home.isBlank()) {
            home = System.getProperty("user.dir", ".");
        }
        return Path.of(home).toAbsolutePath().normalize();
    }

    /**
     * Visit every regular file under {@code root}, with the attributes the walk already read.
     *
     * <p><strong>The</strong> tree walk. The tree asked <b>1,194</b> metadata predicates
     * ({@code exists} / {@code isRegularFile} / {@code isDirectory}) against <b>17</b>
     * {@code readAttributes} — seventy narrow questions for every time it asked once for the whole
     * answer — and had <b>5</b> attribute-carrying walks against <b>233</b> blind ones. On Windows a
     * raw walk is actually <em>cheaper</em> than on Linux, because {@code FindNextFileW} returns each
     * entry's attributes with the entry; what costs is throwing them away and re-resolving the path
     * to ask again, at 10.3&nbsp;µs a time against 1.0 on ext4.
     *
     * <p>{@code walkFileTree} hands {@code visitFile} those attributes for free. So a caller that
     * needs size, mtime, or regular-file-ness gets them without a syscall, and
     * {@code walk(…).filter(Files::isRegularFile)} — which named, fixed in seven hot walkers,
     * and which had regrown to 72 sites — stops being the obvious spelling.
     *
     * <p>A link to a regular file is visited at the link's path with its target's attributes: a
     * compiler handed that path reads the target, so a key, a stamp and a fingerprint must too. A
     * link to a directory is not entered — following one walks whatever tree it names, cycles and
     * dependency link farms included — and is reported to {@link FileVisit#directoryLink} instead,
     * so a reader of input roots can say so rather than leave the tree out in silence. A dangling
     * link is skipped.
     */
    public static void forEachRegularFile(Path root, FileVisit visit) throws IOException {
        forEachRegularFile(root, dir -> false, visit);
    }

    /**
     * As {@link #forEachRegularFile(Path, FileVisit)}, skipping any directory {@code skipDirectory}
     * accepts — subtree and all.
     *
     * <p>Pruning belongs here rather than in the caller for the reason the unpruned overload exists
     * at all: the alternative is a hand-rolled {@code walkFileTree} at every site that needs to
     * miss {@code .git} or a build output tree, and each of those decides afresh whether it also
     * discards the attributes the walk already read. The predicate sees the directory itself, so it
     * can match on name or on position.
     */
    public static void forEachRegularFile(Path root, Predicate<Path> skipDirectory, FileVisit visit)
            throws IOException {
        walkRegularFiles(root, skipDirectory, visit, false);
    }

    /**
     * As {@link #forEachRegularFile(Path, FileVisit)}, for a tally over a tree other processes keep
     * changing: a directory that cannot be opened (deleted, or pending deletion, mid-walk) is left
     * out instead of failing the walk. A reader that must not mistake an unreadable input for an
     * empty one uses the strict overload.
     */
    public static void forEachReadableFile(Path root, FileVisit visit) throws IOException {
        walkRegularFiles(root, dir -> false, visit, true);
    }

    /** As {@link #forEachReadableFile(Path, FileVisit)}, skipping any directory {@code skipDirectory} accepts. */
    public static void forEachReadableFile(Path root, Predicate<Path> skipDirectory, FileVisit visit)
            throws IOException {
        walkRegularFiles(root, skipDirectory, visit, true);
    }

    private static void walkRegularFiles(Path root, Predicate<Path> skipDirectory, FileVisit visit, boolean tolerant)
            throws IOException {
        if (!Files.isDirectory(root)) return;
        WALKS.incrementAndGet();
        CarrierShare share = new CarrierShare();
        Files.walkFileTree(root, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path dir, BasicFileAttributes attrs) throws IOException {
                share.visited();
                if (!dir.equals(root) && skipDirectory.test(dir)) return FileVisitResult.SKIP_SUBTREE;
                visit.directory(dir, attrs);
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) throws IOException {
                share.visited();
                if (attrs.isRegularFile()) {
                    visit.accept(file, attrs);
                } else if (attrs.isSymbolicLink()) {
                    BasicFileAttributes target;
                    try {
                        target = Files.readAttributes(file, BasicFileAttributes.class);
                    } catch (IOException dangling) {
                        return FileVisitResult.CONTINUE;
                    }
                    if (target.isRegularFile()) visit.accept(file, target);
                    else if (target.isDirectory()) visit.directoryLink(file);
                }
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFileFailed(Path file, IOException failure) throws IOException {
                return tolerant ? FileVisitResult.CONTINUE : unopenedDirectory(file, failure);
            }
        });
    }

    /**
     * A walk on a virtual thread gives its carrier up every {@value #SHARE_EVERY} entries.
     *
     * <p>Directory reads are native calls the virtual-thread scheduler does not compensate for: a
     * walk holds its carrier for as long as it runs, and as many concurrent walks as there are
     * carriers leave every other virtual thread in the process unscheduled — the io pool's
     * repository legs, the timed flushes — for the length of the walks. A yield on a virtual thread
     * unmounts it and lets a queued one run; every few hundred entries costs a large walk
     * milliseconds and lets nothing starve behind it. A platform thread never yields here.
     */
    private static final class CarrierShare {
        private final boolean virtual = onVirtualThread();
        private int visited;

        void visited() {
            if (virtual && (++visited & (SHARE_EVERY - 1)) == 0) {
                CARRIER_YIELDS.incrementAndGet();
                Thread.yield();
            }
        }
    }

    /** Entries between two yields of a walk on a virtual thread; a power of two. */
    public static final int SHARE_EVERY = 256;

    private static final AtomicLong CARRIER_YIELDS = new AtomicLong();

    /** {@code Thread.isVirtual()}, which release 17 cannot name; absent on a JDK before 21. */
    private static final @Nullable MethodHandle IS_VIRTUAL = isVirtualHandle();

    private static @Nullable MethodHandle isVirtualHandle() {
        try {
            return MethodHandles.publicLookup()
                    .findVirtual(Thread.class, "isVirtual", MethodType.methodType(boolean.class));
        } catch (NoSuchMethodException | IllegalAccessException absent) {
            return null;
        }
    }

    /** Whether the calling thread is a virtual thread; {@code false} where the JDK has none. */
    public static boolean onVirtualThread() {
        if (IS_VIRTUAL == null) return false;
        try {
            return (boolean) IS_VIRTUAL.invoke(Thread.currentThread());
        } catch (Throwable t) {
            Log.debug("onVirtualThread: Thread.isVirtual failed", t);
            return false;
        }
    }

    /** Times a walk on a virtual thread has given its carrier up; a test seam beside {@link #walks()}. */
    public static long carrierYields() {
        return CARRIER_YIELDS.get();
    }

    /**
     * The one failure a walk may not paper over: a directory that still exists but could not be
     * opened. {@code walkFileTree} reports it here and continues, so a caller that swallowed it
     * would finish with a complete-looking listing missing the whole subtree — no sources, a stable
     * fingerprint of nothing, a build skipped as fresh. An entry POSIX permissions refuse to stat is
     * the same hole: its directory lists names and lets nothing through. A file that vanished mid-walk,
     * or one Windows holds open or is deleting, is skipped: it is not a hole in the tree.
     */
    private static FileVisitResult unopenedDirectory(Path file, IOException failure) throws IOException {
        if (Files.isDirectory(file, LinkOption.NOFOLLOW_LINKS)
                || failure instanceof AccessDeniedException && !Os.isWindows()) throw failure;
        return FileVisitResult.CONTINUE;
    }

    /** What {@link #forEachRegularFile} hands each file: the path, and the attributes already read. */
    @FunctionalInterface
    public interface FileVisit {
        void accept(Path file, BasicFileAttributes attrs) throws IOException;

        /** A link to a directory the walk did not enter; ignored unless the reader asks. */
        default void directoryLink(Path link) throws IOException {}

        /** A directory the walk entered, the root included, before its entries; ignored unless the reader asks. */
        default void directory(Path dir, BasicFileAttributes attrs) throws IOException {}
    }

    /**
     * Directories and regular files under {@code root}, attributes the walk already read, links as
     * non-regular leaves. {@code accept} returning {@code false} terminates. Missing root is a no-op.
     *
     * <p>For freshness that needs directory mtimes (a deletion bumps the parent and nothing else).
     * {@link #forEachRegularFile} never visits directories.
     */
    public static void forEachEntry(Path root, Predicate<Path> skipDirectory, EntryVisit visit) throws IOException {
        if (!Files.isDirectory(root)) return;
        WALKS.incrementAndGet();
        CarrierShare share = new CarrierShare();
        Files.walkFileTree(root, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path dir, BasicFileAttributes attrs) throws IOException {
                share.visited();
                if (!dir.equals(root) && skipDirectory.test(dir)) return FileVisitResult.SKIP_SUBTREE;
                return visit.accept(dir, attrs) ? FileVisitResult.CONTINUE : FileVisitResult.TERMINATE;
            }

            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) throws IOException {
                share.visited();
                return visit.accept(file, attrs) ? FileVisitResult.CONTINUE : FileVisitResult.TERMINATE;
            }

            @Override
            public FileVisitResult visitFileFailed(Path file, IOException failure) throws IOException {
                return unopenedDirectory(file, failure);
            }
        });
    }

    /**
     * A {@code skipDirectory} predicate that keeps a walk of {@code root} to the files at most
     * {@code maxDepth} levels below it, as {@code Files.walk(root, maxDepth)} does: a directory
     * {@code maxDepth} below the root is not entered.
     */
    public static Predicate<Path> deeperThan(Path root, int maxDepth) {
        return dir -> root.relativize(dir).getNameCount() >= maxDepth;
    }

    /**
     * Direct children of {@code dir} with listing attributes. Missing dir is a no-op. Does not
     * recurse. A child link is not followed — a link to a directory arrives as a non-directory
     * child — but {@code dir} itself may be a link to a directory: its children are listed, under
     * the link's path.
     */
    public static void forEachChild(Path dir, EntryVisit visit) throws IOException {
        if (!Files.isDirectory(dir)) return;
        WALKS.incrementAndGet();
        // A walk does not enter a root that is a link, so list the directory it names.
        Path listed = Files.isSymbolicLink(dir) ? dir.toRealPath() : dir;
        Files.walkFileTree(listed, Set.of(), 1, new SimpleFileVisitor<>() {
            // Only the root reaches preVisitDirectory at maxDepth 1 — depth-1 directories
            // arrive via visitFile carrying their attributes — so the default CONTINUE is right.
            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) throws IOException {
                // The name as a path, not as text: the locale may not be able to spell it.
                Path child = listed == dir ? file : dir.resolve(file.getFileName());
                return visit.accept(child, attrs) ? FileVisitResult.CONTINUE : FileVisitResult.TERMINATE;
            }

            @Override
            public FileVisitResult visitFileFailed(Path file, IOException failure) {
                return FileVisitResult.CONTINUE;
            }
        });
    }

    /**
     * The direct children of {@code dir} that are directories, a link to one included, in listing
     * order. The listing says which children are directories; only a link (or another entry that
     * is neither file nor directory) is resolved to ask what it names. Missing dir has none.
     */
    public static List<Path> childDirectories(Path dir) throws IOException {
        List<Path> out = new ArrayList<>();
        forEachChild(dir, (child, attrs) -> {
            if (attrs.isDirectory() || !attrs.isRegularFile() && Files.isDirectory(child)) out.add(child);
            return true;
        });
        return out;
    }

    /**
     * The direct children of {@code dir} that are regular files, a link to one included, in listing
     * order: {@link #childDirectories}'s counterpart. Missing dir has none.
     */
    public static List<Path> childFiles(Path dir) throws IOException {
        List<Path> out = new ArrayList<>();
        forEachChild(dir, (child, attrs) -> {
            if (attrs.isRegularFile() || !attrs.isDirectory() && Files.isRegularFile(child)) out.add(child);
            return true;
        });
        return out;
    }

    /** Whether {@code dir} has any child at all; a missing dir has none. */
    public static boolean hasChild(Path dir) throws IOException {
        boolean[] any = {false};
        forEachChild(dir, (child, attrs) -> {
            any[0] = true;
            return false;
        });
        return any[0];
    }

    /**
     * True if any regular file matching {@code filePred} exists under {@code root}. Terminates on
     * the first hit. Missing root is false. Symlinks are not followed.
     */
    public static boolean anyRegularFile(Path root, Predicate<Path> skipDirectory, Predicate<Path> filePred)
            throws IOException {
        if (!Files.isDirectory(root)) return false;
        WALKS.incrementAndGet();
        boolean[] hit = {false};
        CarrierShare share = new CarrierShare();
        Files.walkFileTree(root, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path dir, BasicFileAttributes attrs) {
                share.visited();
                return !dir.equals(root) && skipDirectory.test(dir)
                        ? FileVisitResult.SKIP_SUBTREE
                        : FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) {
                share.visited();
                if (attrs.isRegularFile() && filePred.test(file)) {
                    hit[0] = true;
                    return FileVisitResult.TERMINATE;
                }
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFileFailed(Path file, IOException failure) throws IOException {
                return unopenedDirectory(file, failure);
            }
        });
        return hit[0];
    }

    /**
     * Whether what can be seen of {@code root} holds a file {@code pred} takes, a link to one
     * included as in {@link #forEachRegularFile}: a directory that refuses is passed over, and a name
     * whose kind its directory will not tell is taken for a file's. For a tree whose refusal is
     * already known.
     */
    public static boolean anyReadableFile(Path root, Predicate<Path> pred) {
        WALKS.incrementAndGet();
        boolean[] hit = {false};
        try {
            Files.walkFileTree(root, new SimpleFileVisitor<>() {
                @Override
                public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) {
                    return found(pred.test(file)
                            && (attrs.isRegularFile() || attrs.isSymbolicLink() && Files.isRegularFile(file)));
                }

                @Override
                public FileVisitResult visitFileFailed(Path file, IOException refused) {
                    return found(refused instanceof AccessDeniedException
                            && !Files.isDirectory(file, LinkOption.NOFOLLOW_LINKS)
                            && pred.test(file));
                }

                private FileVisitResult found(boolean one) {
                    hit[0] = one;
                    return one ? FileVisitResult.TERMINATE : FileVisitResult.CONTINUE;
                }

                @Override
                public FileVisitResult postVisitDirectory(Path dir, @Nullable IOException refused) {
                    return FileVisitResult.CONTINUE;
                }
            });
        } catch (IOException e) {
            Log.debug("anyReadableFile: the walk stopped", e);
        }
        return hit[0];
    }

    /**
     * Delete every entry under {@code root} that is not a directory and that {@code keep} rejects,
     * then every directory below {@code root} left empty, in one walk: each directory is listed
     * once and no entry is stat'ed again. Links are entries, never followed. A directory the walk
     * cannot open is left alone, and so are its ancestors. Missing root is a no-op.
     */
    public static void pruneTree(Path root, Predicate<Path> keep) throws IOException {
        if (!Files.isDirectory(root)) return;
        WALKS.incrementAndGet();
        CarrierShare share = new CarrierShare();
        // Per open directory, how many entries under it survive; an empty one goes in post-order.
        ArrayDeque<int[]> survivors = new ArrayDeque<>();
        Files.walkFileTree(root, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path dir, BasicFileAttributes attrs) {
                share.visited();
                survivors.push(new int[1]);
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) throws IOException {
                share.visited();
                if (keep.test(file)) survivors.element()[0]++;
                else Files.deleteIfExists(file);
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFileFailed(Path file, IOException failure) {
                if (!survivors.isEmpty()) survivors.element()[0]++;
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult postVisitDirectory(Path dir, @Nullable IOException failure) throws IOException {
                int kept = survivors.pop()[0];
                if (dir.equals(root)) return FileVisitResult.CONTINUE;
                if (kept == 0 && failure == null) Files.deleteIfExists(dir);
                else survivors.element()[0]++;
                return FileVisitResult.CONTINUE;
            }
        });
    }

    /**
     * What {@link #forEachEntry} and {@link #forEachChild} hand each path. Return {@code false} to
     * stop the walk.
     */
    @FunctionalInterface
    public interface EntryVisit {
        boolean accept(Path path, BasicFileAttributes attrs) throws IOException;
    }

    /** Walks started by {@link #forEachRegularFile}, {@link #forEachEntry}, {@link #forEachChild}, {@link #anyRegularFile}. */
    public static long walks() {
        return WALKS.get();
    }

    /** Reset {@link #walks()} so a test can assert one covering walk. */
    public static void resetWalks() {
        WALKS.set(0);
    }

    private static final AtomicLong WALKS = new AtomicLong();

    /**
     * {@code path}'s attributes, or empty when it does not exist or cannot be read.
     *
     * <p>Replaces the {@code exists}-then-{@code isRegularFile}-then-{@code size}-then-mtime chains:
     * one {@code readAttributes} answers all four, and a missing file is a value rather than an
     * exception. On Windows each predicate it replaces re-resolves the path from scratch.
     */
    public static Optional<BasicFileAttributes> stat(Path path) {
        try {
            return Optional.of(Files.readAttributes(path, BasicFileAttributes.class));
        } catch (IOException absent) {
            return Optional.empty();
        }
    }

    /**
     * Copy the tree at {@code from} onto {@code to}.
     *
     * <p><strong>The</strong> tree copy. Twelve callers hand-rolled this, at three levels of
     * sophistication, and all twelve shared the same three defects: a {@code createDirectories} per
     * <em>file</em> rather than per directory, no byte-identity check, and the walk's attributes
     * thrown away so {@code isDirectory}/{@code isRegularFile} re-stat what the walk already knew.
     * The most sophisticated of them used {@code walkFileTree} and correctly created directories in
     * {@code preVisitDirectory} — and then still called {@code createDirectories(dest.getParent())}
     * per file, which its own {@code preVisitDirectory} had already guaranteed. When the best
     * hand-rolled copy in a tree still has the bug, the argument for one owner is finished.
     *
     * <p><strong>A byte-identical target is left alone</strong>, and that is a correctness property
     * before it is a saving. {@code Files.copy} is the most expensive operation jk measures — 305.2 µs
     * on Windows against 12.8 on Linux — but the reason is
     * sharper: re-copying bumps the file's mtime, and a reader that compares classpath entries by
     * mtime takes an unchanged tree for a changed one.
     *
     * <p>Symbolic links are not followed and not recreated. {@code walkFileTree}'s default is
     * no-follow, so a link arrives here as a non-regular file and is skipped — a copy that follows
     * a link writes into somebody else's tree.
     *
     * <p>Returns how many files it wrote; an unchanged tree is 0.
     */
    public static int copyTree(Path from, Path to, Copy... options) throws IOException {
        return copyTree(from, to, dir -> false, options);
    }

    /**
     * As {@link #copyTree(Path, Path, Copy...)}, skipping any directory {@code skipSubtree} accepts.
     *
     * <p>For the plugin-scratch convention ({@code .jk-*}), which two packagers need to keep out of a
     * staged layout. A predicate rather than a baked-in rule: {@code :host} has no business knowing
     * what a plugin's scratch directory is called.
     */
    public static int copyTree(Path from, Path to, Predicate<Path> skipSubtree, Copy... options) throws IOException {
        return copyTree(from, to, skipSubtree, file -> false, options);
    }

    /**
     * As {@link #copyTree(Path, Path, Predicate, Copy...)}, also leaving alone every target file
     * {@code skipTarget} accepts: a file another step owns in the destination tree.
     */
    public static int copyTree(
            Path from, Path to, Predicate<Path> skipSubtree, Predicate<Path> skipTarget, Copy... options)
            throws IOException {
        return copyTree(from, to, skipSubtree, skipTarget, file -> false, options);
    }

    /**
     * As {@link #copyTree(Path, Path, Predicate, Predicate, Copy...)}, hard-linking every source file
     * {@code link} accepts rather than copying it ({@link Linking#linkOrCopy}). Only for files that
     * nothing writes through either name once laid out, such as dependency jars.
     */
    public static int copyTree(
            Path from,
            Path to,
            Predicate<Path> skipSubtree,
            Predicate<Path> skipTarget,
            Predicate<Path> link,
            Copy... options)
            throws IOException {
        if (!Files.isDirectory(from)) return 0;
        Set<Copy> opts = options.length == 0 ? Set.of() : EnumSet.copyOf(Arrays.asList(options));
        if (opts.contains(Copy.CLEAN_TARGET)) deleteRecursivelyOrThrow(to);
        boolean always = opts.contains(Copy.OVERWRITE_ALWAYS);
        boolean preserve = opts.contains(Copy.PRESERVE_ATTRIBUTES);
        int[] copied = {0};
        Files.walkFileTree(from, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path dir, BasicFileAttributes attrs) throws IOException {
                if (!dir.equals(from) && skipSubtree.test(dir)) return FileVisitResult.SKIP_SUBTREE;
                // Here, and only here: every file below has its parent by the time it is visited.
                Files.createDirectories(under(to, from.relativize(dir)));
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) throws IOException {
                if (!attrs.isRegularFile()) return FileVisitResult.CONTINUE; // links, devices, sockets
                Path target = under(to, from.relativize(file));
                if (skipTarget.test(target)) return FileVisitResult.CONTINUE;
                if (link.test(file)) {
                    if (Linking.alreadyLinked(file, target)) return FileVisitResult.CONTINUE;
                    Linking.linkOrCopy(file, target);
                    copied[0]++;
                    return FileVisitResult.CONTINUE;
                }
                if (!always && identical(target, attrs)) return FileVisitResult.CONTINUE;
                if (preserve) {
                    Files.copy(file, target, StandardCopyOption.COPY_ATTRIBUTES, StandardCopyOption.REPLACE_EXISTING);
                } else {
                    Files.copy(file, target, StandardCopyOption.REPLACE_EXISTING);
                    // The skip above compares against the source's mtime, so the copy has to carry
                    // it: a copy stamped with the time of copying never matches again, and every
                    // later copyTree of the same tree rewrites every file.
                    // Windows' CopyFileEx carries the source's mtime on its own, so a copy that
                    // must read as new is stamped explicitly.
                    Files.setLastModifiedTime(
                            target, always ? FileTime.fromMillis(Clock.SYSTEM.millis()) : attrs.lastModifiedTime());
                }
                copied[0]++;
                return FileVisitResult.CONTINUE;
            }
        });
        return copied[0];
    }

    /**
     * {@code rel} below {@code to}. On one file system it is joined as the path it is, so a name the
     * locale cannot spell is kept; from another (a template in a jar laid on disk) it goes by its
     * text, as neither takes the other's paths.
     */
    private static Path under(Path to, Path rel) {
        return to.getFileSystem() == rel.getFileSystem() ? to.resolve(rel) : to.resolve(rel.toString());
    }

    /**
     * Whether this JVM turns paths into text, and text into paths, in another encoding than the UTF-8
     * the names on disk are in: under no locale, or one of an older character set. Never on Windows,
     * whose names are text.
     */
    private static final boolean FOREIGN_NAMES = File.separatorChar == '/'
            && !StandardCharsets.UTF_8.name().equalsIgnoreCase(System.getProperty("sun.jnu.encoding"));

    /**
     * {@code file}'s path under {@code root}, {@code /}-separated: what an archive calls it, in any
     * locale. Where this JVM reads names in another encoding, the name is its bytes read as UTF-8;
     * bytes that are none are named as the JVM reads them.
     */
    public static String slashedUnder(Path root, Path file) {
        Path rel = root.relativize(file);
        String name = rel.toString().replace(File.separatorChar, '/');
        return FOREIGN_NAMES ? utf8Name(rel, file, name) : name;
    }

    /** The last names of {@code file}, as many as {@code rel} has, by their bytes; {@code name} when not UTF-8. */
    static String utf8Name(Path rel, Path file, String name) {
        if (isAscii(name) || file.getFileSystem() != FileSystems.getDefault()) return name;
        String[] raw = file.toUri().getRawPath().split("/");
        String held = String.join("/", Arrays.asList(raw).subList(raw.length - rel.getNameCount(), raw.length));
        // Percent-decoded to one char per byte, then the bytes read strictly.
        byte[] bytes = URLDecoder.decode(held.replace("+", "%2B"), StandardCharsets.ISO_8859_1)
                .getBytes(StandardCharsets.ISO_8859_1);
        try {
            return StandardCharsets.UTF_8
                    .newDecoder()
                    .decode(ByteBuffer.wrap(bytes))
                    .toString();
        } catch (CharacterCodingException other) {
            return name;
        }
    }

    /**
     * The path {@code path} names on disk, in any locale: a path that reached this JVM as text (jkd's,
     * in UTF-8) and may hold a name {@link Path#of} refuses or spells in other bytes here.
     */
    public static Path ofUtf8(String path) {
        return FOREIGN_NAMES ? byBytes(path) : Path.of(path);
    }

    /** The file below {@code dir}, or beside it for a {@code ../}, that {@link #slashedUnder} calls {@code rel}, in any locale. */
    public static Path resolveSlashed(Path dir, String rel) {
        return FOREIGN_NAMES ? resolveBytes(dir, rel) : dir.resolve(rel);
    }

    static Path resolveBytes(Path dir, String rel) {
        if (isAscii(rel)) return dir.resolve(rel);
        if (rel.startsWith("/")) return byBytes(rel);
        Path absolute = byBytes("/" + rel);
        return dir.resolve(absolute.subpath(0, absolute.getNameCount()));
    }

    /** {@code path} by the UTF-8 bytes of its text. */
    static Path byBytes(String path) {
        if (isAscii(path) || !path.startsWith("/")) return Path.of(path);
        StringBuilder uri = new StringBuilder("file://");
        for (byte b : path.getBytes(StandardCharsets.UTF_8)) {
            boolean plain = b == '/' || b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z';
            if (plain) uri.append((char) b);
            else uri.append('%').append(Hashing.hex(new byte[] {b}));
        }
        return Path.of(URI.create(uri.toString()));
    }

    private static boolean isAscii(String s) {
        return s.chars().allMatch(c -> c < 0x80);
    }

    /**
     * One file copied as {@link #copyTree} copies each of its files: a target that already has the
     * source's size and modification time is left alone, any other is replaced and given the
     * source's modification time, so copying an unchanged file again is a skip. For a caller that
     * lays down a list of files rather than a tree (the resources a pack's compile was handed); the
     * target's directory must exist. Returns whether it wrote.
     */
    public static boolean copyFile(Path from, Path to) throws IOException {
        BasicFileAttributes attrs = Files.readAttributes(from, BasicFileAttributes.class);
        if (identical(to, attrs)) return false;
        Files.copy(from, to, StandardCopyOption.REPLACE_EXISTING);
        Files.setLastModifiedTime(to, attrs.lastModifiedTime());
        return true;
    }

    /** Whether {@code target} already has the source's size and modification time. */
    private static boolean identical(Path target, BasicFileAttributes source) {
        try {
            BasicFileAttributes t = Files.readAttributes(target, BasicFileAttributes.class);
            return t.isRegularFile()
                    && t.size() == source.size()
                    && t.lastModifiedTime().equals(source.lastModifiedTime());
        } catch (IOException absent) {
            return false;
        }
    }

    /**
     * Options for {@link #copyTree}. The default is: keep extras, skip identical, replace differing,
     * and give each copy its source's modification time, which is what makes the next copy of an
     * unchanged file a skip.
     */
    public enum Copy {
        /** Delete {@code to} before copying, so the result is exactly {@code from}. */
        CLEAN_TARGET,

        /**
         * Copy every file even when the target already matches, stamped with the time of copying.
         * For a caller that needs the mtime bumped — staging that is about to be stamped, say —
         * rather than carried.
         */
        OVERWRITE_ALWAYS,

        /**
         * Carry each file's attributes across ({@code COPY_ATTRIBUTES}): every timestamp and,
         * where the filesystem keeps them, the permission bits, not only the modification time.
         *
         * <p>For a copy whose point is that the <em>relationship</em> between two files' mtimes
         * survives — a scratch checkout where {@code jk.toml} must still look older than
         * {@code jk-lock.toml}, so freshness behaves as it did in the original tree.
         */
        PRESERVE_ATTRIBUTES
    }

    /**
     * Whether {@code rel}, resolved against any directory, names something strictly below it:
     * no root (absolute, or a drive or root-relative path on Windows), not empty or {@code .} once
     * normalized, and not climbing out with {@code ..}. Lexical only; a link under the directory
     * can still lead out of it.
     */
    public static boolean isStrictlyBelow(String rel) {
        Path normalized = Path.of(rel).normalize();
        return normalized.getRoot() == null && !normalized.toString().isEmpty() && !normalized.startsWith("..");
    }

    /**
     * Whether {@code name}, resolved against a directory, names one entry directly inside it: not
     * empty, {@code .} or {@code ..}, no separator of either platform and no root (a Windows drive).
     */
    public static boolean isSingleSegment(String name) {
        if (name.isEmpty() || name.equals(".") || name.equals("..")) return false;
        if (name.indexOf('/') >= 0 || name.indexOf('\\') >= 0) return false;
        Path path;
        try {
            path = Path.of(name);
        } catch (InvalidPathException notAName) {
            return false;
        }
        return path.getRoot() == null && path.getNameCount() == 1;
    }

    private static final Pattern PLAIN_NAME = Pattern.compile("[A-Za-z0-9._-]+");

    /**
     * Whether a user-chosen name may become a directory name as it is: letters, digits, {@code .},
     * {@code _} and {@code -}, and not {@code .} or {@code ..}.
     */
    public static boolean isPlainName(String name) {
        return PLAIN_NAME.matcher(name).matches() && isSingleSegment(name);
    }

    /**
     * Whether {@code file} is something this host can execute.
     *
     * <p><strong>Not {@link Files#isExecutable}.</strong> That is the most expensive filesystem
     * predicate jk uses — measured at 33.4&nbsp;µs on Windows against 0.52 on Linux, a
     * <strong>64×</strong> gap — because the JDK implements EXECUTE access there as a
     * security-descriptor read plus an {@code AccessCheck}. Windows has no executable bit; what
     * decides whether a file runs is its extension, so the access check answers an expensive
     * question nobody asked. Thirteen call sites paid it, two of them per entry of a directory
     * listing.
     *
     * <p>So: on Windows, a regular file whose extension is in {@code PATHEXT} (defaulted when the
     * variable is unset or empty, which it is inside a stripped service environment). Elsewhere the
     * real access check, which is cheap and is the only correct answer.
     *
     * <p>Callers probing a <em>named</em> tool should still test the name themselves and reach here
     * last; this collapses one predicate, it does not reorder a caller's chain.
     */
    public static boolean isRunnable(Path file) {
        if (!Os.isWindows()) return Files.isExecutable(file);
        if (!Files.isRegularFile(file)) return false;
        String name = file.getFileName().toString();
        int dot = name.lastIndexOf('.');
        if (dot < 0) return false; // no extension: Windows will not run it
        String ext = name.substring(dot).toLowerCase(Locale.ROOT);
        for (String candidate : windowsExecutableExtensions()) {
            if (candidate.equals(ext)) return true;
        }
        return false;
    }

    /**
     * {@code PATHEXT}, lowercased and split, or the Windows default set when it is unset or blank.
     * Read once — {@code PATHEXT} cannot change inside one invocation, and thirteen callers probing
     * three names each over a fifty-entry {@code PATH} re-read it 150 times.
     */
    public static List<String> windowsExecutableExtensions() {
        List<String> memo = pathExt;
        if (memo != null) return memo;
        String raw = ProcessEnv.get("PATHEXT");
        List<String> parsed = new ArrayList<>();
        if (raw != null && !raw.isBlank()) {
            for (String part : raw.split(";")) {
                String t = part.trim().toLowerCase(Locale.ROOT);
                if (!t.isEmpty()) parsed.add(t.startsWith(".") ? t : "." + t);
            }
        }
        if (parsed.isEmpty()) {
            parsed = List.of(".com", ".exe", ".bat", ".cmd", ".vbs", ".js", ".ws", ".msc", ".ps1");
        }
        List<String> fresh = List.copyOf(parsed);
        pathExt = fresh;
        return fresh;
    }

    /** Memoized {@code PATHEXT}; see {@link #windowsExecutableExtensions()}. */
    private static volatile @Nullable List<String> pathExt;

    /**
     * Best-effort recursive delete. Swallows every I/O failure; a null or absent root is a no-op.
     *
     * <p><b>A symbolic link is removed, never entered.</b> That holds wherever the link turns up —
     * as the root, or anywhere inside the tree — and it is the reason this is written against
     * {@link Files#walkFileTree} rather than {@code Files.walk}. Both refuse to follow links by
     * default, but with the stream the rule is invisible: it lives in an omitted
     * {@code FileVisitOption}, so "cleanup left something behind" reads like a missing
     * {@code FOLLOW_LINKS} and one added enum constant turns this method into something that
     * deletes other people's files. Here the rule is a line of code in {@link #deleteOne} with a
     * test on it.
     *
     * <p>What this cannot defend against is a <em>caller</em> that hands over a path already
     * routed through a link — {@code <link>/sub} names a real directory, and no delete can tell it
     * from any other. Containment checks belong on the caller's side and have to compare real
     * paths, not string prefixes.
     */
    public static void deleteRecursively(@Nullable Path root) {
        if (root == null) return;
        try {
            new Wipe(null, true, false).run(List.of(root), DeleteParallelism.pool());
        } catch (IOException quietNeverThrows) {
            throw new AssertionError(quietNeverThrows);
        }
    }

    /** As {@link #deleteRecursively}, but a failed delete propagates instead of being swallowed. */
    public static void deleteRecursivelyOrThrow(Path root) throws IOException {
        deleteRecursivelyOrThrow(root, new Removed());
    }

    /**
     * As {@link #deleteRecursivelyOrThrow(Path)}, tallying what came off disk — what {@code jk
     * clean} prints. The tally is mutable on purpose: a delete that fails part-way still removed
     * everything it got to, and the caller's report has to say so.
     *
     * <p>A link counts as itself, not as its target: the bytes reclaimed by unlinking are the
     * link's own, and a report that added the target's size would claim space that is still in use.
     */
    public static void deleteRecursivelyOrThrow(Path root, Removed tally) throws IOException {
        deleteTrees(List.of(root), tally);
    }

    /**
     * Remove every one of {@code roots}, at once. Distinct roots fan out across {@link
     * DeleteParallelism#pool()}, and inside a tree each directory is a task — its files unlinked,
     * its subdirectories forked, then the directory itself — so post-order holds and a subtree that
     * fails does not stop its siblings. The tally grows as files go, so a caller may read it live.
     *
     * <p>A failure does not stop the walk: one undeletable file must not strand its deletable
     * siblings, and the tally has to match what actually came off disk. The caller gets the first
     * failure with any later ones attached as suppressed; a vanished entry is success, because
     * another process may be tearing the same tree down at the same time.
     */
    public static void deleteTrees(Collection<Path> roots, Removed tally) throws IOException {
        new Wipe(tally, false, false).run(roots, DeleteParallelism.pool());
    }

    /**
     * What {@link #deleteTrees} would tally for {@code roots}: regular files and their bytes,
     * walked the same way (links as leaves, never followed) so a delete that follows reaches
     * exactly this count.
     */
    public static Removed measureTrees(Collection<Path> roots) throws IOException {
        var tally = new Removed();
        new Wipe(tally, false, true).run(roots, DeleteParallelism.pool());
        return tally;
    }

    /** {@link #deleteTrees} on a pool of exactly {@code width}; the bench and the tests. */
    static void deleteTrees(Collection<Path> roots, Removed tally, int width) throws IOException {
        ForkJoinPool pool = DeleteParallelism.pool(width);
        try {
            new Wipe(tally, false, false).run(roots, pool);
        } finally {
            pool.shutdown();
        }
    }

    /**
     * One removal (or measurement) of a set of roots. {@code quiet} decides whether a failure is
     * swallowed or handed to the caller; {@code dry} walks and tallies without unlinking.
     */
    private static final class Wipe {
        /** Files of one directory handed to one forked task; below twice this the directory keeps them. */
        private static final int LEAF_BATCH = 128;

        private final @Nullable Removed tally;
        private final boolean quiet;
        private final boolean dry;
        private final ConcurrentLinkedQueue<IOException> failures = new ConcurrentLinkedQueue<>();

        Wipe(@Nullable Removed tally, boolean quiet, boolean dry) {
            this.tally = tally;
            this.quiet = quiet;
            this.dry = dry;
        }

        void run(Collection<Path> roots, ForkJoinPool pool) throws IOException {
            List<RootTask> tasks = new ArrayList<>();
            for (Path root : distinctTops(roots)) tasks.add(new RootTask(root));
            if (tasks.isEmpty()) return;
            if (tasks.size() == 1) {
                pool.invoke(tasks.get(0));
            } else {
                pool.invoke(new RecursiveAction() {
                    @Override
                    protected void compute() {
                        invokeAll(tasks);
                    }
                });
            }
            IOException first = null;
            for (IOException e : failures) {
                if (first == null) first = e;
                else if (first != e) first.addSuppressed(e);
            }
            if (first != null) throw first;
        }

        /**
         * {@code roots} without any root that lies under another one. A member's target sits under
         * the workspace's ({@code <workspace>/target/<rel>/}), and a walk that entered both counted
         * the nested tree twice against a delete that removed it once.
         */
        private static List<Path> distinctTops(Collection<Path> roots) {
            List<Path> sorted = new ArrayList<>();
            for (Path root : roots) {
                if (root != null) sorted.add(root.toAbsolutePath().normalize());
            }
            sorted.sort(null);
            List<Path> tops = new ArrayList<>();
            for (Path root : sorted) {
                boolean nested = false;
                for (Path top : tops) {
                    if (root.startsWith(top)) {
                        nested = true;
                        break;
                    }
                }
                if (!nested) tops.add(root);
            }
            return tops;
        }

        /** The root: absent is a no-op, a non-directory (a link above all) is one delete. */
        private final class RootTask extends RecursiveAction {
            private final Path root;

            RootTask(Path root) {
                this.root = root;
            }

            @Override
            protected void compute() {
                BasicFileAttributes attrs;
                try {
                    // NOFOLLOW: Files.exists() would follow, so a DANGLING link answered "absent"
                    // and the root was left standing — the one case that broke "remove the link".
                    attrs = Files.readAttributes(root, BasicFileAttributes.class, LinkOption.NOFOLLOW_LINKS);
                } catch (NoSuchFileException absent) {
                    return;
                } catch (IOException e) {
                    record(e);
                    return;
                }
                if (entersAsDirectory(attrs)) {
                    directory(root);
                } else {
                    record(leaf(root, attrs));
                }
            }
        }

        /** One directory: subdirectories forked, files unlinked here, then the directory itself. */
        private final class DirTask extends RecursiveAction {
            private final Path dir;

            DirTask(Path dir) {
                this.dir = dir;
            }

            @Override
            protected void compute() {
                directory(dir);
            }
        }

        private void directory(Path dir) {
            List<RecursiveAction> tasks = new ArrayList<>();
            List<Path> files = new ArrayList<>();
            List<@Nullable BasicFileAttributes> fileAttrs = new ArrayList<>();
            try (DirectoryStream<Path> children = Files.newDirectoryStream(dir)) {
                for (Path child : children) {
                    BasicFileAttributes attrs;
                    try {
                        attrs = Files.readAttributes(child, BasicFileAttributes.class, LinkOption.NOFOLLOW_LINKS);
                    } catch (IOException e) {
                        // Unreadable, or gone under us: try the delete anyway, as a leaf.
                        record(e);
                        files.add(child);
                        fileAttrs.add(null);
                        continue;
                    }
                    // A link to a directory is a leaf: unlinked, never entered. Do not follow.
                    if (entersAsDirectory(attrs)) {
                        tasks.add(new DirTask(child));
                    } else {
                        files.add(child);
                        fileAttrs.add(attrs);
                    }
                }
            } catch (NoSuchFileException gone) {
                return;
            } catch (IOException e) {
                // A failure to iterate is not a failure to delete: an unreadable directory may
                // well be removable, so still fall through to the delete below.
                record(e);
            }
            // A flat directory of thousands of files (a package, an action-cache tier) would
            // otherwise be one task's serial work: fork it in batches, keep the first one here.
            int from = files.size() > 2 * LEAF_BATCH ? LEAF_BATCH : files.size();
            for (int start = from; start < files.size(); start += LEAF_BATCH) {
                tasks.add(new LeafBatch(files, fileAttrs, start, Math.min(files.size(), start + LEAF_BATCH)));
            }
            if (!tasks.isEmpty()) tasks.forEach(ForkJoinTask::fork);
            for (int i = 0; i < from; i++) record(leaf(files.get(i), fileAttrs.get(i)));
            for (RecursiveAction task : tasks) task.join();
            if (!dry) record(deleteOne(dir, null, null));
        }

        /** A run of one directory's files, unlinked on another worker. */
        private final class LeafBatch extends RecursiveAction {
            private final List<Path> files;
            private final List<@Nullable BasicFileAttributes> attrs;
            private final int from;
            private final int to;

            LeafBatch(List<Path> files, List<@Nullable BasicFileAttributes> attrs, int from, int to) {
                this.files = files;
                this.attrs = attrs;
                this.from = from;
                this.to = to;
            }

            @Override
            protected void compute() {
                for (int i = from; i < to; i++) record(leaf(files.get(i), attrs.get(i)));
            }
        }

        /**
         * Only a real directory is entered. A Windows junction (or any other reparse point that is
         * not a symlink) reports {@code isDirectory()} <em>and</em> {@code isOther()}, and a walk
         * that trusted the first alone would descend into whatever the junction points at — a
         * sandbox's link to the real JDK cost that JDK once. It is a leaf: one delete removes the
         * junction and leaves its target alone.
         */
        private static boolean entersAsDirectory(BasicFileAttributes attrs) {
            return attrs.isDirectory() && !attrs.isOther();
        }

        /** A file or link: tallied when regular, unlinked unless dry. */
        private @Nullable IOException leaf(Path p, @Nullable BasicFileAttributes attrs) {
            if (dry) {
                if (tally != null && attrs != null && attrs.isRegularFile()) tally.add(attrs.size());
                return null;
            }
            return deleteOne(p, attrs, tally);
        }

        private void record(@Nullable IOException e) {
            // A vanished entry is not a failure — another process finished the job for us.
            if (e == null || quiet || e instanceof NoSuchFileException) return;
            failures.add(e);
        }
    }

    /**
     * One entry, never its target; returns the failure instead of throwing it, so the caller can
     * keep walking. {@code attrs} comes from the walk (already NOFOLLOW) so the tally sizes the
     * link and not what it points at; null means a directory, which counts as zero.
     */
    private static @Nullable IOException deleteOne(
            Path p, @Nullable BasicFileAttributes attrs, @Nullable Removed tally) {
        try {
            boolean gone = Files.deleteIfExists(p);
            if (gone && tally != null && attrs != null && attrs.isRegularFile()) {
                tally.add(attrs.size());
            }
            return null;
        } catch (AccessDeniedException denied) {
            // Windows refuses to delete a file whose DOS read-only bit is set — git marks every
            // pack file that way, so any tree holding a clone (the store's templates catalog) was
            // undeletable. Clear the bit and retry once; on POSIX (no DOS view) the denial stands.
            return clearReadOnlyAndRetry(p, attrs, tally, denied);
        } catch (IOException e) {
            return Os.isWindows() && e.getClass() == FileSystemException.class
                    ? retrySharingViolation(p, attrs, tally, e)
                    : e;
        }
    }

    private static @Nullable IOException clearReadOnlyAndRetry(
            Path p, @Nullable BasicFileAttributes attrs, @Nullable Removed tally, AccessDeniedException denied) {
        DosFileAttributeView dos = Files.getFileAttributeView(p, DosFileAttributeView.class, LinkOption.NOFOLLOW_LINKS);
        if (dos == null) return denied;
        try {
            dos.setReadOnly(false);
        } catch (IOException notTheProblem) {
            denied.addSuppressed(notTheProblem);
        }
        return retrySharingViolation(p, attrs, tally, denied);
    }

    /**
     * Delete {@code p} again after a Windows sharing violation, which OpenJDK reports as a bare
     * {@link FileSystemException}: some process still has the file, or the directory, open. A handle
     * usually goes moments after its owner exits, and callers stop what they know about before
     * deleting (the engines), so a short retry completes the wipe. Bounded tightly: a file nobody is
     * releasing must still fail fast, per file.
     */
    private static @Nullable IOException retrySharingViolation(
            Path p, @Nullable BasicFileAttributes attrs, @Nullable Removed tally, IOException denied) {
        for (int attempt = 0; ; attempt++) {
            try {
                boolean gone = Files.deleteIfExists(p);
                if (gone && tally != null && attrs != null && attrs.isRegularFile()) {
                    tally.add(attrs.size());
                }
                return null;
            } catch (IOException still) {
                if (attempt >= SHARING_VIOLATION_RETRIES) {
                    denied.addSuppressed(still);
                    return denied;
                }
                try {
                    Thread.sleep(SHARING_VIOLATION_BACKOFF_MILLIS);
                } catch (InterruptedException interrupted) {
                    Thread.currentThread().interrupt();
                    denied.addSuppressed(still);
                    return denied;
                }
            }
        }
    }

    /** Retries for a Windows sharing violation, about a second in all: an exited process's handles go within it. */
    private static final int SHARING_VIOLATION_RETRIES = 10;

    private static final long SHARING_VIOLATION_BACKOFF_MILLIS = 100;

    /**
     * Running tally for {@link #deleteTrees}: regular files and their bytes; directories and links
     * count as nothing. Written from every unlinking thread and readable live by another — the
     * progress row reads it while the delete runs.
     */
    public static final class Removed {
        private final LongAdder files = new LongAdder();
        private final LongAdder bytes = new LongAdder();

        public long files() {
            return files.sum();
        }

        public long bytes() {
            return bytes.sum();
        }

        void add(long size) {
            files.increment();
            bytes.add(size);
        }
    }
}
