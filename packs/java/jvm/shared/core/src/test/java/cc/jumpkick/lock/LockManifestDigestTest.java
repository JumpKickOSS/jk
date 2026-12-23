// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Settled;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LockManifestDigestTest {

    @Test
    void hashParts_is_order_independent_by_sorting_keys() {
        Map<String, byte[]> a = new LinkedHashMap<>();
        a.put("b.toml", "x".getBytes());
        a.put("a.toml", "y".getBytes());
        Map<String, byte[]> b = new LinkedHashMap<>();
        b.put("a.toml", "y".getBytes());
        b.put("b.toml", "x".getBytes());
        assertThat(LockManifestDigest.hashParts(a)).isEqualTo(LockManifestDigest.hashParts(b));
    }

    @Test
    void hashParts_changes_when_content_changes() {
        Map<String, byte[]> a = Map.of("jk.toml", "name = \"a\"\n".getBytes());
        Map<String, byte[]> b = Map.of("jk.toml", "name = \"b\"\n".getBytes());
        assertThat(LockManifestDigest.hashParts(a)).isNotEqualTo(LockManifestDigest.hashParts(b));
    }

    @Test
    void compute_stable_for_standalone_project(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        String d1 = LockManifestDigest.compute(dir);
        String d2 = LockManifestDigest.compute(dir);
        assertThat(d1).isEqualTo(d2).hasSize(64);
    }

    @Test
    void crlf_manifest_hashes_like_lf(@TempDir Path dir) throws Exception {
        // autocrlf checkouts must not read as permanently stale.
        String lf = """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """;
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, lf);
        String lfDigest = LockManifestDigest.compute(dir);
        Files.writeString(toml, lf.replace("\n", "\r\n"));
        assertThat(LockManifestDigest.compute(dir)).isEqualTo(lfDigest);
    }

    @Test
    void path_dep_manifest_feeds_the_digest(@TempDir Path dir) throws Exception {
        // a path-source dep's jk.toml feeds the lock, so editing it flips the digest.
        Path app = dir.resolve("app");
        Path lib = dir.resolve("lib");
        Files.createDirectories(app);
        Files.createDirectories(lib);
        Files.writeString(app.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                lib = { path = "../lib" }
                """);
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        String before = LockManifestDigest.compute(app);
        Files.writeString(lib.resolve("jk.toml"), """
                name = "lib"
                version = "2.0.0"

                [java]
                group = "com.example"
                """);
        assertThat(LockManifestDigest.compute(app)).isNotEqualTo(before);
    }

    @Test
    void unreadable_manifest_fails_loud(@TempDir Path dir) throws Exception {
        // never silently produce an unstamped (permanently stale) digest — an I/O
        // failure reading a contributing manifest must surface, not vanish into a missing stamp.
        org.junit.jupiter.api.Assumptions.assumeTrue(
                dir.getFileSystem().supportedFileAttributeViews().contains("posix"));
        org.junit.jupiter.api.Assumptions.assumeTrue(!"root".equals(System.getProperty("user.name")));
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        var none = PosixFilePermissions.fromString("---------");
        Files.setPosixFilePermissions(toml, none);
        try {
            org.assertj.core.api.Assertions.assertThatThrownBy(() -> LockManifestDigest.compute(dir))
                    .isInstanceOf(IOException.class);
            org.assertj.core.api.Assertions.assertThatThrownBy(
                            () -> LockfileWriter.write(Lockfile.empty("test"), dir.resolve("jk-lock.toml")))
                    .isInstanceOf(IOException.class);
        } finally {
            Files.setPosixFilePermissions(toml, PosixFilePermissions.fromString("rw-r--r--"));
        }
    }

    @Test
    void manifest_edited_mid_lock_reads_stale(@TempDir Path dir) throws Exception {
        //  TOCTOU: the stamp reflects the bytes that fed resolution, not the live files.
        Files.writeString(dir.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        String capturedAtParse = LockManifestDigest.compute(dir);

        // Manifest edited while the (slow) resolution is still running…
        Files.writeString(dir.resolve("jk.toml"), """
                name = "app"
                version = "9.9.9"

                [java]
                group = "com.example"
                """);

        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile, capturedAtParse);
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
    }

    @Test
    void compute_changes_when_manifest_edited(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        String before = LockManifestDigest.compute(dir);
        Files.writeString(toml, """
                name = "app"
                version = "1.0.1"

                [java]
                group = "com.example"
                """);
        assertThat(LockManifestDigest.compute(dir)).isNotEqualTo(before);
    }

    @Test
    void a_member_added_under_a_module_glob_moves_the_digest(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["libs/*"]
                """);
        Files.createDirectories(dir.resolve("libs/one"));
        Files.writeString(
                dir.resolve("libs/one/jk.toml"),
                "name = \"one\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n");
        // Judged as settled, so the memo answers from its stamps rather than re-reading fresh writes.
        Settled.aheadForTests(Duration.ofMinutes(1));
        try {
            String before = LockManifestDigest.compute(dir);
            long reads = LockManifestDigest.manifestReads();
            assertThat(LockManifestDigest.compute(dir)).isEqualTo(before);
            assertThat(LockManifestDigest.manifestReads()).as("a memo hit").isEqualTo(reads);

            Files.createDirectories(dir.resolve("libs/two"));
            Files.writeString(
                    dir.resolve("libs/two/jk.toml"),
                    "name = \"two\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n");
            assertThat(LockManifestDigest.compute(dir)).isNotEqualTo(before);
        } finally {
            Settled.aheadForTests(null);
        }
    }

    /**
     * A member the loader refuses is still a manifest of the lock. The digest used to fall back to
     * the root's bytes alone and memoize that, re-validating only the root: a lock written then kept
     * reading fresh after the member was fixed and after every later edit to its dependencies, until
     * the root manifest itself changed.
     */
    @Test
    void a_member_the_loader_refuses_still_feeds_the_digest_and_its_fix_is_seen(@TempDir Path dir) throws Exception {
        String root = """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["a"]

                [test.suites.network]
                tags = ["network"]
                """;
        Files.writeString(dir.resolve("jk.toml"), root);
        Path member = dir.resolve("a/jk.toml");
        Files.createDirectories(member.getParent());
        // A member may not set a root suite's tags: WorkspaceLoader refuses the whole member list.
        Files.writeString(member, "name = \"a\"\n\n[test.suites.network]\ntags = [\"slow\"]\n");
        String rootOnly = LockManifestDigest.hashParts(Map.of("jk.toml", root.getBytes()));
        Settled.aheadForTests(Duration.ofMinutes(1));
        try {
            String refused = LockManifestDigest.compute(dir);
            assertThat(refused).as("the refused member's bytes feed the digest").isNotEqualTo(rootOnly);

            Files.writeString(member, "name = \"a\"\n");
            String fixed = LockManifestDigest.compute(dir);
            Path lockFile = dir.resolve("jk-lock.toml");
            LockfileWriter.write(Lockfile.empty("test"), lockFile, fixed);
            assertThat(fixed)
                    .as("the member's fix is seen")
                    .isNotEqualTo(refused)
                    .isEqualTo(LockManifestDigest.hashParts(
                            Map.of("jk.toml", root.getBytes(), "a/jk.toml", "name = \"a\"\n".getBytes())));

            Files.writeString(member, "name = \"a\"\n\n[java.dependencies]\nslf4j = \"org.slf4j:slf4j-api:2.0.17\"\n");
            assertThat(LockFreshness.isStale(dir, lockFile))
                    .as("a dependency edit in the member stales the lock")
                    .isTrue();
        } finally {
            Settled.aheadForTests(null);
            LockManifestDigest.clearCache();
        }
    }
}
