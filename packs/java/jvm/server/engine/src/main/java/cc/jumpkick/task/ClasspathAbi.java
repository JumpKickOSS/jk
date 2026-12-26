// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import cc.jumpkick.host.BuildStamps;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.TreeContent;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.atomic.AtomicLong;
import java.util.zip.ZipException;

/**
 * Whole-entry JVM ABI token for a jar or classes directory. {@code abi:<sha256>} of the sorted
 * per-class API lines and of what else a dependent's compile takes from the entry ({@link
 * CopiedCode}), digested as they are read so no jar's API text is ever held whole; {@code
 * missing:<module-relative path>} when the path is absent. Memoized on {@link
 * ClasspathFingerprint#entry} so the second sighting of the same bytes is a lookup.
 */
public final class ClasspathAbi {

    private static final AtomicLong EXTRACTS = new AtomicLong();

    /** Memo keys carry the extractor's format, so a memo filled by an earlier {@link ClassAbi} is a miss. */
    private static final String MEMO_NAMESPACE = "abi." + ClassAbi.FORMAT + ":";

    private ClasspathAbi() {}

    public static String token(Path entry) throws IOException {
        Path abs = entry.toAbsolutePath().normalize();
        BasicFileAttributes attrs;
        try {
            attrs = Files.readAttributes(abs, BasicFileAttributes.class);
        } catch (IOException absent) {
            return "missing:" + PortablePath.of(abs);
        }
        if (!attrs.isRegularFile() && !attrs.isDirectory()) {
            return "missing:" + PortablePath.of(abs);
        }
        String identity = ClasspathFingerprint.entry(abs);
        return token(abs, attrs, identity);
    }

    private static String token(Path abs, BasicFileAttributes attrs, String identity) throws IOException {
        if (identity.startsWith("missing:")) return identity;
        String hit = AbiMemo.get(MEMO_NAMESPACE + identity);
        if (hit != null) return hit;
        EXTRACTS.incrementAndGet();
        // The lines are digested as they are extracted, one class at a time, never held together:
        // a compiler-sized jar has an API text of hundreds of megabytes, and several modules key
        // their classpaths at once on a cold memo. The digest is over the same bytes a join would
        // have produced — each line, "\n" between lines — so the token is the same word.
        Lines digest = new Lines();
        boolean runs = extract(abs, attrs, identity, digest);
        AbiMemo.put(RUNS_NAMESPACE + identity, Boolean.toString(runs));
        String abi = "abi:" + digest.hex();
        AbiMemo.put(MEMO_NAMESPACE + identity, abi);
        return abi;
    }

    /**
     * Both {@link #token} and {@link #resources} from one {@link ClasspathFingerprint#entry} walk when
     * {@code cp} is {@link ClasspathAbi#token}.
     */
    public static String tokenWithResources(Path entry) throws IOException {
        Path abs = entry.toAbsolutePath().normalize();
        BasicFileAttributes attrs;
        try {
            attrs = Files.readAttributes(abs, BasicFileAttributes.class);
        } catch (IOException absent) {
            String missing = "missing:" + PortablePath.of(abs);
            return missing + "+res:" + missing;
        }
        if (!attrs.isRegularFile() && !attrs.isDirectory()) {
            String missing = "missing:" + PortablePath.of(abs);
            return missing + "+res:" + missing;
        }
        String identity = ClasspathFingerprint.entry(abs);
        return token(abs, attrs, identity) + "+" + resources(abs, identity);
    }

    private static final String RUNS_NAMESPACE = "runs." + ClassAbi.FORMAT + ":";

    /** Whether a compile that finds {@code entry} on its classpath runs code of it ({@link CompilerExtensions}). */
    public static boolean runsInCompiles(Path entry) throws IOException {
        Path abs = entry.toAbsolutePath().normalize();
        String identity = ClasspathFingerprint.entry(abs);
        if (identity.startsWith("missing:")) return false;
        String known = AbiMemo.get(RUNS_NAMESPACE + identity);
        if (known == null) {
            known = Boolean.toString(
                    extract(abs, Files.readAttributes(abs, BasicFileAttributes.class), identity, new Lines()));
            AbiMemo.put(RUNS_NAMESPACE + identity, known);
        }
        return Boolean.parseBoolean(known);
    }

    /**
     * Memo namespace of {@link #resources}: its own shape, apart from the ABI's. 2: Boot's {@code
     * META-INF/build-info.properties} by its stable entries ({@link BuildInfoKeys#stableDigest}).
     */
    private static final String RESOURCES_NAMESPACE = "meta-inf.2:";

