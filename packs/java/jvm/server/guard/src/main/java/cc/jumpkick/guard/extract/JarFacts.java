// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsFormat;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;

/**
 * A facts index for a jar — the "before" side of an API comparison — extracted once and kept
 * beside the guard output keyed by the jar's content hash and the {@link FactsExtractor#identity()
 * extractor} that read it, so a published release is read once
 * until {@code jk clean}, not once per build.
 */
public final class JarFacts {

    /** A jar's digest while it stays as it is: every lane of a run compares with the same release. */
    private static final StampedMemo<Path, FileStamp, String> DIGESTS = StampedMemo.bounded(64);

    private JarFacts() {}

    /** The SHA-256 of {@code jar}, read once for as long as its stat says it is the same file. */
    static String digest(Path jar) throws IOException {
        FileStamp stamp = FileStamp.of(jar);
        if (stamp == null) throw new NoSuchFileException(jar.toString());
        try {
            return DIGESTS.get(jar, stamp, () -> {
                try {
                    return Hashing.sha256Hex(jar);
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            });
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    /** How many jars' digests are held, for the tests. */
    static int digestsHeld() {
        return DIGESTS.size();
    }

    public static FactsIndex of(Path jar, Path cacheDir) throws IOException {
        String sha = digest(jar);
        Path cached = cacheDir.resolve(sha + "-" + FactsExtractor.identity().substring(0, 16) + ".idx");
        if (Files.isRegularFile(cached)) return FactsFormat.read(cached);
        Map<String, ClassFacts> classes = new LinkedHashMap<>();
        try (ZipFile zip = new ZipFile(jar.toFile())) {
            Enumeration<? extends ZipEntry> entries = zip.entries();
            while (entries.hasMoreElements()) {
                ZipEntry e = entries.nextElement();
                String name = e.getName();
                if (e.isDirectory()
                        || !name.endsWith(".class")
                        || name.startsWith("META-INF/")
                        || name.equals("module-info.class")) {
                    continue;
                }
                try (InputStream in = zip.getInputStream(e)) {
                    ClassFacts facts = FactsExtractor.extract(in.readAllBytes());
                    classes.put(facts.name(), facts);
                }
            }
        }
        FactsIndex index = new FactsIndex(classes, Map.of(), sha);
        AtomicWrites.replace(cached, FactsFormat.toBytes(index));
        return index;
    }
}
