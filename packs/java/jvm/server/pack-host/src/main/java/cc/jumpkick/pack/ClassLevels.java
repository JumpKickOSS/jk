// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.repo.RepoArtifactStore;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Enumeration;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.jspecify.annotations.Nullable;

/**
 * The Java line a class path's jars need: the newest class-file version among them, read from each
 * jar's own classes (not a multi-release jar's {@code META-INF/versions}, not {@code
 * module-info.class}, which a jar for 8 compiles for 9). A member whose tests are written for 17
 * and whose test class path holds Lucene built for 21 cannot load it on JDK 17 (analysis-ik's
 * ik-core, {@code UnsupportedClassVersionError}): {@link TestJdk} raises the tests' line to it.
 *
 * <p>A jar is read on this machine when it is there: its URL a file (jk's store, the Maven
 * repository), or verified in the store's Maven-layout tree of its repository, where the lock's
 * resolve keeps the jars it downloaded. Else it is fetched through jkd ({@code fetch/get}), checked
 * against its locked digest and kept in that tree, so the answer is the same cold and warm and a
 * jar is fetched for this at most once per machine. Each jar's line is remembered by its digest.
 */
final class ClassLevels {

    private ClassLevels() {}

    /** The line a class path needs and the jar that needs it; {@link #NONE} when no jar says. */
    record Need(int feature, String jar) {
        static final Need NONE = new Need(0, "");
    }

    /** How many of a jar's classes are read: its own classes share one level in practice. */
    static final int CLASSES_READ = 16;

    /** A jar's line by its digest ({@code sha256:<hex>}); 0 for a jar with no class to read. */
    private static final Map<String, Integer> LINES = new ConcurrentHashMap<>();

    /**
     * The newest line {@code pkgs} need, fetching through {@code jkd} the jars this machine lacks
     * into the repository trees of the store at {@code store}. A jar that could not be read says
     * nothing, and why goes to {@code unread} by its file name.
     */
    static Need of(List<Resolutions.Pkg> pkgs, JkdFetch.@Nullable Caller jkd, Path store, Map<String, String> unread) {
        Need need = Need.NONE;
        for (Resolutions.Pkg k : pkgs) {
            if (!k.file().endsWith(".jar")) continue;
            int line = line(k, jkd, store, unread);
            if (line > need.feature()) need = new Need(line, k.file());
        }
        return need;
    }

    private static int line(Resolutions.Pkg k, JkdFetch.@Nullable Caller jkd, Path store, Map<String, String> unread) {
        Integer known = LINES.get(k.digest());
        if (known != null) return known;
        int line;
        try {
            line = read(k, jkd, store);
        } catch (IOException e) {
            // Not readable here (offline, gone from its repository): the build's own fetch says so.
            unread.put(k.file(), String.valueOf(e.getMessage()));
            return 0;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return 0;
        }
        if (LINES.size() > 16_384) LINES.clear();
        LINES.put(k.digest(), line);
        return line;
    }

    private static int read(Resolutions.Pkg k, JkdFetch.@Nullable Caller jkd, Path store)
            throws IOException, InterruptedException {
        if (k.url() == null) {
            throw new IOException(
                    k.unavailable() == null ? Errors.notHere(k.file()) : "not on this machine, and " + k.unavailable());
        }
        URI url = URI.create(k.url());
        if ("file".equals(url.getScheme())) return feature(Path.of(url));
        if (!k.digest().startsWith(SHA256)) throw new IOException("its digest " + k.digest() + " is not a sha256");
        String hex = k.digest().substring(SHA256.length());
        String rel = relativePath(k);
        RepoArtifactStore repo =
                rel == null ? RepoArtifactStore.NONE : RepoArtifactStore.forSource(store, k.source(), false);
        if (rel != null) {
            Optional<Path> kept = repo.locate(rel, hex);
            if (kept.isPresent()) return feature(kept.get());
        }
        if (jkd == null) throw new IOException("not on this machine, and jkd serves no fetch/get");
        Map<String, Object> r = jkd.fetch(k.url(), k.realm());
        if (J.bool(r, "notFound")) throw new IOException(k.url() + " was not found");
        Path body = Path.of(J.str(r, "path", ""));
        try {
            String got = Hashing.sha256Hex(body);
            if (!got.equalsIgnoreCase(hex))
                throw new IOException("its bytes hash to sha256:" + got + ", not " + k.digest());
            if (rel != null) {
                try {
                    repo.materialize(rel, body, hex, true);
                } catch (IOException held) {
                    // Kept by another process: read again the next time, the line is the same.
                    Log.info("pack-host: " + k.file() + " was not kept in the store: " + held.getMessage());
                }
            }
            return feature(body);
        } finally {
            Files.deleteIfExists(body);
        }
    }

    /** {@code k}'s path in a Maven-layout tree ({@code g/r/o/u/p/name/version/file}); null when it is no Maven package. */
    private static @Nullable String relativePath(Resolutions.Pkg k) {
        if (!k.id().startsWith("maven:")) return null;
        String[] ga = k.id().substring("maven:".length()).split(":");
        if (ga.length < 2 || ga[0].isEmpty() || ga[1].isEmpty()) return null;
        return ga[0].replace('.', '/') + "/" + ga[1] + "/" + k.version() + "/" + k.file();
    }

    private static final String SHA256 = "sha256:";

    /**
     * The Java line of the newest of the first {@link #CLASSES_READ} classes of {@code jar} (class
     * file 65 is 21); 0 when it holds none.
     */
    static int feature(Path jar) throws IOException {
        int newest = 0;
        int read = 0;
        try (ZipFile z = new ZipFile(jar.toFile())) {
            for (Enumeration<? extends ZipEntry> es = z.entries(); es.hasMoreElements() && read < CLASSES_READ; ) {
                ZipEntry e = es.nextElement();
                String n = e.getName();
                if (e.isDirectory()
                        || !n.endsWith(".class")
                        || n.startsWith("META-INF/")
                        || n.endsWith("module-info.class")) continue;
                read++;
                try (InputStream in = z.getInputStream(e)) {
                    byte[] h = in.readNBytes(8);
                    if (h.length < 8
                            || (h[0] & 0xff) != 0xca
                            || (h[1] & 0xff) != 0xfe
                            || (h[2] & 0xff) != 0xba
                            || (h[3] & 0xff) != 0xbe) continue;
                    int major = ((h[6] & 0xff) << 8) | (h[7] & 0xff);
                    newest = Math.max(newest, major - 44);
                }
            }
        }
        return newest;
    }
}
