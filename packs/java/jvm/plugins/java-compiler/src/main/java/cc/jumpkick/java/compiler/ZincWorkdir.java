// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.AccessDeniedException;
import java.nio.file.FileSystemException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.attribute.BasicFileAttributes;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import java.util.Set;
import java.util.StringJoiner;
import java.util.TreeSet;
import java.util.concurrent.TimeUnit;
import java.util.zip.GZIPInputStream;
import org.jspecify.annotations.Nullable;
import sbt.internal.inc.FileAnalysisStore;
import xsbti.compile.AnalysisContents;
import xsbti.compile.AnalysisStore;

/**
 * The incremental workdir: where the Zinc analysis lives, and every read and write of it. The
 * analysis path and its marker files are derived once from the workdir and the store from the
 * path, so a read and the compile that wrote it always name the same file; the Windows retry
 * ladder around deleting and replacing that file lives here too.
 */
final class ZincWorkdir {

    /** Windows may deny a delete or a replace while another handle lingers; POSIX EACCES is permanent. */
    private static final int LOCK_ATTEMPTS = 8;

    private final Path analysisFile;
    private final Path aggregatingMarker;
    private final Path analysisOffMarker;
    private final Path processorsMarker;
    private final @Nullable Path root;

    private ZincWorkdir(Path workdir) {
        this.analysisFile = workdir.resolve("zinc");
        this.aggregatingMarker = workdir.resolve("aggregating");
        this.analysisOffMarker = workdir.resolve("analysis-off");
        this.processorsMarker = workdir.resolve("processors");
        this.root = PortableAnalysis.rootOf(workdir).orElse(null);
    }

    static ZincWorkdir of(Path workdir) {
        return new ZincWorkdir(workdir);
    }

    /**
     * Zinc's own store over {@link #analysisFile} — the only place the two are paired — spelling the
     * paths under the project root portably ({@link PortableAnalysis}).
     */
    AnalysisStore store() {
        return FileAnalysisStore.binary(analysisFile.toFile(), PortableAnalysis.mappers(root));
    }

    Path analysisFile() {
        return analysisFile;
    }

    boolean hasAnalysis() {
        return Files.isRegularFile(analysisFile);
    }

    /**
     * True when the last run used an aggregating annotation processor. Such a processor sees every
     * source every round, so no partial invalidation is sound and the next run must be full.
     */
    boolean aggregating() {
        return Files.isRegularFile(aggregatingMarker);
    }

    void markAggregating(boolean aggregating) throws IOException {
        if (aggregating) {
            Files.writeString(aggregatingMarker, "1\n");
        } else {
            Files.deleteIfExists(aggregatingMarker);
        }
    }

    /** An aggregating previous run invalidates the analysis outright, so drop it. */
    void discardAnalysisIfAggregating() throws IOException {
        if (aggregating()) Files.deleteIfExists(analysisFile);
    }

    /**
     * True when the processor path's contents, or the resources the processors read, differ from
     * what the analysis was last written against ({@link #processorDigest(List, Path)}). Zinc's setup
     * records the processor path as strings, so a processor rebuilt in place under the same path — a
     * sibling module's {@code target/classes} — would otherwise invalidate nothing and its consumers'
     * generated code would stay stale.
     */
    boolean processorsChanged(String processorDigest) {
        try {
            List<String> marker = Files.isRegularFile(processorsMarker)
                    ? Files.readAllLines(processorsMarker, StandardCharsets.UTF_8)
                    : List.of();
            String recorded = marker.isEmpty() ? "" : marker.get(0).strip();
            return !recorded.equals(processorDigest);
        } catch (IOException e) {
            return true;
        }
    }

    /**
     * What the last compile's processors could see of the classes directories on their path, as its
     * marker recorded it: null, every directory whole, when there is no marker or it says so.
     */
    @Nullable
    Sight sightRecorded() {
        try {
            if (!Files.isRegularFile(processorsMarker)) return null;
            List<String> lines = Files.readAllLines(processorsMarker, StandardCharsets.UTF_8);
            if (lines.size() < 3 || lines.get(1).equals(Sight.EVERYTHING)) return null;
            Set<Path> served = new HashSet<>();
            for (String spelled : fields(lines.get(1))) served.add(unspell(spelled));
            return new Sight(served, Set.copyOf(fields(lines.get(2))));
        } catch (IOException | RuntimeException unreadable) {
            return null;
        }
    }

