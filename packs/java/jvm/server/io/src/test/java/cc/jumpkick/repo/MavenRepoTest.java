// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.transport.RepoTransports;
import com.sun.net.httpserver.HttpServer;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.util.Arrays;
import java.util.Objects;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class MavenRepoTest {

    // Fetches mirror into the Maven local repo; point that at a throwaway dir (see
    // M2Dirs) so these tests never write into the developer's real ~/.m2.
    @BeforeAll
    static void isolateM2(@TempDir Path m2) {
        System.setProperty("jk.m2.local", m2.toString());
    }

    private HttpServer server;
    private URI base;

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
    }

    @AfterEach
    void stop() {
        server.stop(0);
        SessionContext.reset();
        System.clearProperty("jk.env.JK_M2_INTEGRATION");
    }

    private static void goOffline() {
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
    }

    @Test
    void fetches_pom_into_cas(@TempDir Path tempDir) throws Exception {
        byte[] pom = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                </project>
                """.getBytes(StandardCharsets.UTF_8);

        serveArtifact("/com/example/widget/1.0/widget-1.0.pom", pom);

        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        MavenRepo.Fetched fetched = repo.fetchPom(Coordinate.of("com.example", "widget", "1.0"));

        assertThat(fetched.url().toString()).endsWith("/widget-1.0.pom");
        assertThat(fetched.sha256()).isEqualTo(Hashing.sha256Hex(pom));
        assertThat(Files.readAllBytes(fetched.cachePath())).isEqualTo(pom);
    }

    @Test
    void fetches_jar_into_cas(@TempDir Path tempDir) throws Exception {
        byte[] jar = "fake-jar-bytes".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.jar", jar);

        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        MavenRepo.Fetched fetched = repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"));

        assertThat(fetched.size()).isEqualTo(jar.length);
        assertThat(fetched.sha256()).isEqualTo(Hashing.sha256Hex(jar));
    }

    @Test
    void a_stale_store_copy_of_a_republished_artifact_is_replaced_with_or_without_the_pin(@TempDir Path tempDir)
            throws Exception {
        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        String relPath = MavenLayout.artifactPath(coord);
        byte[] oldBytes = "old-widget-bytes".getBytes(StandardCharsets.UTF_8);
        Path stale = Files.write(tempDir.resolve("stale.jar"), oldBytes);
        RepoArtifactStore store = RepoArtifactStore.forRepository(tempDir, "test", base);
        store.materialize(relPath, stale, Hashing.sha256Hex(oldBytes));
        // The repository republished the coordinate.
        byte[] newBytes = "new-widget-bytes".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/" + relPath, newBytes);
        String newSha = Hashing.sha256Hex(newBytes);
        // m2 off so only the store mirror is in play.
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir), RepoCredential.ANONYMOUS, false);

        // Without a pin, a fresh lock: the repository's own checksum disowns the stale copy.
        assertThat(repo.fetchArtifact(coord).sha256()).isEqualTo(newSha);
        assertThat(repo.checksumNotes()).singleElement().asString().contains("downloaded it again");

        // With a pin, a build after the lock moved: the digest alone evicts the stale copy.
        store.materialize(relPath, stale, Hashing.sha256Hex(oldBytes));
        assertThat(repo.fetchArtifact(coord, newSha, () -> false).sha256()).isEqualTo(newSha);
        assertThat(Files.readAllBytes(store.locate(relPath).orElseThrow())).isEqualTo(newBytes);
    }

    @Test
    void a_store_copy_whose_bytes_differ_from_its_memo_is_replaced_with_or_without_the_pin(@TempDir Path tempDir)
            throws Exception {
        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        String relPath = MavenLayout.artifactPath(coord);
        byte[] published = "widget-bytes".getBytes(StandardCharsets.UTF_8);
        String sha = Hashing.sha256Hex(published);
        serve("/" + relPath, 200, published);
        serve("/" + relPath + ".sha256", 200, (sha + "\n").getBytes(StandardCharsets.UTF_8));
        RepoArtifactStore store = RepoArtifactStore.forRepository(tempDir, "test", base);
        Cas cas = new Cas(tempDir);
        MavenRepo repo = new MavenRepo("test", base, new Http(), cas, RepoCredential.ANONYMOUS, false);

        // Without a pin: the memo names the digest the repository publishes, the file is torn.
        tear(tempDir, store, relPath, published, sha);
        assertServedIntact(cas, repo.fetchArtifact(coord), published);

        // With a pin: the memo's digest is the pin, the file is torn.
        tear(tempDir, store, relPath, published, sha);
        assertServedIntact(cas, repo.fetchArtifact(coord, sha, () -> false), published);
    }

    /** Store {@code bytes} at {@code relPath}, then truncate the stored file under its intact memo. */
    private static void tear(Path scratch, RepoArtifactStore store, String relPath, byte[] bytes, String sha)
            throws IOException {
        Path intact = Files.write(scratch.resolve("intact.jar"), bytes);
        store.materialize(relPath, intact, sha);
        Files.write(store.locate(relPath).orElseThrow(), new byte[0]);
    }

    /** The served digest names the served bytes, so a CAS put under it never holds the torn file. */
    private static void assertServedIntact(Cas cas, MavenRepo.Fetched served, byte[] bytes) throws IOException {
        assertThat(served.sha256()).isEqualTo(Hashing.sha256Hex(bytes));
        assertThat(Files.readAllBytes(served.cachePath())).isEqualTo(bytes);
        cas.putFile(served.cachePath(), served.sha256());
        assertThat(cas.read(served.sha256())).isEqualTo(bytes);
    }

    @Test
    void translates_404_to_typed_exception(@TempDir Path tempDir) {
        // No handler registered → 404 from the SimpleHttpServer fallback.
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThatThrownBy(() -> repo.fetchArtifact(Coordinate.of("com.example", "missing", "9.9.9")))
                .isInstanceOf(MavenRepo.ArtifactNotFoundException.class);
    }

    @Test
    void layout_paths_match_maven_convention() {
        Coordinate widget = Coordinate.of("com.fasterxml.jackson.core", "jackson-databind", "2.18.2");
        assertThat(MavenLayout.pomPath(widget))
                .isEqualTo("com/fasterxml/jackson/core/jackson-databind/2.18.2/jackson-databind-2.18.2.pom");
        assertThat(MavenLayout.artifactPath(widget))
                .isEqualTo("com/fasterxml/jackson/core/jackson-databind/2.18.2/jackson-databind-2.18.2.jar");
        assertThat(MavenLayout.metadataPath(widget))
                .isEqualTo("com/fasterxml/jackson/core/jackson-databind/maven-metadata.xml");
        // Classified secondary artifacts share the main GAV POM (never guice-5.1.0-classes.pom).
        Coordinate guiceClasses = new Coordinate("com.google.inject", "guice", "5.1.0", "classes", "jar");
        assertThat(MavenLayout.pomPath(guiceClasses)).isEqualTo("com/google/inject/guice/5.1.0/guice-5.1.0.pom");
        assertThat(MavenLayout.artifactPath(guiceClasses))
                .isEqualTo("com/google/inject/guice/5.1.0/guice-5.1.0-classes.jar");
    }

    @Test
    void online_fetch_mirrors_into_named_repo_store(@TempDir Path tempDir) throws Exception {
        byte[] pom = "<project/>".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.pom", pom);
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));

        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        repo.fetchPom(coord);

        // metadata is deliberately not mirrored
        assertThat(RepoArtifactStore.forRepository(tempDir, "test", base).versions("com.example", "widget"))
                .containsExactly("1.0");
    }

    @Test
    void m2integration_false_keeps_jars_in_the_named_store(@TempDir Path tempDir, @TempDir Path m2) throws Exception {
        System.setProperty("jk.m2.local", m2.toString());
        byte[] jar = "fake-jar-bytes".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.jar", jar);
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir), RepoCredential.ANONYMOUS, false);

        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        repo.fetchArtifact(coord);

        assertThat(RepoArtifactStore.forRepository(tempDir, "test", base).locate(MavenLayout.artifactPath(coord)))
                .isPresent();
        assertThat(m2.resolve(MavenLayout.artifactPath(coord))).doesNotExist();
    }

    /** The default: a repository Maven shares is read from the local repository, and jk's own downloads stay in its store. */
    @Test
    void by_default_a_shared_repository_downloads_into_the_store_and_writes_nothing_into_m2(
            @TempDir Path tempDir, @TempDir Path m2, @TempDir Path settingsDir) throws Exception {
        System.setProperty("jk.m2.local", m2.toString());
        declareShared(settingsDir);
        byte[] jar = "fake-jar-bytes".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.jar", jar);
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir), RepoCredential.ANONYMOUS, true);

        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        MavenRepo.Fetched fetched = repo.fetchArtifact(coord);

        String rel = MavenLayout.artifactPath(coord);
        Path tree = Objects.requireNonNull(
                RepoArtifactStore.forRepository(tempDir, "test", base).root());
        assertThat(fetched.cachePath()).isEqualTo(tree.resolve(rel));
        assertThat(Files.readAllBytes(tree.resolve(rel))).isEqualTo(jar);
        try (var written = Files.walk(m2)) {
            assertThat(written.filter(Files::isRegularFile))
                    .as("no jar, sidecar or _remote.repositories in the local repository")
                    .isEmpty();
        }
    }

    @Test
    void a_shared_repository_downloads_into_m2_and_keeps_only_its_memo_in_the_store(
            @TempDir Path tempDir, @TempDir Path m2, @TempDir Path settingsDir) throws Exception {
        System.setProperty("jk.m2.local", m2.toString());
        System.setProperty("jk.env.JK_M2_INTEGRATION", "share");
        declareShared(settingsDir);
        byte[] jar = "fake-jar-bytes".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.jar", jar);
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir), RepoCredential.ANONYMOUS, true);

        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        MavenRepo.Fetched fetched = repo.fetchArtifact(coord);

        String rel = MavenLayout.artifactPath(coord);
        Path m2Jar = m2.resolve(rel);
        assertThat(fetched.cachePath()).isEqualTo(m2Jar);
        assertThat(Files.readAllBytes(m2Jar)).isEqualTo(jar);
        Path tree = Objects.requireNonNull(
                RepoArtifactStore.forRepository(tempDir, "test", base).root());
        assertThat(tree.resolve(rel)).as("no second copy in the store").doesNotExist();
        assertThat(ArtifactMemo.read(ArtifactMemo.jkPath(tree, rel)))
                .get()
                .satisfies(memo -> assertThat(memo.provesFetchedBy(m2Jar)).isTrue());
        assertThat(m2Jar.resolveSibling("widget-1.0.jk"))
                .as("the local repository holds no jk file")
                .doesNotExist();
        assertThat(m2Jar.resolveSibling("widget-1.0.jar.sha1"))
                .as("Maven's checksum sidecar beside a download jk shares")
                .exists();
        assertThat(m2Jar.resolveSibling("_remote.repositories")).exists();
    }

    @Test
    void a_repository_settings_do_not_declare_keeps_its_jars_in_the_store_even_with_m2_integration_on(
            @TempDir Path tempDir, @TempDir Path m2) throws Exception {
        System.setProperty("jk.m2.local", m2.toString());
        byte[] jar = "fake-jar-bytes".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.jar", jar);
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir), RepoCredential.ANONYMOUS, true);

        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        repo.fetchArtifact(coord);

        assertThat(RepoArtifactStore.forRepository(tempDir, "test", base).locate(MavenLayout.artifactPath(coord)))
                .isPresent();
        assertThat(m2.resolve(MavenLayout.artifactPath(coord))).doesNotExist();
    }

    /** The user's settings.xml declares the stub in an active profile, so Maven shares it as it does Central. */
    private void declareShared(Path settingsDir) throws Exception {
        Path xml = settingsDir.resolve("settings.xml");
        Files.writeString(xml, """
                <settings>
                  <profiles><profile><id>p</id><repositories>
                    <repository><id>stub</id><url>%s</url></repository>
                  </repositories></profile></profiles>
                  <activeProfiles><activeProfile>p</activeProfile></activeProfiles>
                </settings>
                """.formatted(base));
        System.setProperty(MavenSettings.SETTINGS_PROPERTY, xml.toString());
    }

    @Test
    void offline_fetch_is_served_from_the_named_repo_store(@TempDir Path tempDir) throws Exception {
        byte[] pom = "<project/>".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.pom", pom);
        Cas cas = new Cas(tempDir);
        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");

        // Warm the cache + named-repo store online.
        new MavenRepo("test", base, new Http(), cas).fetchPom(coord);

        // Now offline: stop the server so any network attempt would fail loudly.
        server.stop(0);
        goOffline();
        MavenRepo offline = new MavenRepo("test", base, new Http(), cas);
        MavenRepo.Fetched fetched = offline.fetchPom(coord);

        assertThat(fetched.sha256()).isEqualTo(Hashing.sha256Hex(pom));
        assertThat(Files.readAllBytes(fetched.cachePath())).isEqualTo(pom);
    }

    @Test
    void online_warm_fetch_uses_local_store_without_network(@TempDir Path tempDir) throws Exception {
        // second online fetch of the same GAV should not re-HTTP.
        byte[] pom = "<project><modelVersion>4.0.0</modelVersion></project>".getBytes(StandardCharsets.UTF_8);
        serveArtifact("/com/example/widget/1.0/widget-1.0.pom", pom);
        // Checksum sidecars (optional) — miss is OK for TOFU
        Cas cas = new Cas(tempDir);
        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        MavenRepo repo = new MavenRepo("test", base, new Http(), cas);
        MavenRepo.Fetched first = repo.fetchPom(coord);
        assertThat(first.sha256()).isEqualTo(Hashing.sha256Hex(pom));

        server.stop(0); // any further network would fail
        MavenRepo warm = new MavenRepo("test", base, new Http(), cas);
        MavenRepo.Fetched second = warm.fetchPom(coord);
        assertThat(second.sha256()).isEqualTo(first.sha256());
        assertThat(Files.readAllBytes(second.cachePath())).isEqualTo(pom);
    }

    @Test
    void offline_fetch_of_unindexed_coord_is_not_found(@TempDir Path tempDir) {
        goOffline();
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThatThrownBy(() -> repo.fetchPom(Coordinate.of("com.example", "absent", "1.0")))
                .isInstanceOf(MavenRepo.ArtifactNotFoundException.class);
    }

    @Test
    void offline_available_versions_come_from_the_named_repo_store(@TempDir Path tempDir) throws Exception {
        Cas cas = new Cas(tempDir);
        RepoArtifactStore store = RepoArtifactStore.forRepository(tempDir, "test", base);
        store.materialize(
                MavenLayout.artifactPath(Coordinate.of("com.example", "widget", "1.0")),
                cas.put("jar-1".getBytes(StandardCharsets.UTF_8)),
                "sha-1");
        store.materialize(
                MavenLayout.artifactPath(Coordinate.of("com.example", "widget", "2.0")),
                cas.put("jar-2".getBytes(StandardCharsets.UTF_8)),
                "sha-2");
        goOffline();

        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThat(repo.availableVersions(Coordinate.of("com.example", "widget", "0")))
                .containsExactlyInAnyOrder("1.0", "2.0");
    }

    @Test
    void file_repo_enumerates_versions_via_transport_not_the_http_cache(@TempDir Path tempDir) throws Exception {
        // Regression: a non-HTTP (file://) repo may be paired with an Http client,
        // but version enumeration must go through the transport. The HTTP metadata
        // cache speaks java.net.http directly and throws "invalid URI scheme file"
        // on a file:// URI, so it must not be engaged for such repos.
        Path repoDir = tempDir.resolve("repo");
        Path metaFile = repoDir.resolve(MavenLayout.metadataPath(Coordinate.of("com.example", "widget", "0")));
        Files.createDirectories(metaFile.getParent());
        Files.writeString(metaFile, """
                <metadata><groupId>com.example</groupId><artifactId>widget</artifactId>
                <versioning><versions><version>1.0</version><version>2.0</version></versions></versioning>
                </metadata>
                """);

        MavenRepo repo = new MavenRepo("local", repoDir.toUri(), new Http(), new Cas(tempDir.resolve("cas")));
        assertThat(repo.availableVersions(Coordinate.of("com.example", "widget", "0")))
                .containsExactlyInAnyOrder("1.0", "2.0");
    }

    @Test
    void mismatching_sha256_sidecar_fails_closed(@TempDir Path tempDir) {
        byte[] jar = "tampered-bytes".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        serve(
                "/com/example/widget/1.0/widget-1.0.jar.sha256",
                200,
                "0000000000000000000000000000000000000000000000000000000000000000".getBytes(StandardCharsets.UTF_8));
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThatThrownBy(() -> repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0")))
                .isInstanceOf(MavenRepo.ChecksumMismatchException.class)
                .hasMessageContaining("checksum mismatch")
                .hasMessageContaining("sha256");
    }

    @Test
    void matching_sha256_sidecar_allows_fetch_and_counts_it_verified(@TempDir Path tempDir) throws Exception {
        byte[] jar = "good-bytes".getBytes(StandardCharsets.UTF_8);
        String hex = Hashing.sha256Hex(jar);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        serve(
                "/com/example/widget/1.0/widget-1.0.jar.sha256",
                200,
                (hex + "  widget-1.0.jar\n").getBytes(StandardCharsets.UTF_8));
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        MavenRepo.Fetched f = repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"));
        assertThat(f.sha256()).isEqualTo(hex);
        assertThat(repo.verifiedUpstream()).isEqualTo(1);
        assertThat(repo.unverifiedAllowed()).isZero();
    }

    @Test
    void an_md5_only_sidecar_verifies_as_the_last_resort_and_leaves_a_note(@TempDir Path tempDir) throws Exception {
        byte[] pom = "<project/>".getBytes(StandardCharsets.UTF_8);
        serve("/org/example/bom/1.0/bom-1.0.pom", 200, pom);
        serve(
                "/org/example/bom/1.0/bom-1.0.pom.md5",
                200,
                Hashing.hashHex("MD5", pom).getBytes(StandardCharsets.UTF_8));
        MavenRepo repo = new MavenRepo("central", base, new Http(), new Cas(tempDir));
        MavenRepo.Fetched f = repo.fetchPom(Coordinate.of("org.example", "bom", "1.0"));
        assertThat(f.sha256()).isEqualTo(Hashing.sha256Hex(pom));
        assertThat(repo.unverifiedAllowed()).isZero();
        assertThat(repo.checksumNotes())
                .singleElement()
                .asString()
                .contains("org.example:bom:1.0 from central")
                .contains("verified by .md5 only");
    }

    @Test
    void a_mismatching_md5_sidecar_fails_closed(@TempDir Path tempDir) {
        byte[] jar = "tampered-bytes".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        serve(
                "/com/example/widget/1.0/widget-1.0.jar.md5",
                200,
                "00000000000000000000000000000000".getBytes(StandardCharsets.UTF_8));
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThatThrownBy(() -> repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0")))
                .isInstanceOf(MavenRepo.ChecksumMismatchException.class)
                .hasMessageContaining("expected md5");
        assertThat(repo.checksumNotes()).isEmpty();
    }

    @Test
    void a_sha1_sidecar_outranks_an_md5_one(@TempDir Path tempDir) throws Exception {
        byte[] jar = "good-bytes".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        serve(
                "/com/example/widget/1.0/widget-1.0.jar.sha1",
                200,
                Hashing.hashHex("SHA-1", jar).getBytes(StandardCharsets.UTF_8));
        serve(
                "/com/example/widget/1.0/widget-1.0.jar.md5",
                200,
                "00000000000000000000000000000000".getBytes(StandardCharsets.UTF_8));
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"));
        assertThat(repo.verifiedUpstream()).isEqualTo(1);
        assertThat(repo.checksumNotes())
                .as("the stronger sidecar spoke; md5 was never asked")
                .isEmpty();
    }

    @Test
    void a_missing_sidecar_refuses_the_fetch_and_names_the_opt_in(@TempDir Path tempDir) {
        byte[] jar = "no-sidecar".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        MavenRepo repo = new MavenRepo("mirror", base, new Http(), new Cas(tempDir));
        assertThatThrownBy(() -> repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0")))
                .isInstanceOf(MavenRepo.MissingChecksumException.class)
                .hasMessageContaining("no checksum for com.example:widget:1.0 from mirror")
                .hasMessageContaining("no .sha256, .sha1 or .md5")
                .hasMessageContaining("allow-unverified = true on repository `mirror` to lock it anyway");
        repo.unverifiedWithheldIn("/ws/jk.toml");
        assertThatThrownBy(() -> repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0")))
                .hasMessageContaining("allow-unverified = true on repository `mirror` in /ws/jk.toml to lock it");
        assertThat(repo.unverifiedAllowed()).isZero();
        assertThat(Objects.requireNonNull(
                        RepoArtifactStore.forRepository(tempDir, "mirror", base).root()))
                .as("refused bytes are not left in the store")
                .satisfiesAnyOf(
                        dir -> assertThat(dir).doesNotExist(),
                        dir -> assertThat(Files.list(dir).filter(Files::isRegularFile))
                                .isEmpty());
    }

    @Test
    void allow_unverified_pins_a_sidecarless_artifact_and_counts_it(@TempDir Path tempDir) throws Exception {
        byte[] jar = "no-sidecar".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        MavenRepo repo = allowingUnverified("legacy", tempDir);
        MavenRepo.Fetched f = repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"));
        assertThat(f.sha256()).isEqualTo(Hashing.sha256Hex(jar));
        assertThat(repo.unverifiedAllowed()).isEqualTo(1);
        assertThat(repo.verifiedUpstream()).isZero();
    }

    @Test
    void a_lock_pin_vouches_for_a_sidecarless_artifact_after_the_lock(@TempDir Path tempDir) throws Exception {
        byte[] jar = "pinned-bytes".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        MavenRepo repo = new MavenRepo("mirror", base, new Http(), new Cas(tempDir));
        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");

        MavenRepo.Fetched f = repo.fetchArtifact(coord, Hashing.sha256Hex(jar), () -> false);
        assertThat(f.sha256()).isEqualTo(Hashing.sha256Hex(jar));
        assertThat(repo.unverifiedAllowed()).isZero();

        SessionContext.installConfig(JkConfig.empty().withForce(true));
        assertThatThrownBy(() -> repo.fetchArtifact(coord, "0".repeat(64), () -> false))
                .isInstanceOf(MavenRepo.ChecksumMismatchException.class)
                .hasMessageContaining("jk-lock.toml pins sha256");
    }

    @Test
    void bytes_a_lock_pin_rejects_are_discarded_before_they_reach_the_store(@TempDir Path tempDir) throws Exception {
        // The repository vouches for the bytes (a matching .sha1 sidecar) but the lock pins
        // something else: the pin decides, and the rejected bytes must not be materialised.
        byte[] jar = "republished-bytes".getBytes(StandardCharsets.UTF_8);
        Coordinate coord = Coordinate.of("com.example", "widget", "1.0");
        String relPath = MavenLayout.artifactPath(coord);
        serveArtifact("/" + relPath, jar);
        MavenRepo repo = new MavenRepo("mirror", base, new Http(), new Cas(tempDir), RepoCredential.ANONYMOUS, false);

        assertThatThrownBy(() -> repo.fetchArtifact(coord, "0".repeat(64), () -> false))
                .isInstanceOf(MavenRepo.ChecksumMismatchException.class)
                .hasMessageContaining("jk-lock.toml pins sha256");

        assertThat(RepoArtifactStore.forRepository(tempDir, "mirror", base).locate(relPath))
                .as("rejected bytes are never placed in repos/<name>/")
                .isEmpty();
        Path shard = Objects.requireNonNull(
                RepoArtifactStore.forRepository(tempDir, "mirror", base).root());
        if (Files.isDirectory(shard)) {
            try (var files = Files.walk(shard)) {
                assertThat(files.filter(Files::isRegularFile))
                        .as("no download temp survives the refusal")
                        .isEmpty();
            }
        }
        assertThat(repo.verifiedUpstream()).isZero();
    }

    @Test
    void a_file_repository_needs_no_sidecar(@TempDir Path tempDir) throws Exception {
        Path repoDir = tempDir.resolve("repo");
        Path jar = repoDir.resolve(MavenLayout.artifactPath(Coordinate.of("com.example", "widget", "1.0")));
        Files.createDirectories(jar.getParent());
        Files.write(jar, "local-bytes".getBytes(StandardCharsets.UTF_8));
        MavenRepo repo = new MavenRepo("local", repoDir.toUri(), new Http(), new Cas(tempDir.resolve("cas")));
        MavenRepo.Fetched f = repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"));
        assertThat(f.sha256()).isEqualTo(Hashing.sha256Hex(jar));
        assertThat(repo.unverifiedAllowed()).isZero();
        assertThat(repo.isPlaintext()).isFalse();
    }

    @Test
    void a_plaintext_repository_reports_itself_and_prints_no_warning(@TempDir Path tempDir) throws Exception {
        byte[] jar = "bytes".getBytes(StandardCharsets.UTF_8);
        serve("/com/example/widget/1.0/widget-1.0.jar", 200, jar);
        serve(
                "/com/example/widget/1.0/widget-1.0.jar.sha256",
                200,
                Hashing.sha256Hex(jar).getBytes(StandardCharsets.UTF_8));
        // The stub is on loopback, which needs no opt-in and reports nothing; opting in reports it.
        Http http = new Http();
        MavenRepo quiet = new MavenRepo("mirror", base, http, new Cas(tempDir));
        MavenRepo repo = MavenRepo.overTransport(
                "mirror",
                base,
                RepoTransports.forUrl(base, http),
                new Cas(tempDir),
                RepoCredential.ANONYMOUS,
                http,
                false,
                false,
                true);
        var err = new ByteArrayOutputStream();
        var original = System.err;
        System.setErr(new PrintStream(err, true, StandardCharsets.UTF_8));
        try {
            repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"));
        } finally {
            System.setErr(original);
        }
        assertThat(quiet.isPlaintext()).isFalse();
        assertThat(repo.isPlaintext()).isTrue();
        assertThat(err.toString(StandardCharsets.UTF_8))
                .as("the manifest already refused or allowed http://; the fetch says nothing")
                .isEmpty();
    }

    private MavenRepo allowingUnverified(String name, Path cas) {
        Http http = new Http();
        return MavenRepo.overTransport(
                name,
                base,
                RepoTransports.forUrl(base, http),
                new Cas(cas),
                RepoCredential.ANONYMOUS,
                http,
                false,
                true,
                false);
    }

    /** An artifact and the {@code .sha1} every repository publishes beside it. */
    /**
     * A loopback port names whatever process holds it now, so a loopback repository's version
     * list is revalidated on every ask instead of served from the daily cache: a stub that grows
     * its catalog between two locks in one process is read as it stands.
     */
    @Test
    void a_loopback_repositorys_version_list_is_asked_again_instead_of_trusted_for_a_day(@TempDir Path tempDir)
            throws Exception {
        String[] versions = {"1.0"};
        server.createContext("/com/example/widget/maven-metadata.xml", exchange -> {
            byte[] body =
                    ("<metadata><groupId>com.example</groupId><artifactId>widget</artifactId><versioning><versions>"
                                    + String.join(
                                            "",
                                            Arrays.stream(versions)
                                                    .map(v -> "<version>" + v + "</version>")
                                                    .toList())
                                    + "</versions></versioning></metadata>")
                            .getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, body.length);
            exchange.getResponseBody().write(body);
            exchange.close();
        });
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        Coordinate widget = Coordinate.of("com.example", "widget", "1.0");

        assertThat(repo.availableVersions(widget)).containsExactly("1.0");
        versions[0] = "2.0";
        assertThat(repo.availableVersions(widget)).containsExactly("2.0");
    }

    private void serveArtifact(String path, byte[] body) {
        serve(path, 200, body);
        serve(path + ".sha1", 200, Hashing.hashHex("SHA-1", body).getBytes(StandardCharsets.UTF_8));
    }

    private void serve(String path, int status, byte[] body) {
        server.createContext(path, exchange -> {
            exchange.sendResponseHeaders(status, body.length);
            exchange.getResponseBody().write(body);
            exchange.close();
        });
    }

    /** A checksum that is refused is not one that is not there: another one published still vouches. */
    @Test
    void a_refused_sha256_is_passed_for_a_published_sha1(@TempDir Path tempDir) throws Exception {
        byte[] jar = "good-bytes".getBytes(StandardCharsets.UTF_8);
        String path = "/com/example/widget/1.0/widget-1.0.jar";
        serveArtifact(path, jar);
        server.createContext(path + ".sha256", exchange -> {
            exchange.sendResponseHeaders(403, -1);
            exchange.close();
        });
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThat(repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"))
                        .sha256())
                .isEqualTo(Hashing.sha256Hex(jar));
        assertThat(repo.verifiedUpstream()).isEqualTo(1);
    }

    /** With no other one published the refusal is the failure, not "publishes no checksum". */
    @Test
    void a_refused_sha256_with_no_other_checksum_is_said_with_its_status(@TempDir Path tempDir) {
        String path = "/com/example/widget/1.0/widget-1.0.jar";
        serve(path, 200, "bytes".getBytes(StandardCharsets.UTF_8));
        server.createContext(path + ".sha256", exchange -> {
            exchange.sendResponseHeaders(403, -1);
            exchange.close();
        });
        MavenRepo repo = new MavenRepo("test", base, new Http(), new Cas(tempDir));
        assertThatThrownBy(() -> repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0")))
                .isNotInstanceOf(MavenRepo.MissingChecksumException.class)
                .hasMessageContaining("403");
    }

    /**
     * A checksum missed before its file arrived may be there now: before the file is refused for
     * having none, what was remembered of its checksums is dropped and they are asked for once more.
     */
    @Test
    void remembered_misses_do_not_refuse_a_file_whose_checksum_has_arrived(@TempDir Path tempDir) throws Exception {
        byte[] jar = "late-checksum".getBytes(StandardCharsets.UTF_8);
        AtomicBoolean remembered = new AtomicBoolean(true);
        RepoTransport transport = new RepoTransport() {
            @Override
            public Optional<byte[]> fetch(URI uri, RepoCredential credential) {
                if (uri.getPath().endsWith(".jar")) return Optional.of(jar);
                if (remembered.get() || !uri.getPath().endsWith(".sha256")) return Optional.empty();
                return Optional.of(Hashing.sha256Hex(jar).getBytes(StandardCharsets.UTF_8));
            }

            @Override
            public void forgetMiss(URI uri, Instant asOf) {
                remembered.set(false);
            }

            @Override
            public int put(URI uri, byte[] body, String contentType, RepoCredential credential) {
                return 405;
            }

            @Override
            public int putFile(URI uri, Path file, String contentType, RepoCredential credential) {
                return 405;
            }
        };
        MavenRepo repo = MavenRepo.overTransport(
                "late",
                URI.create("https://late.example.test/maven2/"),
                transport,
                new Cas(tempDir),
                RepoCredential.ANONYMOUS,
                null,
                false,
                false,
                false);
        assertThat(repo.fetchArtifact(Coordinate.of("com.example", "widget", "1.0"))
                        .sha256())
                .isEqualTo(Hashing.sha256Hex(jar));
    }
}
