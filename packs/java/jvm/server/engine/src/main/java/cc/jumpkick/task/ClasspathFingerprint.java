// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.TreeContent;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/**
 * Content (not path/mtime) fingerprint for cache keys: CAS path encodes the hash; local files use
 * raw content SHA ({@code file:…}); directories use a tree of the same. Packagers emit
 * byte-reproducible jars ({@code DeterministicZip}), so raw jar bytes are stable across no-op
 * rebuilds and match CAS digests seeded by {@link FileHashMemo#rememberContent} after clean→restore.
 * Missing entries become a distinct {@code missing:} token spelled with the entry's module-relative
 * path, so an absent jar is the same absence in every checkout and still distinct from its
 * neighbours.
 *
 * <p>Every walk here takes what {@link TreeContent} calls content, the same file set the packagers
 * write and the action cache stores: stamps and {@code .jk-*} scratch directories are left out,
 * every other file — dot-files included — is in.
 */
public final class ClasspathFingerprint {

    private ClasspathFingerprint() {}

    private static final String DIR = "dir:";

    /**
     * How one classpath entry's content identity is read. {@link #ON_DISK} reads what is there;
     * a forecast supplies one that answers for a wiped tree or jar with the identity of the output
     * the build restores before it keys on it, so the two compute the same key.
     */
    @FunctionalInterface
    public interface EntryIdentity {
        String of(Path entry) throws IOException;
    }

    /** The identity of what is on disk: {@link #entry(Path)}. */
    public static final EntryIdentity ON_DISK = ClasspathFingerprint::entry;

    /** Order-independent content fingerprint of a list of classpath entries. */
    public static String of(List<Path> entries) throws IOException {
        return of(entries, ON_DISK);
    }

    /** As {@link #of(List)} with each entry's identity read through {@code identity}. */
    public static String of(List<Path> entries, EntryIdentity identity) throws IOException {
        List<String> parts = new ArrayList<>(entries.size());
        for (Path p : entries) parts.add(identity.of(p));
        parts.sort(Comparator.naturalOrder());
        return Hashing.sha256Hex(String.join("\n", parts));
    }

    /**
     * Directory fingerprint matching {@link #entry(Path)} for a classes tree that is not on disk —
     * typically the outputs map from a compile action record after {@code jk clean}. Keys are
     * forward-slash relative paths; values are content SHA-256 hex. Stamp / {@code .jk-*} scratch
     * paths are ignored like a live tree walk. {@link #entry(Path)} routes a live directory through
     * here too, so the two can never disagree about what a tree's token is.
     */
    public static String entryFromOutputDigests(Map<String, String> relPathToSha256) {
        if (relPathToSha256 == null || relPathToSha256.isEmpty()) {
            return DIR + Hashing.sha256Hex("");
        }
        List<String> files = new ArrayList<>();
        for (Map.Entry<String, String> e : relPathToSha256.entrySet()) {
            String rel = e.getKey().replace('\\', '/');
            if (rel.isEmpty() || !TreeContent.isContent(rel)) continue;
            if (e.getValue() == null || e.getValue().isBlank()) continue;
            files.add(rel + ":" + e.getValue());
        }
        files.sort(Comparator.naturalOrder());
        return DIR + Hashing.sha256Hex(String.join("\n", files));
    }

    /**
     * Memoized content digest of every {@link TreeContent} file under {@code root}, keyed by
     * forward-slash relative path: the walk the packagers read the same tree with.
     */
    private static void hashInto(Path root, Map<String, String> digests) throws IOException {
        Map<String, String> projected = ProjectedFiles.at(root);
        if (projected != null) {
            digests.putAll(projected);
            return;
        }
        // Through PathUtil (under TreeContent) rather than a hand-rolled walkFileTree: a directory
        // read is a native call the virtual-thread scheduler does not compensate for, so a walk holds its carrier
        // until it ends. This is the largest walk a forecast runs, and the forecast now runs a
        // wave of them at once — without the helper's periodic yield they would leave every other
        // virtual thread in the engine unscheduled for as long as the wave lasts.
        TreeContent.forEach(root, (rel, f, attrs) -> {
            digests.put(rel, FileHashMemo.contentHash(f.toAbsolutePath().normalize(), attrs));
        });
    }

    /**
     * Content identity of a single entry (CAS blob, jar, classes dir, or missing). A {@link
     * ProjectedFiles} root is the tree the build lays there.
     */
    public static String entry(Path p) throws IOException {
        Path abs = p.toAbsolutePath().normalize();
        Map<String, String> projected = ProjectedFiles.at(abs);
        if (projected != null) {
            return projected.isEmpty() ? "missing:" + PortablePath.of(abs) : entryFromOutputDigests(projected);
        }
        BasicFileAttributes attrs;
        try {
            // One attribute read answers directory / regular / missing, where three predicates
            // would each re-resolve the path.
            attrs = Files.readAttributes(abs, BasicFileAttributes.class);
        } catch (IOException absent) {
            return "missing:" + PortablePath.of(abs);
        }
        if (attrs.isDirectory()) {
            // Through entryFromOutputDigests so a live tree and the same tree read back out of an
            // action record cannot drift: one place decides what a directory token is.
            Map<String, String> digests = new TreeMap<>();
            hashInto(abs, digests);
            return entryFromOutputDigests(digests);
        }
        // Raw content for jars and non-jars alike: deterministic packaging makes raw stable, and
        // rememberContent can seed it for free after an action-cache restore. The memo is what
        // stops every build from re-hashing each non-CAS jar (repos/ deps, sibling module jars,
        // worker fat jars).
        if (attrs.isRegularFile()) return "file:" + FileHashMemo.contentHash(abs, attrs);
        return "missing:" + PortablePath.of(abs);
    }
}