    /** A changed processor path invalidates every generated class, so drop the analysis outright. */
    void discardAnalysisIfProcessorsChanged(String processorDigest) throws IOException {
        if (processorsChanged(processorDigest)) Files.deleteIfExists(analysisFile);
    }

    /**
     * The class-output paths of the resources the processors read through the Filer, as the last
     * compile recorded them under its digest; none when no processor read one.
     */
    Set<String> resourcesRead() {
        Set<String> out = new TreeSet<>();
        try {
            if (!Files.isRegularFile(processorsMarker)) return out;
            List<String> lines = Files.readAllLines(processorsMarker, StandardCharsets.UTF_8);
            for (String line : lines.subList(Math.min(3, lines.size()), lines.size())) {
                if (!line.isEmpty()) out.add(GeneratedProvenance.unescape(line));
            }
        } catch (IOException unreadable) {
            // The digest check reads the same marker and calls it changed; nothing is lost.
        }
        return out;
    }

    /**
     * Record the processor path, what the processors could see of it ({@code sight}, null for
     * everything) and the resources they read ({@link #resourcesRead}) the analysis just written was
     * compiled with; no marker means no processors. A {@code partial} compile ran the processors over
     * some sources only, so what they saw and read before still counts. The file is the digest on its
     * first line, the directories served from on the second ({@link Sight#EVERYTHING} for all), the
     * packages looked in on the third (each escaped, tab-separated), then one escaped class-output
     * path per line.
     */
    void markProcessors(
            List<Path> processorPath,
            @Nullable Sight sight,
            Path classOutput,
            boolean partial,
            ApProvenance provenance)
            throws IOException {
        Set<String> read = partial ? resourcesRead() : new TreeSet<>();
        read.addAll(
                CopiedResources.of(classOutput).read(provenance.reads(), provenance.generated.keySet(), classOutput));
        Sight seen = partial ? Sight.union(sight, sightRecorded()) : sight;
        String digest = processorDigest(processorPath, seen, classOutput, read);
        if (digest.isEmpty()) {
            Files.deleteIfExists(processorsMarker);
            return;
        }
        StringBuilder marker = new StringBuilder(digest).append('\n');
        if (seen == null) {
            marker.append(Sight.EVERYTHING).append("\n\n");
        } else {
            StringJoiner served = new StringJoiner("\t");
            for (Path d : new TreeSet<>(seen.served())) served.add(GeneratedProvenance.escape(spell(d)));
            StringJoiner packages = new StringJoiner("\t");
            for (String pkg : new TreeSet<>(seen.packages())) packages.add(GeneratedProvenance.escape(pkg));
            marker.append(served).append('\n').append(packages).append('\n');
        }
        for (String rel : read) marker.append(GeneratedProvenance.escape(rel)).append('\n');
        Files.writeString(processorsMarker, marker, StandardCharsets.UTF_8);
    }

    private static List<String> fields(String line) {
        List<String> out = new ArrayList<>();
        if (line.isEmpty()) return out;
        for (String f : line.split("\t", -1)) out.add(GeneratedProvenance.unescape(f));
        return out;
    }

    /** A path as the marker spells it: under the project root, from there ({@link PortableAnalysis}). */
    private String spell(Path p) {
        String text = p.toAbsolutePath().normalize().toString();
        return root == null ? text : PortableAnalysis.replace(text, rootText(root), PortableAnalysis.MARK);
    }

    private Path unspell(String spelled) {
        String text = root == null ? spelled : PortableAnalysis.replace(spelled, PortableAnalysis.MARK, rootText(root));
        return Path.of(text).toAbsolutePath().normalize();
    }

    private static String rootText(Path root) {
        return root.toAbsolutePath().normalize().toString();
    }

    /**
     * What a compile's processors could see of the classes directories on their path: the
     * directories their loader served a class or a resource from ({@code served}, absolute and
     * normal), and the package directories, relative and lower-cased, it looked a name up in. Null
     * where a {@code Sight} is asked for means every directory, as when javac ran the processors on a
     * loader of its own.
     */
    record Sight(Set<Path> served, Set<String> packages) {
        /** The marker's second line when every directory counts whole. */
        static final String EVERYTHING = "*";

        Sight {
            served = Set.copyOf(served);
            packages = Set.copyOf(packages);
        }

