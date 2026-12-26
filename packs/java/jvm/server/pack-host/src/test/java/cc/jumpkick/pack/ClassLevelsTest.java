// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.repo.RepoArtifactStore;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The Java line a class path's jars need, read from their own classes: a multi-release jar's
 * versioned classes and a module descriptor do not count; a jar not on this machine is read through
 * jkd's fetch/get; each jar is read once per digest.
 */
class ClassLevelsTest {

    /** A jar of {@code entries}: name to class-file major version (0: not a class file). */
    private static Path jar(Path dir, String name, Map<String, Integer> entries) throws Exception {
        Path p = dir.resolve(name);
        try (ZipOutputStream z = new ZipOutputStream(Files.newOutputStream(p))) {
            for (var e : entries.entrySet()) {
                z.putNextEntry(new ZipEntry(e.getKey()));
                int major = e.getValue();
                if (major > 0) {
                    z.write(new byte[] {
                        (byte) 0xca, (byte) 0xfe, (byte) 0xba, (byte) 0xbe, 0, 0, (byte) (major >> 8), (byte) major
                    });
                } else {
                    z.write("not a class".getBytes());
                }
                z.closeEntry();
            }
        }
        return p;
    }

    private static final String SOURCE = "central+https://repo.example/";

    private static Resolutions.Pkg pkg(String file, String url, String digest) {
        return new Resolutions.Pkg("maven:g:" + file, "1", SOURCE, file, url, null, digest, 0, null);
    }

    @Test
    void aJarsLineIsItsNewestOwnClass(@TempDir Path dir) throws Exception {
        assertThat(ClassLevels.feature(jar(dir, "lucene.jar", Map.of("org/a/A.class", 65, "org/a/B.class", 65))))
                .isEqualTo(21);
        assertThat(ClassLevels.feature(jar(
                        dir,
                        "mr.jar",
                        Map.of(
                                "org/b/B.class", 52,
                                "META-INF/versions/25/org/b/B.class", 69,
                                "module-info.class", 53))))
                .as("a multi-release jar for 8: its versioned classes and module descriptor do not count")
                .isEqualTo(8);
        assertThat(ClassLevels.feature(jar(dir, "res.jar", Map.of("a.properties", 0, "x.class", 0))))
                .as("no class file: no line")
                .isZero();
    }

    @Test
    void aClassPathNeedsItsNewestJarsLineReadHereOrThroughJkd(@TempDir Path dir) throws Exception {
        Path j17 = jar(dir, "commons.jar", Map.of("c/C.class", 61));
        Path j21 = jar(dir, "lucene-core-9.12.1.jar", Map.of("l/L.class", 65));
        Path j11 = jar(dir, "stored.jar", Map.of("s/S.class", 55));
        Path store = dir.resolve("store");
        RepoArtifactStore repo = RepoArtifactStore.forSource(store, SOURCE, false);
        List<String> fetched = new ArrayList<>();
        Map<String, String> unread = new TreeMap<>();
        JkdFetch.Caller jkd = new JkdFetch.Caller() {
            @Override
            public Map<String, Object> fetch(String url, @Nullable String realm) throws IOException {
                fetched.add(url);
                if (url.endsWith("missing.jar")) return J.obj("notFound", true);
                Path body = dir.resolve("body-" + fetched.size());
                Files.copy(url.endsWith("forged.jar") ? j17 : j21, body);
                return J.obj("path", body.toString());
            }
        };
        String d17 = "sha256:" + Hashing.sha256Hex(j17);
        String d21 = "sha256:" + Hashing.sha256Hex(j21);
        String d11 = Hashing.sha256Hex(j11);
        repo.materialize("g/stored.jar/1/stored.jar", j11, d11);
        assertThat(ClassLevels.of(List.of(pkg("commons.jar", j17.toUri().toString(), d17)), jkd, store, unread))
                .isEqualTo(new ClassLevels.Need(17, "commons.jar"));
        assertThat(ClassLevels.of(
                        List.of(
                                pkg("commons.jar", j17.toUri().toString(), d17),
                                pkg("lucene-core-9.12.1.jar", "https://repo.example/lucene-core-9.12.1.jar", d21),
                                pkg("notes.pom", "https://repo.example/notes.pom", "sha256:" + "bb".repeat(32)),
                                pkg("missing.jar", "https://repo.example/missing.jar", "sha256:" + "cc".repeat(32)),
                                pkg("stored.jar", "https://repo.example/stored.jar", "sha256:" + d11)),
                        jkd,
                        store,
                        unread))
                .as("the jar not on this machine read through jkd; a pom is no jar; a missing one says nothing;"
                        + " one the store's tree of its repository keeps is read there")
                .isEqualTo(new ClassLevels.Need(21, "lucene-core-9.12.1.jar"));
        assertThat(fetched)
                .containsExactly("https://repo.example/lucene-core-9.12.1.jar", "https://repo.example/missing.jar");
        assertThat(dir.resolve("body-1")).as("the fetched body is removed").doesNotExist();
        assertThat(repo.locate("g/lucene-core-9.12.1.jar/1/lucene-core-9.12.1.jar", d21.substring(7)))
                .as("the fetched jar is kept in its repository's tree, for the next host")
                .isPresent();
        assertThat(unread)
                .as("a jar that could not be read is named")
                .containsExactly(Map.entry("missing.jar", "https://repo.example/missing.jar was not found"));
        String forged = "sha256:" + "dd".repeat(32);
        assertThat(ClassLevels.of(
                        List.of(pkg("forged.jar", "https://repo.example/forged.jar", forged)), jkd, store, unread))
                .as("bytes that do not hash to the locked digest say nothing and are not kept")
                .isEqualTo(ClassLevels.Need.NONE);
        assertThat(repo.locate("g/forged.jar/1/forged.jar")).isEmpty();
        int before = fetched.size();
        assertThat(ClassLevels.of(
                        List.of(pkg("lucene-core-9.12.1.jar", "https://repo.example/x.jar", d21)), jkd, store, unread))
                .as("remembered by digest")
                .isEqualTo(new ClassLevels.Need(21, "lucene-core-9.12.1.jar"));
        assertThat(fetched).hasSize(before);
        assertThat(ClassLevels.of(
                        List.of(pkg("lucene-core-9.12.1.jar", j21.toUri().toString(), d21)), null, store, unread))
                .isEqualTo(new ClassLevels.Need(21, "lucene-core-9.12.1.jar"));
        assertThat(ClassLevels.of(List.of(), jkd, store, unread)).isEqualTo(ClassLevels.Need.NONE);
    }
}