    /**
     * The entry's {@code META-INF} resources by name and content: {@code res:<sha256>}, or {@code
     * res:none} when it has none; Boot's build-info file by its stable entries alone, as its commit
     * time and the like move with every commit and no processor reads them. An annotation processor reads them through its {@code Filer} or
     * the class loader, and groovyc reads its extension modules and global AST transforms from
     * them, so a compile that runs either keys them beside the ABI. Memoized on the entry's content.
     */
    public static String resources(Path entry) throws IOException {
        Path abs = entry.toAbsolutePath().normalize();
        String identity = ClasspathFingerprint.entry(abs);
        return resources(abs, identity);
    }

    private static String resources(Path abs, String identity) throws IOException {
        if (identity.startsWith("missing:")) return "res:" + identity;
        String hit = AbiMemo.get(RESOURCES_NAMESPACE + identity);
        if (hit != null) return hit;
        Map<String, String> found = new TreeMap<>();
        if (Files.isDirectory(abs)) {
            Path metaInf = abs.resolve("META-INF");
            PathUtil.forEachRegularFile(metaInf, (f, a) -> {
                String rel = PathUtil.slashedUnder(abs, f);
                if (rel.equals(BuildInfoKeys.BOOT_ENTRY)) {
                    found.put(rel, "stable:" + BuildInfoKeys.stableDigest(Files.readAllBytes(f)));
                } else if (!rel.endsWith(".class")
                        && !BuildStamps.isStampFile(f.getFileName().toString())) {
                    found.put(rel, FileHashMemo.contentHash(f.toAbsolutePath().normalize(), a));
                }
            });
        } else {
            // From the central directory: the META-INF entries alone are read, never the classes.
            try (JarClassReader jar = JarClassReader.open(abs)) {
                jar.forEachEntryUnder("META-INF/", (name, bytes) -> {
                    if (name.endsWith("/") || name.endsWith(".class")) return;
                    // Its commit time moves with every commit; no compile reads it.
                    found.put(
                            name,
                            name.equals(BuildInfoKeys.BOOT_ENTRY)
                                    ? "stable:" + BuildInfoKeys.stableDigest(bytes)
                                    : Hashing.sha256Hex(bytes));
                });
            } catch (ZipException notAZip) {
                // Not an archive: nothing beside its classes.
            }
        }
        Lines digest = new Lines();
        found.forEach((name, sha) -> digest.accept(name + ":" + sha));
        String token = found.isEmpty() ? "res:none" : "res:" + digest.hex();
        AbiMemo.put(RESOURCES_NAMESPACE + identity, token);
        return token;
    }

    public static long extracts() {
        return EXTRACTS.get();
    }

    public static void resetStats() {
        EXTRACTS.set(0);
    }

    /** The API lines as a running SHA-256: {@code accept} feeds one line, {@link #hex} closes it. */
    private static final class Lines {
        private final MessageDigest md = Hashing.newSha256();
        private boolean first = true;

        void accept(String line) {
            if (!first) md.update((byte) '\n');
            first = false;
            md.update(line.getBytes(StandardCharsets.UTF_8));
        }

        String hex() {
            return Hashing.hex(md.digest());
        }
    }

    /** Feeds {@code out} what the token digests, and answers whether a compile runs code of the entry. */
    private static boolean extract(Path abs, BasicFileAttributes attrs, String identity, Lines out) throws IOException {
        CopiedCode copied = new CopiedCode();
        forEachClass(abs, attrs, (name, bytes) -> {
            out.accept(name);
            List<String> api = ClassAbi.apiLines(bytes);
            for (String line : api) out.accept(line);
            copied.accept(name, bytes, api, out::accept);
        });
        return copied.finish(abs, identity, out::accept);
    }

    /**
     * Every class of an entry in name order, by its entry-relative name: a tree's {@code .class}
     * files, a jar's through {@link JarClassReader}, which holds a window of names at a time rather
     * than the jar's whole directory (a bundle jar of four hundred thousand classes costs the same
     * few megabytes as a small one), or a lone file that is not an archive as itself.
     */
    static void forEachClass(Path abs, BasicFileAttributes attrs, JarClassReader.ClassSink sink) throws IOException {
        if (attrs.isDirectory()) {
            List<Path> classes = new ArrayList<>();
            // Guard G45: the walk already read each entry's attributes, so ask for them once rather
            // than re-resolving the path to ask again.
            TreeContent.forEach(abs, (rel, f, a) -> {
                if (rel.endsWith(".class")) classes.add(f);
            });
            classes.sort(Comparator.comparing(p -> PathUtil.slashedUnder(abs, p)));
            for (Path f : classes) sink.accept(PathUtil.slashedUnder(abs, f), Files.readAllBytes(f));
            return;
        }
        try (JarClassReader classes = JarClassReader.open(abs)) {
            classes.forEachClass(sink);
        } catch (ZipException notAZip) {
            sink.accept(abs.getFileName().toString(), Files.readAllBytes(abs));
        }
    }
}