        static @Nullable Sight union(@Nullable Sight a, @Nullable Sight b) {
            if (a == null || b == null) return null;
            Set<Path> served = new HashSet<>(a.served);
            served.addAll(b.served);
            Set<String> packages = new HashSet<>(a.packages);
            packages.addAll(b.packages);
            return new Sight(served, packages);
        }
    }

    /** Whether {@code options} turn annotation processing on: javac then runs what it finds. */
    static boolean processingAsked(List<String> options) {
        for (String o : options) {
            if (o.equals("-proc:full") || o.equals("-proc:only") || o.equals("-processor")) return true;
        }
        return false;
    }

    /**
     * The processor path as processors that saw {@code sight} of it could tell it apart ({@link
     * #sightDigest(List, Sight, Path)}); the empty string when there is none. What a pooled loader
     * is reused on ({@link ProcessorLoaders#processorsFor}).
     */
    static String sightDigest(List<Path> processorPath, @Nullable Sight sight) throws IOException {
        return sightDigest(processorPath, sight, null);
    }

    /**
     * The processor path as processors that saw {@code sight} of it could tell it apart: each
     * entry's path; for a jar its size and mtime; for a classes directory the loader served from, or
     * every one when {@code sight} is null, the sorted (relative path, content hash) of every file
     * in it ({@link #classpathDigest}); for any other classes directory the same of each file and
     * directory whose parent is a package the loader looked a name up in, compared without case, so
     * a name the processors missed there that now resolves moves it; and for an absent entry that
     * it is absent. The rest of such a directory, a sibling module's classes on a classpath that
     * holds Lombok, changed nothing the processors ran. An entry under {@code root} is spelled from
     * there.
     */
    private static String sightDigest(List<Path> processorPath, @Nullable Sight sight, @Nullable Path root)
            throws IOException {
        if (processorPath.isEmpty()) return "";
        MessageDigest digest = Hashing.newSha256();
        String rootText = root == null ? "" : rootText(root);
        for (Path entry : processorPath) {
            Path at = entry.toAbsolutePath().normalize();
            if (sight == null || sight.served().contains(at) || !Files.isDirectory(entry)) {
                digest.update((classpathDigest(List.of(entry), root) + "\n").getBytes(StandardCharsets.UTF_8));
                continue;
            }
            String spelled = at.toString();
            if (root != null) spelled = PortableAnalysis.replace(spelled, rootText, PortableAnalysis.MARK);
            digest.update(("unserved\t" + spelled + "\n").getBytes(StandardCharsets.UTF_8));
            List<String> visible = new ArrayList<>();
            PathUtil.forEachEntry(entry, dir -> false, (p, attrs) -> {
                if (p.equals(entry)) return true;
                Path rel = entry.relativize(p);
                Path parent = rel.getParent();
                String pkg = parent == null ? "" : parent.toString().replace(File.separatorChar, '/');
                if (!sight.packages().contains(pkg.toLowerCase(Locale.ROOT))) return true;
                String name = rel.toString().replace(File.separatorChar, '/');
                if (attrs.isDirectory()) visible.add(name + "/");
                else visible.add(name + "\t" + (Files.isRegularFile(p) ? ContentHashes.of(p) : "other"));
                return true;
            });
            Collections.sort(visible);
            for (String line : visible) digest.update((line + "\n").getBytes(StandardCharsets.UTF_8));
        }
        return Hashing.hex(digest.digest());
    }

    /**
     * The digest the analysis was written against, for the processor path as it is now and what the
     * last compile's processors saw of it ({@link #sightRecorded}), with the contents of the
     * resources the processors read from {@code classOutput} last time ({@link #resourcesRead}): an
     * edit of one changes what the processors produce, and the analysis goes as for a changed
     * processor. A resource no processor read — Lombok, Error Prone and NullAway read none — leaves
     * the digest alone. A processor entry under the project root is spelled from the root, so the
     * marker holds in every checkout.
     */
    String processorDigest(List<Path> processorPath, Path classOutput) throws IOException {
        return processorDigest(processorPath, sightRecorded(), classOutput, resourcesRead());
    }

    private String processorDigest(
            List<Path> processorPath, @Nullable Sight sight, Path classOutput, Set<String> read) throws IOException {
        String processors = sightDigest(processorPath, sight, root);
        return processors.isEmpty()
                ? processors
                : processors + CopiedResources.of(classOutput).stamp(classOutput, read);
    }

