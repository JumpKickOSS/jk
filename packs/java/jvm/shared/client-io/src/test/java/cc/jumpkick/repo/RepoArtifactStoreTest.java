// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatIOException;
import static org.assertj.core.groups.Tuple.tuple;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HeldOpen;
import cc.jumpkick.host.Os;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.nio.file.attribute.FileTime;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.stream.Stream;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class RepoArtifactStoreTest {

    /**
     * A loopback origin is whatever process holds the port right now, so a tree another process
     * filled under it is a predecessor's: emptied the first time this process touches it, then this
     * process's own for the rest of its life.
     */
    @Test
    void a_loopback_tree_another_process_filled_is_emptied_on_this_process_first_touch(@TempDir Path cache)
            throws IOException {
        URI stub = URI.create("http://127.0.0.1:4711/");
        String rel = "com/example/lib/1.0/lib-1.0.jar";
        leftByAnotherProcess(cache, stub, rel);

        RepoArtifactStore store = RepoArtifactStore.forRepository(cache, "stub", stub);
        assertThat(store.contains(rel))
                .as("a stub on a reused port never finds its predecessor's artifact")
                .isFalse();

        Path source = cache.resolve("src.jar");
        Files.writeString(source, "the successor's bytes");
        store.materialize(rel, source, Hashing.sha256Hex(source));
        assertThat(RepoArtifactStore.forRepository(cache, "stub", stub).contains(rel))
                .as("what this process stored, this process finds")
                .isTrue();
    }

    /** A repository name holding a quote and a line break is read back as written, and adds no line of its own. */
    @Test
    void the_origin_marker_reads_back_a_name_with_a_quote_and_a_line_break(@TempDir Path cache) throws IOException {
        URI remote = URI.create("https://repo.example/maven/");
        String name = "corp\"\norigin = \"https://elsewhere.example/";
        RepoArtifactStore store = RepoArtifactStore.forRepository(cache, name, remote);
        Path source = cache.resolve("src.jar");
        Files.writeString(source, "bytes");
        store.materialize("com/example/lib/1.0/lib-1.0.jar", source, Hashing.sha256Hex(source));

        RepoArtifactStore.Origin origin = Objects.requireNonNull(store.origin());

        assertThat(origin.name()).isEqualTo(name);
        assertThat(origin.origin()).isEqualTo(RepoIdentity.canonicalOrigin(remote));
    }

    /** A version directory holding only a staged write is not a version the store has. */
    @Test
    void a_version_holding_only_a_staged_write_is_not_listed(@TempDir Path cache) throws IOException {
        URI remote = URI.create("https://repo.example/maven/");
        RepoArtifactStore store = RepoArtifactStore.forRepository(cache, "remote", remote);
        Path source = cache.resolve("src.jar");
        Files.writeString(source, "bytes");
        store.materialize("com/example/lib/1.0/lib-1.0.jar", source, Hashing.sha256Hex(source));
        Path staged = Objects.requireNonNull(store.root()).resolve("com/example/lib/2.0/.lib-2.0.jar.123.part");
        Files.createDirectories(staged.getParent());
        Files.writeString(staged, "half");

        assertThat(store.versions("com.example", "lib")).containsExactly("1.0");
    }

    @Test
    void a_remote_tree_outlives_the_process_that_filled_it(@TempDir Path cache) throws IOException {
        URI remote = URI.create("https://repo.example/maven/");
        String rel = "com/example/lib/1.0/lib-1.0.jar";
        leftByAnotherProcess(cache, remote, rel);

        assertThat(RepoArtifactStore.forRepository(cache, "remote", remote).contains(rel))
                .isTrue();
    }

    /** The tree a run of another jk process leaves: the origin marker under that process's claim, one stored artifact. */
    private static void leftByAnotherProcess(Path cache, URI origin, String rel) throws IOException {
        Path tree = cache.resolve("repos").resolve(RepoIdentity.storeId(origin));
        Files.createDirectories(tree);
        Files.writeString(
                tree.resolve(RepoArtifactStore.ORIGIN_FILE),
                "origin = \"" + RepoIdentity.canonicalOrigin(origin)
                        + "\"\nname = \"theirs\"\nprocess = \"predecessor\"\n");
        Path artifact = tree.resolve(rel);
        Files.createDirectories(Objects.requireNonNull(artifact.getParent()));
        Files.writeString(artifact, "the predecessor's bytes");
        ArtifactMemo.ofBlob(artifact, "com.example:lib:1.0", Hashing.sha256Hex(artifact))
                .write(ArtifactMemo.jkPath(tree, rel));
    }

    @Test
    void materialize_copies_and_writes_jk_memo(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("cache");
        Path source = dir.resolve("src.jar");
        Files.writeString(source, "artifact-bytes");
        String sha = Hashing.sha256Hex(source);

        RepoArtifactStore store = new RepoArtifactStore(cache, "central");
        String rel = "com/example/lib/1.0.0/lib-1.0.0.jar";
        store.materialize(rel, source, sha);

        Path artifact = cache.resolve("repos/central").resolve(rel);
        Path memo = ArtifactMemo.jkPath(cache.resolve("repos/central"), rel);
        assertThat(artifact).exists();
        assertThat(Files.readString(artifact)).isEqualTo("artifact-bytes");
        assertThat(memo).exists();
        ArtifactMemo parsed = ArtifactMemo.read(memo).orElseThrow();
        assertThat(parsed.sha256()).isEqualTo(sha);
        assertThat(parsed.coordinate()).isEqualTo("com.example:lib:1.0.0");
        assertThat(Files.isSameFile(source, artifact)).isFalse();
        assertThat(store.verify(rel, sha)).isEqualTo(RepoArtifactStore.IndexState.VERIFIED);
    }

    @Test
    void materialize_is_idempotent_when_already_verified(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("cache");
        Path source = dir.resolve("src.jar");
        Files.writeString(source, "v1");
        String sha = Hashing.sha256Hex(source);

        RepoArtifactStore store = new RepoArtifactStore(cache, "central");
        String rel = "g/a/1/a-1.jar";
        store.materialize(rel, source, sha);
        Path artifact = cache.resolve("repos/central").resolve(rel);
        long mtime = Files.getLastModifiedTime(artifact).toMillis();

        store.materialize(rel, artifact, sha);
        assertThat(Files.readString(artifact)).isEqualTo("v1");
        assertThat(Files.getLastModifiedTime(artifact).toMillis()).isEqualTo(mtime);
    }

    @Test
    void a_refetch_of_the_same_bytes_leaves_the_stored_file_and_its_memo_alone(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("cache");
        Path first = dir.resolve("first.jar");
        Files.writeString(first, "v1");
        String sha = Hashing.sha256Hex(first);
        RepoArtifactStore store = new RepoArtifactStore(cache, "central");
        String rel = "g/a/1/a-1.jar";
        store.materialize(rel, first, sha);
        Path artifact = cache.resolve("repos/central").resolve(rel);
        Path memo = ArtifactMemo.jkPath(cache.resolve("repos/central"), rel);
        Files.setLastModifiedTime(artifact, FileTime.fromMillis(1_700_000_000_000L));
        store.writeMemo(rel, artifact, sha);
        Object key = Files.readAttributes(artifact, BasicFileAttributes.class).fileKey();
        byte[] memoBytes = Files.readAllBytes(memo);

        Path again = dir.resolve("again.jar");
        Files.writeString(again, "v1");
        store.materialize(rel, again, sha);

        assertThat(Files.getLastModifiedTime(artifact).toMillis()).isEqualTo(1_700_000_000_000L);
        assertThat(Files.readAttributes(artifact, BasicFileAttributes.class).fileKey())
                .isEqualTo(key);
        assertThat(Files.readAllBytes(memo)).isEqualTo(memoBytes);
    }

    @Test
    void a_refetch_replaces_a_stored_copy_corrupted_under_the_same_stat(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("cache");
        Path source = dir.resolve("src.jar");
        Files.writeString(source, "good");
        String sha = Hashing.sha256Hex(source);
        RepoArtifactStore store = new RepoArtifactStore(cache, "central");
        String rel = "g/a/1/a-1.jar";
        store.materialize(rel, source, sha);
        Path artifact = cache.resolve("repos/central").resolve(rel);
        FileTime mtime = Files.getLastModifiedTime(artifact);
        Files.writeString(artifact, "bad!");
        Files.setLastModifiedTime(artifact, mtime);

        store.materialize(rel, source, sha);

        assertThat(Files.readString(artifact)).isEqualTo("good");
    }

    @Test
    void evict_removes_the_artifact_and_its_memo(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("cache");
        Path source = dir.resolve("src.jar");
        Files.writeString(source, "artifact-bytes");
        String sha = Hashing.sha256Hex(source);

        RepoArtifactStore store = new RepoArtifactStore(cache, "central");
        String rel = "com/example/lib/1.0.0/lib-1.0.0.jar";
        store.materialize(rel, source, sha);
        assertThat(store.contains(rel)).isTrue();

        assertThat(store.evict(rel)).isTrue();
        assertThat(store.contains(rel)).isFalse();
        assertThat(cache.resolve("repos/central").resolve(rel)).doesNotExist();
        assertThat(ArtifactMemo.jkPath(cache.resolve("repos/central"), rel)).doesNotExist();
        assertThat(source).exists();
        assertThat(store.evict(rel)).isFalse();
    }

    /**
     * Two projects both call a repository {@code private} and point it at different origins. Each
     * gets its own store, so a coordinate resolved through one never serves the other's bytes.
     */
    @Test
    void two_repositories_sharing_a_name_but_not_an_origin_get_separate_stores(@TempDir Path dir) throws IOException {
        Path store = dir.resolve("store");
        String rel = "com/acme/lib/1.0/lib-1.0.jar";
        Path fromA = Files.writeString(dir.resolve("a.jar"), "bytes served by origin A");
        Path fromB = Files.writeString(dir.resolve("b.jar"), "bytes served by origin B");
        RepoArtifactStore a = RepoArtifactStore.forRepository(store, "private", URI.create("https://a.example/maven/"));
        RepoArtifactStore b = RepoArtifactStore.forRepository(store, "private", URI.create("https://b.example/maven/"));

        a.materialize(rel, fromA, Hashing.sha256Hex(fromA));
        b.materialize(rel, fromB, Hashing.sha256Hex(fromB));

        assertThat(a.root()).isNotEqualTo(b.root());
        assertThat(a.locate(rel).orElseThrow()).hasContent("bytes served by origin A");
        assertThat(b.locate(rel).orElseThrow()).hasContent("bytes served by origin B");
        assertThat(store.resolve("repos/private"))
                .as("the name is a label, not a directory")
                .doesNotExist();
        RepoArtifactStore.Origin originA = Objects.requireNonNull(a.origin());
        assertThat(originA.name()).isEqualTo("private");
        assertThat(originA.origin()).isEqualTo("https://a.example/maven");
        assertThat(originA.isLegacy()).isFalse();
    }

    @Test
    void one_origin_under_two_names_is_one_store(@TempDir Path dir) throws IOException {
        Path store = dir.resolve("store");
        RepoArtifactStore corp = RepoArtifactStore.forRepository(store, "corp", URI.create("https://nexus.acme/maven"));
        RepoArtifactStore mirror =
                RepoArtifactStore.forRepository(store, "mirror", URI.create("https://NEXUS.acme:443/maven/"));

        assertThat(corp.root()).isEqualTo(mirror.root());
    }

    @Test
    void a_lock_source_resolves_to_the_store_of_its_url(@TempDir Path dir) {
        Path store = dir.resolve("store");

        assertThat(RepoArtifactStore.forSource(store, "central+https://repo.maven.apache.org/maven2/")
                        .root())
                .isEqualTo(store.resolve("repos/central"));
        assertThat(RepoArtifactStore.forSource(store, "private+https://a.example/maven/")
                        .root())
                .isEqualTo(RepoArtifactStore.forRepository(store, "x", URI.create("https://a.example/maven"))
                        .root());
        assertThat(RepoArtifactStore.forSource(store, "jk-local").root()).isEqualTo(store.resolve("repos/jk-local"));
        assertThat(RepoArtifactStore.forSource(store, "git:com.acme:lib:1.0+file:///tmp/x")
                        .root())
                .as("a git or path dependency's repository is keyed by its URL, as the fetch that filled it was")
                .isEqualTo(RepoArtifactStore.forRepository(store, "x", URI.create("file:///tmp/x"))
                        .root());
    }

    @Test
    void a_repository_served_out_of_the_store_is_that_tree_and_not_a_copy(@TempDir Path dir) {
        Path store = dir.resolve("store");
        Path central = store.resolve("repos/central");

        assertThat(RepoArtifactStore.forRepository(store, "central", central.toUri())
                        .root())
                .isEqualTo(central);
    }

    /**
     * A tree keyed by a repository name predates identity keying and nothing can say which origin
     * filled it: it is listed as legacy, excluded from every lookup, and named for removal. The
     * reserved public trees and the first-party shelf are adopted as they are.
     */
    @Test
    void a_name_keyed_tree_is_legacy_while_reserved_and_identity_keyed_trees_are_known(@TempDir Path dir)
            throws IOException {
        Path store = dir.resolve("store");
        Files.createDirectories(store.resolve("repos/central/g/a/1"));
        Files.createDirectories(store.resolve("repos/jk-local/g/a/1"));
        Files.createDirectories(store.resolve("repos/private/g/a/1"));
        Path src = Files.writeString(dir.resolve("src.jar"), "x");
        RepoArtifactStore.forRepository(store, "corp", URI.create("https://nexus.acme/maven"))
                .materialize("g/a/1/a-1.jar", src, Hashing.sha256Hex(src));

        List<RepoArtifactStore.Origin> all = RepoArtifactStore.describeAll(store);

        assertThat(all)
                .extracting(RepoArtifactStore.Origin::id, RepoArtifactStore.Origin::isLegacy)
                .contains(
                        tuple("central", false),
                        tuple("jk-local", false),
                        tuple("private", true),
                        tuple(RepoIdentity.storeId(URI.create("https://nexus.acme/maven")), false));
        assertThat(all.stream()
                        .filter(o -> o.id().equals("central"))
                        .findFirst()
                        .orElseThrow()
                        .origin())
                .isEqualTo("https://repo.maven.apache.org/maven2");
        assertThat(RepoArtifactStore.storeIds(store)).doesNotContain("private").contains("central", "jk-local");
        assertThat(RepoArtifactStore.legacyStores(store)).containsExactly(store.resolve("repos/private"));
    }

    @Test
    void rejects_a_repo_name_that_escapes_the_store(@TempDir Path dir) {
        // A repo name is a raw config/lockfile substring; it must not break out of repos/.
        org.assertj.core.api.Assertions.assertThatThrownBy(() -> new RepoArtifactStore(dir, "../../evil"))
                .isInstanceOf(IllegalArgumentException.class);
        org.assertj.core.api.Assertions.assertThatThrownBy(() -> new RepoArtifactStore(dir, ".."))
                .isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void rejects_a_relative_path_that_escapes_the_store(@TempDir Path dir) throws IOException {
        // A hostile GAV must not write outside repos/<name>/ (arbitrary file write).
        Path source = dir.resolve("src.jar");
        Files.writeString(source, "x");
        String sha = Hashing.sha256Hex(source);
        RepoArtifactStore store = new RepoArtifactStore(dir.resolve("cache"), "central");
        Path escapeTarget = dir.resolve("pwned.jar");

        org.assertj.core.api.Assertions.assertThatThrownBy(
                        () -> store.materialize("../../../../pwned.jar", source, sha))
                .isInstanceOf(IllegalArgumentException.class);
        assertThat(escapeTarget).doesNotExist();
    }

    @Test
    void materialize_uses_a_unique_temp_and_leaves_no_shared_part_file(@TempDir Path dir) throws IOException {
        // The temp must not be a fixed "<name>.part" that concurrent writers of the same
        // artifact would share; and none should linger after a successful publish.
        Path source = dir.resolve("src.jar");
        Files.writeString(source, "artifact-bytes");
        String sha = Hashing.sha256Hex(source);
        RepoArtifactStore store = new RepoArtifactStore(dir.resolve("cache"), "central");
        String rel = "g/a/1/a-1.jar";
        store.materialize(rel, source, sha);

        Path artifactDir = dir.resolve("cache/repos/central/g/a/1");
        try (var s = Files.list(artifactDir)) {
            assertThat(s.map(p -> p.getFileName().toString()))
                    .noneMatch(n -> n.endsWith(".part"))
                    .contains("a-1.jar");
        }
        assertThat(store.verify(rel, sha)).isEqualTo(RepoArtifactStore.IndexState.VERIFIED);
    }

    @Test
    void a_memo_refresh_keeps_the_packager_while_the_bytes_stand_and_drops_it_when_they_change(@TempDir Path dir)
            throws IOException {
        Path store = dir.resolve("store");
        String rel = "cc/jumpkick/jk-foo/1.0/jk-foo-1.0.jar";
        Path built = dir.resolve("jk-foo-1.0.jar");
        Files.writeString(built, "shelved by the engine");
        String engine = "a".repeat(64);
        RepoArtifactStore.writeToLocalStore(store, rel, built, engine);
        RepoArtifactStore shelf = new RepoArtifactStore(store, "jk-local");
        Path shelved = store.resolve("repos/jk-local").resolve(rel);
        Path memo = ArtifactMemo.jkPath(store.resolve("repos/jk-local"), rel);
        assertThat(ArtifactMemo.read(memo).orElseThrow().packagedBy()).isEqualTo(engine);

        // The resolver re-verifies the shelved jar (a Maven-local write-through, a re-hash): same bytes.
        shelf.writeMemo(rel, shelved, Hashing.sha256Hex(shelved));
        assertThat(ArtifactMemo.read(memo).orElseThrow().packagedBy()).isEqualTo(engine);

        // Different bytes under the same path are another artifact; nothing vouches for its packager.
        Files.writeString(shelved, "replaced from a remote");
        shelf.writeMemo(rel, shelved, Hashing.sha256Hex(shelved));
        assertThat(ArtifactMemo.read(memo).orElseThrow().packagedBy()).isNull();
    }

    @Test
    void a_shelf_publish_puts_the_bytes_in_the_cas_and_memoizes_the_staged_copy(@TempDir Path dir) throws IOException {
        Path store = dir.resolve("store");
        String rel = "cc/jumpkick/jk-foo/1.0/jk-foo-1.0.jar";
        Path built = Files.writeString(dir.resolve("jk-foo-1.0.jar"), "worker bytes");
        String expected = Hashing.sha256Hex(built);

        String hex = RepoArtifactStore.writeToLocalStore(store, rel, built, null);

        assertThat(hex).isEqualTo(expected);
        Path shelved = store.resolve("repos/jk-local").resolve(rel);
        ArtifactMemo memo = ArtifactMemo.read(ArtifactMemo.jkPath(store.resolve("repos/jk-local"), rel))
                .orElseThrow();
        assertThat(memo.sha256()).isEqualTo(expected);
        assertThat(memo.size()).isEqualTo(Files.size(shelved));
        assertThat(memo.mtimeMillis())
                .isEqualTo(Files.getLastModifiedTime(shelved).toMillis());
        assertThat(memo.coordinate()).isEqualTo("cc.jumpkick:jk-foo:1.0");
        assertThat(new Cas(store).pathFor(expected))
                .as("the store holds the bytes by sha")
                .hasContent("worker bytes");
    }

    /**
     * Two installs racing on one slot: however their moves and memo writes interleave, the memo
     * beside the published jar describes that jar, never the other install's.
     */
    @Test
    void racing_publishes_of_different_bytes_to_one_slot_leave_the_memo_of_the_jar_beside_it(@TempDir Path dir)
            throws Exception {
        Path store = dir.resolve("store");
        String rel = "cc/jumpkick/jk-foo/1.0/jk-foo-1.0.jar";
        Path shelf = store.resolve("repos/jk-local");
        Path shelved = shelf.resolve(rel);
        Path memoFile = ArtifactMemo.jkPath(shelf, rel);
        Path treeA = Files.writeString(dir.resolve("a.jar"), "a".repeat(4096));
        Path treeB = Files.writeString(dir.resolve("b.jar"), "b".repeat(8192));
        String shaA = Hashing.sha256Hex(treeA);
        String shaB = Hashing.sha256Hex(treeB);

        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            for (int round = 0; round < 40; round++) {
                CountDownLatch go = new CountDownLatch(1);
                Future<String> a = pool.submit(() -> {
                    go.await();
                    return RepoArtifactStore.writeToLocalStore(store, rel, treeA, "a".repeat(64));
                });
                Future<String> b = pool.submit(() -> {
                    go.await();
                    return RepoArtifactStore.writeToLocalStore(store, rel, treeB, "b".repeat(64));
                });
                go.countDown();
                assertThat(a.get(30, TimeUnit.SECONDS)).isEqualTo(shaA);
                assertThat(b.get(30, TimeUnit.SECONDS)).isEqualTo(shaB);

                ArtifactMemo memo = ArtifactMemo.read(memoFile).orElseThrow();
                byte[] bytes = Files.readAllBytes(shelved);
                assertThat(memo.sha256())
                        .as("round %d: the memo names the jar beside it", round)
                        .isEqualTo(Hashing.sha256Hex(bytes));
                assertThat(memo.size()).isEqualTo(bytes.length);
                assertThat(memo.mtimeMillis())
                        .isEqualTo(Files.getLastModifiedTime(shelved).toMillis());
                assertThat(memo.packagedBy()).isEqualTo(memo.sha256().equals(shaA) ? "a".repeat(64) : "b".repeat(64));
            }
        } finally {
            pool.shutdownNow();
        }
        Cas cas = new Cas(store);
        assertThat(cas.pathFor(shaA))
                .as("both installs' bytes stay in the store")
                .exists();
        assertThat(cas.pathFor(shaB)).exists();
        assertThat(new String(Files.readAllBytes(cas.pathFor(shaA)), StandardCharsets.UTF_8))
                .isEqualTo("a".repeat(4096));
        try (var files = Files.list(shelved.getParent())) {
            assertThat(files.map(p -> p.getFileName().toString()))
                    .as("no staging file lingers")
                    .noneMatch(n -> n.endsWith(".part"));
        }
    }

    // ---- a store that may read the Maven local repository -----------------------------------

    private static final URI CENTRAL = URI.create("https://repo.maven.apache.org/maven2/");
    private static final String JAR = "com/example/lib/1.0/lib-1.0.jar";

    @AfterEach
    void forgetTheMode() {
        System.clearProperty("jk.env.JK_M2_INTEGRATION");
    }

    /** Central on a machine left at the default: the local repository is read, and downloads stay in the store. */
    private static RepoArtifactStore readingOver(Path cache, Path m2) {
        System.setProperty("jk.m2.local", m2.toString());
        System.clearProperty("jk.env.JK_M2_INTEGRATION");
        return RepoArtifactStore.forRepository(cache, "central", CENTRAL);
    }

    @Test
    void by_default_a_download_lands_in_the_store_and_the_local_repository_is_not_written(@TempDir Path dir)
            throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = readingOver(cache, m2);
        Path download = Files.writeString(dir.resolve("dl.jar"), "bytes");
        String sha = Hashing.sha256Hex(download);

        store.materialize(JAR, download, sha, true);

        Path own = cache.resolve("repos/central").resolve(JAR);
        assertThat(own).hasContent("bytes");
        assertThat(m2).as("nothing is written into the local repository").doesNotExist();
        assertThat(store.locate(JAR, sha)).contains(own);
        assertThat(store.inM2(JAR)).isFalse();
    }

    @Test
    void by_default_a_file_already_in_the_local_repository_is_used_where_it_is(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = readingOver(cache, m2);
        Path theirs = m2.resolve(JAR);
        Files.createDirectories(theirs.getParent());
        Files.writeString(theirs, "maven-fetched");

        assertThat(store.locate(JAR, Hashing.sha256Hex(theirs))).contains(theirs);

        assertThat(store.inM2(JAR)).isTrue();
        assertThat(cache.resolve("repos/central").resolve(JAR))
                .as("not copied into the store")
                .doesNotExist();
        assertThat(ArtifactMemo.jkPath(cache.resolve("repos/central"), JAR)).exists();
        assertThat(store.evict(JAR)).isTrue();
        assertThat(theirs).as("a file jk only verified is not jk's to remove").exists();
    }

    @Test
    void by_default_other_bytes_in_the_local_repository_do_not_stop_a_download(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = readingOver(cache, m2);
        Path theirs = m2.resolve(JAR);
        Files.createDirectories(theirs.getParent());
        Files.writeString(theirs, "maven-wrote-this");
        Path download = Files.writeString(dir.resolve("dl.jar"), "different-bytes");
        String sha = Hashing.sha256Hex(download);

        store.materialize(JAR, download, sha, true);

        assertThat(theirs).hasContent("maven-wrote-this");
        assertThat(store.locate(JAR, sha))
                .as("the store's own copy answers before the local repository's")
                .contains(cache.resolve("repos/central").resolve(JAR));
    }

    /** A machine that began to share keeps reading what it downloaded into the store before. */
    @Test
    void a_store_copy_answers_on_a_machine_that_shares(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        Path download = Files.writeString(dir.resolve("dl.jar"), "bytes");
        String sha = Hashing.sha256Hex(download);
        readingOver(cache, m2).materialize(JAR, download, sha, true);

        RepoArtifactStore sharing = centralOver(cache, m2);

        assertThat(sharing.locate(JAR, sha))
                .contains(cache.resolve("repos/central").resolve(JAR));
        assertThat(m2.resolve(JAR)).doesNotExist();
    }

    // ---- a store whose downloads go to the Maven local repository ([java.m2] integration = "share") ----

    private static RepoArtifactStore centralOver(Path cache, Path m2) {
        System.setProperty("jk.m2.local", m2.toString());
        System.setProperty("jk.env.JK_M2_INTEGRATION", "share");
        return RepoArtifactStore.forRepository(cache, "central", CENTRAL);
    }

    @Test
    void a_downloaded_artifact_lands_in_the_local_repository_and_its_memo_in_the_store(@TempDir Path dir)
            throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = centralOver(cache, m2);
        Path download = Files.writeString(dir.resolve("dl.jar"), "bytes");
        String sha = Hashing.sha256Hex(download);

        store.materialize(JAR, download, sha, true);

        assertThat(store.inM2(JAR)).isTrue();
        assertThat(m2.resolve(JAR)).hasContent("bytes");
        assertThat(cache.resolve("repos/central").resolve(JAR)).doesNotExist();
        Path memo = ArtifactMemo.jkPath(cache.resolve("repos/central"), JAR);
        assertThat(ArtifactMemo.read(memo)).get().satisfies(m -> {
            assertThat(m.fetched()).isTrue();
            assertThat(m.provesFetchedBy(m2.resolve(JAR))).isTrue();
        });
        assertThat(m2.resolve(JAR).resolveSibling("lib-1.0.jk"))
                .as("the local repository never holds a jk file")
                .doesNotExist();
    }

    @Test
    void a_file_in_the_local_repository_that_jk_did_not_download_is_not_replaced(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = centralOver(cache, m2);
        Path theirs = m2.resolve(JAR);
        Files.createDirectories(theirs.getParent());
        Files.writeString(theirs, "maven-wrote-this");
        Path download = Files.writeString(dir.resolve("dl.jar"), "different-bytes");

        store.materialize(JAR, download, Hashing.sha256Hex(download), true);

        assertThat(theirs).hasContent("maven-wrote-this");
        assertThat(store.verify(JAR, Hashing.sha256Hex(download))).isEqualTo(RepoArtifactStore.IndexState.MISMATCH);
    }

    @Test
    void a_file_jk_downloaded_that_no_longer_verifies_is_replaced(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = centralOver(cache, m2);
        Path first = Files.writeString(dir.resolve("first.jar"), "first");
        store.materialize(JAR, first, Hashing.sha256Hex(first), true);
        Files.writeString(m2.resolve(JAR), "corrupted-since");
        Path again = Files.writeString(dir.resolve("again.jar"), "first");

        store.materialize(JAR, again, Hashing.sha256Hex(again), true);

        assertThat(m2.resolve(JAR)).hasContent("first");
    }

    @Test
    void evicting_removes_the_artifact_only_when_jk_downloaded_it(@TempDir Path dir) throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = centralOver(cache, m2);
        Path mine = Files.writeString(dir.resolve("mine.jar"), "mine");
        store.materialize(JAR, mine, Hashing.sha256Hex(mine), true);
        String other = "com/example/other/2.0/other-2.0.jar";
        Path theirs = m2.resolve(other);
        Files.createDirectories(theirs.getParent());
        Files.writeString(theirs, "theirs");
        store.locate(other, Hashing.sha256Hex(theirs)); // verified, not downloaded

        assertThat(store.evict(JAR)).isTrue();
        assertThat(store.evict(other)).isTrue();

        assertThat(m2.resolve(JAR)).as("jk's own download goes").doesNotExist();
        assertThat(theirs).as("the file jk only verified stays").exists();
    }

    @Test
    void looking_at_an_unmemoed_file_in_the_local_repository_does_not_vouch_for_it(@TempDir Path dir)
            throws IOException {
        Path cache = dir.resolve("store");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = centralOver(cache, m2);
        Path theirs = m2.resolve(JAR);
        Files.createDirectories(theirs.getParent());
        Files.writeString(theirs, "unknown");

        assertThat(store.locate(JAR)).contains(theirs);
        assertThat(ArtifactMemo.jkPath(cache.resolve("repos/central"), JAR)).doesNotExist();
        assertThat(store.contains(JAR)).isFalse();
    }

    // ---- a stored jar another process keeps open (Windows refuses to rename onto it) ----------

    @Test
    void a_stored_jar_held_open_is_replaced_by_other_bytes_once_the_installed_release_frees_it(@TempDir Path dir)
            throws IOException {
        assumeTrue(Os.isWindows(), "only Windows refuses to rename onto an open file");
        RepoArtifactStore store = RepoArtifactStore.forStoreId(dir.resolve("store"), "snapshots");
        Path first = jar(dir.resolve("first.jar"), "one");
        store.materialize(JAR, first, Hashing.sha256Hex(first), true);
        Path stored = store.locate(JAR).orElseThrow();
        Path again = jar(dir.resolve("again.jar"), "two");
        String sha = Hashing.sha256Hex(again);
        ZipFile compiler = new ZipFile(stored.toFile());
        AtomicInteger releases = new AtomicInteger();
        HeldOpen.Release previous = HeldOpen.install(() -> {
            releases.incrementAndGet();
            close(compiler);
            return new HeldOpen.Holder("a compiler", "stop it");
        });
        try {
            store.materialize(JAR, again, sha, true);
        } finally {
            HeldOpen.install(previous);
            compiler.close();
        }

        assertThat(releases).hasValue(1);
        assertThat(entry(stored)).isEqualTo("two");
        assertThat(store.verify(JAR, sha)).isEqualTo(RepoArtifactStore.IndexState.VERIFIED);
    }

    @Test
    void a_stored_jar_that_stays_open_fails_naming_it_and_its_holder(@TempDir Path dir) throws IOException {
        assumeTrue(Os.isWindows(), "only Windows refuses to rename onto an open file");
        RepoArtifactStore store = RepoArtifactStore.forStoreId(dir.resolve("store"), "snapshots");
        Path first = jar(dir.resolve("first.jar"), "one");
        store.materialize(JAR, first, Hashing.sha256Hex(first), true);
        Path stored = store.locate(JAR).orElseThrow();
        Path again = jar(dir.resolve("again.jar"), "two");
        HeldOpen.Release previous = HeldOpen.install(() -> new HeldOpen.Holder("a compiler", "stop it"));
        try (ZipFile compiler = new ZipFile(stored.toFile())) {
            assertThatIOException()
                    .isThrownBy(() -> store.materialize(JAR, again, Hashing.sha256Hex(again), true))
                    .isInstanceOf(HeldOpen.Held.class)
                    .withMessage("could not replace " + stored + ": it is open in a compiler; stop it");
            assertThat(compiler.getEntry("a/B.class"))
                    .as("the old jar is still whole")
                    .isNotNull();
        } finally {
            HeldOpen.install(previous);
        }
        assertThat(entry(stored)).isEqualTo("one");
        try (Stream<Path> left = Files.list(stored.getParent())) {
            assertThat(left.map(f -> f.getFileName().toString())).noneMatch(n -> n.endsWith(".part"));
        }
    }

    @Test
    void a_shelved_jar_held_open_is_replaced_once_the_installed_release_frees_it(@TempDir Path dir) throws IOException {
        assumeTrue(Os.isWindows(), "only Windows refuses to rename onto an open file");
        Path store = dir.resolve("store");
        String rel = "com/acme/lib/0.1.0-SNAPSHOT/lib-0.1.0-SNAPSHOT.jar";
        RepoArtifactStore.writeToLocalStore(store, rel, jar(dir.resolve("first.jar"), "one"), null);
        Path shelved =
                store.resolve("repos").resolve(RepoArtifactResolver.JK_LOCAL).resolve(rel);
        ZipFile compiler = new ZipFile(shelved.toFile());
        AtomicInteger releases = new AtomicInteger();
        HeldOpen.Release previous = HeldOpen.install(() -> {
            releases.incrementAndGet();
            close(compiler);
            return new HeldOpen.Holder("a compiler", "stop it");
        });
        String hex;
        try {
            hex = RepoArtifactStore.writeToLocalStore(store, rel, jar(dir.resolve("again.jar"), "two"), null);
        } finally {
            HeldOpen.install(previous);
            compiler.close();
        }

        assertThat(releases).hasValue(1);
        assertThat(entry(shelved)).isEqualTo("two");
        assertThat(Hashing.sha256Hex(shelved)).isEqualTo(hex);
    }

    @Test
    void a_shared_download_held_open_in_the_local_repository_is_replaced_once_the_installed_release_frees_it(
            @TempDir Path dir) throws IOException {
        assumeTrue(Os.isWindows(), "only Windows refuses to rename onto an open file");
        Path m2 = dir.resolve("m2");
        RepoArtifactStore store = centralOver(dir.resolve("store"), m2);
        Path first = jar(dir.resolve("first.jar"), "one");
        store.materialize(JAR, first, Hashing.sha256Hex(first), true);
        Path stored = m2.resolve(JAR);
        Path again = jar(dir.resolve("again.jar"), "two");
        String sha = Hashing.sha256Hex(again);
        ZipFile compiler = new ZipFile(stored.toFile());
        AtomicInteger releases = new AtomicInteger();
        HeldOpen.Release previous = HeldOpen.install(() -> {
            releases.incrementAndGet();
            close(compiler);
            return new HeldOpen.Holder("a compiler", "stop it");
        });
        try {
            store.materialize(JAR, again, sha, true);
        } finally {
            HeldOpen.install(previous);
            compiler.close();
        }

        assertThat(releases).hasValue(1);
        assertThat(entry(stored)).isEqualTo("two");
        assertThat(store.verify(JAR, sha)).isEqualTo(RepoArtifactStore.IndexState.VERIFIED);
    }

    private static Path jar(Path file, String body) throws IOException {
        try (ZipOutputStream zip = new ZipOutputStream(Files.newOutputStream(file))) {
            zip.putNextEntry(new ZipEntry("a/B.class"));
            zip.write(body.getBytes(StandardCharsets.UTF_8));
        }
        return file;
    }

    private static String entry(Path jar) throws IOException {
        try (ZipFile zip = new ZipFile(jar.toFile())) {
            return new String(zip.getInputStream(zip.getEntry("a/B.class")).readAllBytes(), StandardCharsets.UTF_8);
        }
    }

    private static void close(ZipFile zip) {
        try {
            zip.close();
        } catch (IOException e) {
            throw new IllegalStateException(e);
        }
    }
}