    /** {@link #processorsChanged(String)} over {@link #processorDigest(List, Path)}; unreadable counts as changed. */
    boolean processorsChanged(List<Path> processorPath, Path classOutput) {
        try {
            return processorsChanged(processorDigest(processorPath, classOutput));
        } catch (IOException e) {
            return true;
        }
    }

    /**
     * The type Zinc's Java analysis could not load with this worker's JDK the last time it ran here
     * over {@code classpath}, or empty when the analysis runs. While set, every compile in this
     * workdir over that classpath is a full javac run with no analysis. A marker left by another
     * classpath is stale — the entry whose supertype could not be loaded may have changed — so it
     * is dropped and the analysis is tried again; {@code jk clean} takes the marker with the
     * workdir. The classpath is digested only when a marker exists.
     */
    Optional<String> analysisOff(List<Path> classpath) {
        try {
            if (!Files.isRegularFile(analysisOffMarker)) return Optional.empty();
            List<String> lines = Files.readAllLines(analysisOffMarker);
            if (lines.size() >= 2 && lines.get(0).strip().equals(classpathDigest(classpath, null))) {
                return Optional.of(lines.get(1).strip());
            }
            Files.deleteIfExists(analysisOffMarker);
            return Optional.empty();
        } catch (IOException e) {
            return Optional.empty();
        }
    }

    /**
     * Turn the analysis off for this workdir under {@code classpath}, naming the type it could not
     * load, and drop what it wrote.
     */
    void markAnalysisOff(String missingType, List<Path> classpath) throws IOException {
        Files.createDirectories(analysisOffMarker.getParent());
        Files.writeString(analysisOffMarker, classpathDigest(classpath, null) + "\n" + missingType + "\n");
        tryDeleteAnalysis();
    }

    /**
     * What a compile or processor path looks like right now, as one digest: each entry's path, then
     * for a jar its size and mtime and for a classes directory the sorted (relative path, content
     * hash) of every file in it; an absent entry digests as absent. A sibling module rebuilt with
     * the bytes it had keeps the digest, so its consumers stay incremental; the hashes are memoised
     * by size and mtime ({@link ContentHashes}), so an untouched file is read once per worker. A path
     * under {@code root} is spelled as {@link PortableAnalysis} spells it.
     */
    private static String classpathDigest(List<Path> classpath, @Nullable Path root) throws IOException {
        MessageDigest digest = Hashing.newSha256();
        String rootText = root == null ? "" : root.toAbsolutePath().normalize().toString();
        for (Path entry : classpath) {
            String spelled = entry.toAbsolutePath().normalize().toString();
            if (root != null) spelled = PortableAnalysis.replace(spelled, rootText, PortableAnalysis.MARK);
            digest.update((spelled + "\n").getBytes(StandardCharsets.UTF_8));
            if (Files.isDirectory(entry)) {
                List<String> listing = new ArrayList<>();
                PathUtil.forEachRegularFile(
                        entry,
                        (file, attrs) ->
                                listing.add(entry.relativize(file).toString().replace(File.separatorChar, '/')
                                        + "\t"
                                        + ContentHashes.of(file, attrs)));
                Collections.sort(listing);
                for (String line : listing) digest.update((line + "\n").getBytes(StandardCharsets.UTF_8));
            } else if (Files.isRegularFile(entry)) {
                digest.update((shape(Files.readAttributes(entry, BasicFileAttributes.class)) + "\n")
                        .getBytes(StandardCharsets.UTF_8));
            } else {
                digest.update("absent\n".getBytes(StandardCharsets.UTF_8));
            }
        }
        return Hashing.hex(digest.digest());
    }

    private static String shape(BasicFileAttributes attrs) {
        return "\t" + attrs.size() + "\t" + attrs.lastModifiedTime().to(TimeUnit.NANOSECONDS);
    }

    /**
     * Read the persisted Zinc analysis, tolerating corruption. A truncated file or a schema bump
     * (e.g. a Zinc dependency upgrade) must not fail every build until a manual {@code --rebuild}:
     * delete the unreadable file and report "no analysis" so the caller falls through to a clean
     * full compile.
     *
     * <p>Unreadability surfaces either way — a thrown parse error, or an empty {@link Optional} over
     * a file that plainly exists — and both mean the same thing, so both delete it. Left in place it
     * is a file every later {@code store.set} must replace and no read can ever use.
     *
     * <p>Do not call {@code store.get()} on a non-gzip file. Zinc opens a {@code FileInputStream}
     * then wraps it in {@link GZIPInputStream}; a bad magic throws in that constructor and never
     * closes the stream. Windows then refuses to delete or replace the analysis file.
     */
    Optional<AnalysisContents> readAnalysis(AnalysisStore store) {
        if (!Files.isRegularFile(analysisFile)) {
            return Optional.empty();
        }
        if (!gzipHeaderReadable(analysisFile)) {
            tryDeleteAnalysis();
            return Optional.empty();
        }
        try {
            Optional<AnalysisContents> got = store.get();
            if (got.isEmpty()) {
                tryDeleteAnalysis();
            }
            return got;
        } catch (RuntimeException e) {
            tryDeleteAnalysis();
            return Optional.empty();
        }
    }

    /**
     * Zinc's binary store is gzip. Opens and closes the file ourselves so a bad header cannot leak
     * a handle the way {@code store.get()} does. Shared with {@link ClasspathAnalyses}, which reads
     * other modules' analysis files under the same store.
     */
    static boolean gzipHeaderReadable(Path analysisFile) {
        try (InputStream raw = Files.newInputStream(analysisFile)) {
            new GZIPInputStream(raw).close();
            return true;
        } catch (IOException e) {
            return false;
        }
    }

    /**
     * {@code store.set}, retried while Windows refuses to replace the analysis file because another
     * handle still holds it. Zinc's Scala {@code set} declares no checked exceptions yet lets {@code
     * IO.move}'s {@link IOException} escape at runtime, so the catch has to be {@link Exception} for
     * the retry to see it at all.
     */
    void persistAnalysis(AnalysisStore store, AnalysisContents contents) throws IOException {
        // The workdir is cache, which a prune may have taken mid-compile; this compile's analysis is
        // still the one that describes its output.
        Path dir = analysisFile.getParent();
        if (dir != null) Files.createDirectories(dir);
        for (int attempt = 1; ; attempt++) {
            try {
                store.set(contents);
                return;
            } catch (Exception e) {
                if (!Os.isWindows() || !isSharingViolation(e) || attempt == LOCK_ATTEMPTS) {
                    if (e instanceof RuntimeException re) throw re;
                    throw e instanceof IOException io ? io : new IOException(e);
                }
                tryDeleteAnalysis();
                sleepBriefly(attempt);
            }
        }
    }

    /**
     * A Windows sharing denial, recognised by exception type: the system message is localized, so
     * matching its English text would silently never fire on a German or Japanese host. Only asked
     * on Windows — a POSIX {@link AccessDeniedException} is EACCES and permanent.
     */
    private static boolean isSharingViolation(Throwable e) {
        return Errors.inChain(e, FileSystemException.class) != null;
    }

    /**
     * Remove the analysis file. On POSIX one {@code deleteIfExists} is the whole story. Windows may
     * deny the delete while another handle lingers ({@link FileSystemException}, not
     * {@link AccessDeniedException} — sharing violation is ERROR_SHARING_VIOLATION), so rename it
     * out of the way — allowed where deleting is not — and retry when even that is refused.
     */
    private void tryDeleteAnalysis() {
        for (int attempt = 1; ; attempt++) {
            try {
                Files.deleteIfExists(analysisFile);
                return;
            } catch (IOException e) {
                if (!Os.isWindows() || !isSharingViolation(e) || attempt == LOCK_ATTEMPTS) return;
                if (renameAside(analysisFile)) return;
                sleepBriefly(attempt);
            }
        }
    }

    /** Move {@code file} aside so a fresh one can take its name; false when even that is denied. */
    private static boolean renameAside(Path file) {
        Path junk = file.resolveSibling(file.getFileName() + ".stale-" + Clock.SYSTEM.nanos());
        try {
            Files.move(file, junk, StandardCopyOption.REPLACE_EXISTING);
        } catch (IOException e) {
            return false;
        }
        try {
            Files.deleteIfExists(junk);
        } catch (IOException ignored) {
            junk.toFile().deleteOnExit();
        }
        return true;
    }

    private static void sleepBriefly(int attempt) {
        try {
            Thread.sleep(5L * attempt);
        } catch (InterruptedException ie) {
            Thread.currentThread().interrupt();
        }
    }
}
