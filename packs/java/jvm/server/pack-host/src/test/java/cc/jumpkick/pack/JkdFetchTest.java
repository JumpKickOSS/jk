// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.forge.ForgeKind;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.HttpStatusException;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.repo.RepoTransport;
import cc.jumpkick.testing.DeadEndpoint;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PipedInputStream;
import java.io.PipedOutputStream;
import java.io.PrintStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JkdFetchTest {

    private static final URI LIST =
            URI.create("https://repo.maven.apache.org/maven2/org/junit/jupiter/junit-jupiter-api/maven-metadata.xml");

    /** A jkd that answers each fetch/get with {@code body} written to a file, or refuses (HTTP 429). */
    private static final class FakeJkd implements JkdFetch.Caller {
        final List<String> asked = new ArrayList<>();
        /** URLs answered not found. */
        final List<String> missing = new ArrayList<>();

        final Path dir;
        String body = "<metadata>fresh</metadata>";
        boolean refuse;
        /** Refuse only Maven Central's own host (its rate limit), not its mirror. */
        boolean refuseCentralOnly;

        FakeJkd(Path dir) {
            this.dir = dir;
        }

        @Override
        public Map<String, Object> fetch(String url, String realm) throws IOException {
            asked.add(url);
            if (refuse && (!refuseCentralOnly || url.contains("repo.maven.apache.org"))) {
                throw new HttpStatusException(429, url + ": HTTP 429");
            }
            if (missing.contains(url)) return J.obj("notFound", true);
            Path f = Files.createTempFile(dir, "fetch", ".body");
            Files.writeString(f, body);
            return J.obj("path", f.toString());
        }
    }

    private static String text(Optional<byte[]> b) {
        return new String(b.orElseThrow(), StandardCharsets.UTF_8);
    }

    @Test
    void aVersionListIsKeptForADayAndAStaleOneAnswersARefusal(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        List<String> stale = new ArrayList<>();
        JkdFetch fetch = new JkdFetch(
                jkd,
                "central",
                RepoTransport.class.cast(null),
                metadata,
                noMirror(tmp),
                (realm, why, kept) -> stale.add(realm + ": " + why.getMessage() + " at " + kept));

        // The first ask goes to jkd and is kept under jk's key; the second is answered from disk.
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>fresh</metadata>");
        Path body = metadata.resolve(Hashing.sha256Hex(LIST.toString()));
        assertThat(body).hasContent("<metadata>fresh</metadata>");
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>fresh</metadata>");
        assertThat(jkd.asked).hasSize(1);

        // A day later the list is asked again; a refusal (Central's rate limit) answers the stale copy.
        Files.setLastModifiedTime(body, FileTime.from(Instant.now().minus(Duration.ofHours(25))));
        assertThat(stale).isEmpty();
        jkd.refuse = true;
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>fresh</metadata>");
        assertThat(jkd.asked).hasSize(2);
        assertThat(stale).singleElement().asString().startsWith("central: ").contains("HTTP 429");

        // Without a copy the refusal is the answer.
        Files.delete(body);
        assertThatThrownBy(() -> fetch.fetch(LIST, new RepoCredential.Anonymous()))
                .hasMessageContaining("HTTP 429");

        // A jar is never cached here, and a loopback repository's list never is.
        jkd.refuse = false;
        URI jar = URI.create("https://repo.maven.apache.org/maven2/g/a/1/a-1.jar");
        fetch.fetch(jar, new RepoCredential.Anonymous());
        fetch.fetch(jar, new RepoCredential.Anonymous());
        // jkd answers; the endpoint is never dialed (if it were, it drops the connection at once).
        try (DeadEndpoint dead = DeadEndpoint.open()) {
            URI loop = dead.uri("/maven/g/a/maven-metadata.xml");
            fetch.fetch(loop, new RepoCredential.Anonymous());
            fetch.fetch(loop, new RepoCredential.Anonymous());
        }
        assertThat(jkd.asked).hasSize(7);
    }

    @Test
    void aMissIsNotAskedAgainEvenByAnotherHostProcess(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        URI pom = URI.create("https://oss.sonatype.org/content/repositories/snapshots/g/a/1/a-1.pom");
        URI snapshot =
                URI.create("https://oss.sonatype.org/content/repositories/snapshots/g/a/1-SNAPSHOT/a-1-SNAPSHOT.pom");
        jkd.missing.add(pom.toString());
        jkd.missing.add(snapshot.toString());
        JkdFetch fetch = new JkdFetch(jkd, "snapshots", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        RepoCredential anon = new RepoCredential.Anonymous();

        assertThat(fetch.fetch(pom, anon)).isEmpty();
        assertThat(fetch.fetch(pom, anon)).isEmpty();
        // Another pack host process over the same store: still known, no request.
        JkdFetch next = new JkdFetch(jkd, "snapshots", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        assertThat(next.fetch(pom, anon)).isEmpty();
        assertThat(jkd.asked).containsExactly(pom.toString());

        // A snapshot's file can appear at any time: asked each time.
        next.fetch(snapshot, anon);
        next.fetch(snapshot, anon);
        assertThat(jkd.asked).hasSize(3);

        // A forced session asks past the miss; a day later it is asked again, and once found it is
        // forgotten.
        Session s = SessionContext.current();
        Session forced = s.withConfig(s.config().withForce(true));
        assertThat(SessionContext.where(forced, () -> next.fetch(pom, anon))).isEmpty();
        assertThat(jkd.asked).hasSize(4);
        Path miss = metadata.resolve("misses").resolve(Hashing.sha256Hex(pom.toString()));
        Files.setLastModifiedTime(miss, FileTime.from(Instant.now().minus(Duration.ofHours(25))));
        jkd.missing.clear();
        jkd.body = "<project/>";
        assertThat(text(next.fetch(pom, anon))).isEqualTo("<project/>");
        assertThat(miss).doesNotExist();
        assertThat(jkd.asked).hasSize(5);

        // A version list the repository lacks: not asked again for an hour, by any host process.
        URI list = URI.create("https://oss.sonatype.org/content/repositories/snapshots/g/a/maven-metadata.xml");
        jkd.missing.add(list.toString());
        assertThat(next.fetch(list, anon)).isEmpty();
        assertThat(fetch.fetch(list, anon)).isEmpty();
        assertThat(jkd.asked).hasSize(6);
        Path listMiss = metadata.resolve(Hashing.sha256Hex(list.toString()) + ".miss");
        Files.setLastModifiedTime(listMiss, FileTime.from(Instant.now().minus(Duration.ofMinutes(61))));
        assertThat(fetch.fetch(list, anon)).isEmpty();
        assertThat(jkd.asked).hasSize(7);
    }

    @Test
    void aChecksumBesideAFileTheRepositoryHasNotGotIsNotAsked(@TempDir Path tmp) throws Exception {
        // The checksum reads start beside the body's and are cancelled once the body is not found,
        // so their own misses are seldom kept: the body's miss answers for them.
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        String base = "https://oss.sonatype.org/content/repositories/snapshots/g/a/1/a-1";
        URI jar = URI.create(base + ".jar");
        jkd.missing.add(jar.toString());
        jkd.missing.add(base + ".pom.sha1");
        JkdFetch fetch = new JkdFetch(jkd, "snapshots", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        RepoCredential anon = new RepoCredential.Anonymous();

        // A checksum whose body's answer is not known yet is asked.
        assertThat(fetch.fetch(URI.create(base + ".pom.sha1"), anon)).isEmpty();
        assertThat(fetch.fetch(jar, anon)).isEmpty();
        assertThat(jkd.asked).hasSize(2);
        for (String sidecar : List.of(".sha1", ".sha256", ".sha512", ".md5", ".asc")) {
            assertThat(fetch.fetch(URI.create(base + ".jar" + sidecar), anon)).isEmpty();
        }
        assertThat(jkd.asked).as("no checksum of the missing jar is asked").hasSize(2);
        assertThat(JkdFetch.sidecarBody(URI.create(base + ".jar.sha256"))).contains(jar);
        assertThat(JkdFetch.sidecarBody(jar)).isEmpty();

        // A forced session asks past it.
        Session s = SessionContext.current();
        Session forced = s.withConfig(s.config().withForce(true));
        SessionContext.where(forced, () -> fetch.fetch(URI.create(base + ".jar.sha1"), anon));
        assertThat(jkd.asked).hasSize(3);
    }

    /** A miss from before an instant goes with its checksums' own, by whichever process kept it; a later one stays. */
    @Test
    void aMissFromBeforeAnInstantIsForgottenWithItsChecksums(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        URI jar = URI.create("https://repo.example.org/g/a/1/a-1.jar");
        URI sha256 = URI.create(jar + ".sha256");
        jkd.missing.addAll(List.of(jar.toString(), sha256.toString()));
        RepoCredential anon = new RepoCredential.Anonymous();
        JkdFetch before = new JkdFetch(jkd, "r", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        assertThat(before.fetch(sha256, anon)).isEmpty();
        assertThat(before.fetch(jar, anon)).isEmpty();
        Instant asked = Instant.now();

        JkdFetch fetch = new JkdFetch(jkd, "r", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        fetch.forgetMiss(jar, asked.minus(Duration.ofHours(1)));
        assertThat(fetch.fetch(jar, anon)).isEmpty();
        assertThat(jkd.asked).as("a miss since then stands").hasSize(2);

        fetch.forgetMiss(jar, asked.plus(Duration.ofSeconds(1)));
        assertThat(fetch.fetch(sha256, anon)).isEmpty();
        assertThat(fetch.fetch(jar, anon)).isEmpty();
        assertThat(jkd.asked).containsExactly(sha256.toString(), jar.toString(), sha256.toString(), jar.toString());
    }

    /** Two members forget one file: what the first has asked since is not asked again for the second. */
    @Test
    void aChecksumAskedSinceAnInstantStaysWhenItsFilesOlderMissIsForgotten(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        URI jar = URI.create("https://repo.example.org/g/a/1/a-1.jar");
        URI sha256 = URI.create(jar + ".sha256");
        jkd.missing.addAll(List.of(jar.toString(), sha256.toString()));
        RepoCredential anon = new RepoCredential.Anonymous();
        JkdFetch fetch = new JkdFetch(jkd, "r", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        assertThat(fetch.fetch(sha256, anon)).isEmpty();
        assertThat(fetch.fetch(jar, anon)).isEmpty();
        Instant now = Instant.now();
        Files.setLastModifiedTime(
                metadata.resolve("misses").resolve(Hashing.sha256Hex(jar.toString())),
                FileTime.from(now.minus(Duration.ofHours(1))));

        fetch.forgetMiss(jar, now.minus(Duration.ofMinutes(30)));
        assertThat(fetch.fetch(sha256, anon)).isEmpty();
        assertThat(fetch.fetch(jar, anon)).isEmpty();
        assertThat(jkd.asked).containsExactly(sha256.toString(), jar.toString(), jar.toString());
    }

    private static CentralMirror noMirror(Path tmp) {
        return CentralMirror.isolated(tmp.resolve("mirror-off"), false);
    }

    @Test
    void anOfflineSessionAsksJkdNothingAndAnswersFromTheCache(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        JkdFetch fetch = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        Session s = SessionContext.current();
        Session offline = s.withConfig(s.config().withOffline(true));
        URI jar = URI.create("https://repo.maven.apache.org/maven2/g/a/1/a-1.jar");

        // Nothing held: jk's offline refusal, and jkd is never asked.
        assertThatThrownBy(() -> SessionContext.where(offline, () -> fetch.fetch(LIST, new RepoCredential.Anonymous())))
                .isInstanceOf(OfflineException.class);
        assertThatThrownBy(() -> SessionContext.where(offline, () -> fetch.fetch(jar, new RepoCredential.Anonymous())))
                .isInstanceOf(OfflineException.class);
        assertThat(jkd.asked).isEmpty();

        // A version list held, even a stale one, answers offline, as jk's metadata cache does.
        Path body = metadata.resolve(Hashing.sha256Hex(LIST.toString()));
        Files.createDirectories(body.getParent());
        Files.writeString(body, "<metadata>held</metadata>");
        Files.setLastModifiedTime(body, FileTime.from(Instant.now().minus(Duration.ofDays(30))));
        assertThat(text(SessionContext.where(offline, () -> fetch.fetch(LIST, new RepoCredential.Anonymous()))))
                .isEqualTo("<metadata>held</metadata>");
        assertThat(jkd.asked).isEmpty();
    }

    @Test
    void centralsRateLimitSendsTheRequestToItsMirrorAndKeepsLaterOnesThere(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        CentralMirror mirror = CentralMirror.isolated(tmp.resolve("mirror"), true);
        JkdFetch fetch = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), tmp.resolve("metadata"), mirror);
        jkd.refuse = true;
        jkd.refuseCentralOnly = true;

        // Central's 429 opens the window and the very request is answered by the mirror.
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>fresh</metadata>");
        assertThat(mirror.active()).isTrue();
        assertThat(jkd.asked)
                .containsExactly(
                        LIST.toString(),
                        CentralMirror.MIRROR_BASE + "/org/junit/jupiter/junit-jupiter-api/maven-metadata.xml");

        // While it is open, Central is not asked again.
        URI pom = URI.create("https://repo.maven.apache.org/maven2/g/a/1/a-1.pom");
        fetch.fetch(pom, new RepoCredential.Anonymous());
        assertThat(jkd.asked.getLast()).isEqualTo(CentralMirror.MIRROR_BASE + "/g/a/1/a-1.pom");
        assertThat(jkd.asked).hasSize(3);

        // Another repository's refusal is its own answer.
        URI other = URI.create("https://repo.example/maven/g/a/1/a-1.pom");
        jkd.refuseCentralOnly = false;
        assertThatThrownBy(() -> fetch.fetch(other, new RepoCredential.Anonymous()))
                .hasMessageContaining("HTTP 429");
    }

    /**
     * While Central refuses this network its version lists are the mirror's, even one Central
     * answered within the day: a list kept from before the refusal can name a release the mirror
     * does not serve yet. The mirror's list is kept apart, so once the refusal is over
     * Central's list is read again, not the mirror's lagging one.
     */
    @Test
    void whileCentralRefusesItsVersionListsAreTheMirrorsAndKeptApart(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        CentralMirror refusing = CentralMirror.isolated(tmp.resolve("mirror"), true);
        JkdFetch fetch = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), metadata, refusing);
        String mirrored = CentralMirror.MIRROR_BASE + "/org/junit/jupiter/junit-jupiter-api/maven-metadata.xml";

        // Central answers, and its list is kept.
        jkd.body = "<metadata>central</metadata>";
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>central</metadata>");
        assertThat(jkd.asked).containsExactly(LIST.toString());

        // Central refuses (another request's 429): the kept list is not read; the mirror's is.
        refusing.noteRateLimited();
        jkd.body = "<metadata>mirror</metadata>";
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>mirror</metadata>");
        assertThat(jkd.asked).containsExactly(LIST.toString(), mirrored);
        // And kept under the mirror's URL, for the window.
        assertThat(text(fetch.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>mirror</metadata>");
        assertThat(jkd.asked).hasSize(2);

        // The refusal over (a window of its own that never opened), Central's kept list answers.
        CentralMirror over = CentralMirror.isolated(tmp.resolve("m2"), true);
        JkdFetch after = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), metadata, over);
        assertThat(text(after.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>central</metadata>");
        assertThat(jkd.asked).hasSize(2);

        // Central's 429 on the list's own request: the mirror answers it, and that list too is
        // kept apart from Central's.
        Path otherMetadata = tmp.resolve("other/metadata");
        CentralMirror window = CentralMirror.isolated(tmp.resolve("m3"), true);
        JkdFetch tripped = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), otherMetadata, window);
        jkd.refuse = true;
        jkd.refuseCentralOnly = true;
        assertThat(text(tripped.fetch(LIST, new RepoCredential.Anonymous()))).isEqualTo("<metadata>mirror</metadata>");
        assertThat(otherMetadata.resolve(Hashing.sha256Hex(mirrored))).hasContent("<metadata>mirror</metadata>");
        assertThat(otherMetadata.resolve(Hashing.sha256Hex(LIST.toString()))).doesNotExist();
    }

    /**
     * A release file Central refuses (429) that its mirror does not have yet is not found, not a
     * failure: the closure that needs it can fall back to the release before it.
     */
    @Test
    void aFileCentralRefusesAndItsMirrorLacksIsNotFound(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        CentralMirror mirror = CentralMirror.isolated(tmp.resolve("mirror"), true);
        JkdFetch fetch = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), tmp.resolve("metadata"), mirror);
        URI jar =
                URI.create("https://repo.maven.apache.org/maven2/io/quarkus/app-model/3.40.2.1/app-model-3.40.2.1.jar");
        jkd.refuse = true;
        jkd.refuseCentralOnly = true;
        jkd.missing.add(CentralMirror.MIRROR_BASE + "/io/quarkus/app-model/3.40.2.1/app-model-3.40.2.1.jar");

        assertThat(fetch.fetch(jar, new RepoCredential.Anonymous())).isEmpty();
        assertThat(mirror.active()).isTrue();
    }

    /** jk update asks for a list kept from before it began, within its day or not, and once. */
    @Test
    void anUpdateAsksOnceForAListKeptFromBeforeIt(@TempDir Path tmp) throws Exception {
        Path metadata = tmp.resolve("store/metadata");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        JkdFetch fetch = new JkdFetch(jkd, "central", RepoTransport.class.cast(null), metadata, noMirror(tmp));
        RepoCredential anon = new RepoCredential.Anonymous();
        fetch.fetch(LIST, anon);
        Path body = metadata.resolve(Hashing.sha256Hex(LIST.toString()));
        Files.setLastModifiedTime(body, FileTime.from(Instant.now().minus(Duration.ofHours(2))));
        jkd.body = "<metadata>newer</metadata>";
        assertThat(text(fetch.fetch(LIST, anon))).as("a lock within the day").contains("fresh");

        Instant began = Instant.now().minusSeconds(5);
        assertThat(text(MavenMetadataCache.withRevalidation(began, () -> fetch.fetch(LIST, anon))))
                .contains("newer");
        assertThat(text(MavenMetadataCache.withRevalidation(began, () -> fetch.fetch(LIST, anon))))
                .contains("newer");
        assertThat(jkd.asked)
                .as("the next member's solve reads what the first heard")
                .hasSize(2);

        // A forced session trusts nothing kept.
        Session s = SessionContext.current();
        SessionContext.where(s.withConfig(s.config().withForce(true)), () -> fetch.fetch(LIST, anon));
        assertThat(jkd.asked).hasSize(3);

        // A list's miss is no surer than a list.
        URI absent = URI.create("https://repo.maven.apache.org/maven2/g/a/maven-metadata.xml");
        jkd.missing.add(absent.toString());
        assertThat(fetch.fetch(absent, anon)).isEmpty();
        assertThat(MavenMetadataCache.withRevalidation(Instant.now().plusSeconds(1), () -> fetch.fetch(absent, anon)))
                .isEmpty();
        assertThat(jkd.asked).hasSize(5);
    }

    /** What a snapshot's current build is moves with every deploy: it is asked each time. */
    @Test
    void aSnapshotsMetadataIsNotKept(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        JkdFetch fetch = new JkdFetch(jkd, "s", RepoTransport.class.cast(null), tmp.resolve("metadata"), noMirror(tmp));
        URI build = URI.create("https://repo.example.org/g/a/1-SNAPSHOT/maven-metadata.xml");
        fetch.fetch(build, new RepoCredential.Anonymous());
        jkd.body = "<metadata>next build</metadata>";
        assertThat(text(fetch.fetch(build, new RepoCredential.Anonymous()))).contains("next build");
    }

    /** A checksum missed while its file was there (published after it) is forgotten by its own age. */
    @Test
    void aLoneOldChecksumMissIsForgotten(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        JkdFetch fetch = new JkdFetch(jkd, "r", RepoTransport.class.cast(null), tmp.resolve("metadata"), noMirror(tmp));
        URI jar = URI.create("https://repo.example.org/g/a/1/a-1.jar");
        URI sha256 = URI.create(jar + ".sha256");
        jkd.missing.add(sha256.toString());
        RepoCredential anon = new RepoCredential.Anonymous();
        assertThat(fetch.fetch(sha256, anon)).isEmpty();
        jkd.missing.clear();
        assertThat(fetch.fetch(sha256, anon)).as("remembered").isEmpty();
        fetch.forgetMiss(jar, Instant.now().plusSeconds(1));
        assertThat(fetch.fetch(sha256, anon)).isPresent();
    }

    /**
     * A repository that publishes no {@code .sha256} is asked for one the first time only: each later
     * lock, by a host process of its own, reads the jar the store holds.
     */
    @Test
    void anArtifactInTheStoreIsNotAskedForTheChecksumItsRepositoryLacks(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        Coordinate lib = Coordinate.of("g", "a", "1");
        URI base = URI.create("https://repo.example.org/");
        String jar = base + "g/a/1/a-1.jar";
        for (String suffix : List.of(".sha256", ".sha1", ".md5")) jkd.missing.add(jar + suffix);
        List<String> first = List.of();
        for (int lock = 0; lock < 3; lock++) {
            RepoGroup.clearProcessFetchCache();
            JkdFetch fetch =
                    new JkdFetch(jkd, "r", RepoTransport.class.cast(null), tmp.resolve("metadata"), noMirror(tmp));
            RepoGroup group = RepoGroup.of(MavenRepo.overTransport(
                    "r", base, fetch, new Cas(tmp.resolve("cas")), RepoCredential.ANONYMOUS, null, false, true, false));
            group.forgetMiss(lib, Instant.now().plusSeconds(1));
            assertThat(group.tryPublishedSha256(lib)).isEmpty();
            assertThat(group.tryFetchArtifact(lib)).isPresent();
            if (lock == 0) first = List.copyOf(jkd.asked);
        }
        assertThat(first).contains(jar, jar + ".sha256");
        assertThat(jkd.asked).as("nothing after the first lock").isEqualTo(first);
    }

    /** jkd's 401 and 403 keep their status; any other failure is one that says nothing of the file. */
    @Test
    void aRefusalKeepsItsStatus() {
        for (int status : new int[] {401, 403, 429, 502}) {
            assertThat(JkdFetch.refusal(new Rpc.Failure(1, "https://r.example/x: refused", J.obj("status", status))))
                    .hasMessage("https://r.example/x: refused")
                    .isInstanceOfSatisfying(
                            HttpStatusException.class,
                            e -> assertThat(e.status()).isEqualTo(status));
        }
        assertThat(JkdFetch.refusal(new Rpc.Failure(1, "https://r.example/HTTP 403: connection refused")))
                .isNotInstanceOf(HttpStatusException.class)
                .hasMessageContaining("connection refused");
    }

    /**
     * jkd's error over the wire is what jk's own transport throws for that answer, so the solver passes
     * an optional repository over and an import gives a row; its answer to creds/login is a login.
     */
    @Test
    void whatJkdAnswersOverTheWireIsReadAsItsKind() throws Exception {
        try (PipedOutputStream peer = new PipedOutputStream();
                PipedInputStream in = new PipedInputStream(peer)) {
            var log = new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8);
            Rpc rpc = new Rpc(in, new ByteArrayOutputStream(), log);
            for (String line : List.of(
                    "{\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32000,\"message\":\"u: HTTP 401\",\"data\":{\"status\":401,\"login\":\"realm corp: no login\"}}}",
                    "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"scheme\":\"basic\",\"username\":\"ci\",\"secret\":\"made-up\"}}",
                    "{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"scheme\":\"bearer\",\"secret\":\"made-up\"}}",
                    "{\"jsonrpc\":\"2.0\",\"id\":4,\"result\":{}}",
                    "{\"jsonrpc\":\"2.0\",\"id\":5,\"result\":{\"vars\":{\"GRADLE_USER_HOME\":\"/g\",\"MY_TOKEN\":\"made-up\"}}}",
                    "{\"jsonrpc\":\"2.0\",\"id\":6,\"result\":{\"vars\":{\"HTTPS_PROXY\":\"http://p:1\"},\"unknown\":true}}")) {
                answers.add(line);
            }
            Thread serving = Thread.ofPlatform().start(() -> {
                try {
                    rpc.serve();
                } catch (IOException closed) {
                    // the test is over
                }
            });
            JkdFetch.Caller jkd = JkdFetch.over(rpc);
            URI at = URI.create("https://r.example/m2/");
            assertThatThrownBy(() -> answering(peer, 0, () -> jkd.fetch(at.toString(), "corp")))
                    .isInstanceOfSatisfying(HttpStatusException.class, e -> {
                        assertThat(e.refusesAccess()).isTrue();
                        assertThat(e.login()).isEqualTo("realm corp: no login");
                    });
            assertThat(answering(peer, 1, () -> jkd.login("corp", at)))
                    .isEqualTo(new RepoCredential.Basic("ci", "made-up"));
            assertThat(answering(peer, 2, () -> jkd.forgeToken(ForgeKind.GITHUB, "github.com")))
                    .contains("made-up");
            assertThat(answering(peer, 3, () -> jkd.login("corp", at))).isEqualTo(RepoCredential.ANONYMOUS);
            // The asker's variables and no other; of one who sent none, this host's with jkd's proxies.
            assertThat(answering(peer, 4, () -> JkdFetch.askersEnv(rpc)))
                    .isEqualTo(Map.of("GRADLE_USER_HOME", "/g", "MY_TOKEN", "made-up"));
            assertThat(answering(peer, 5, () -> JkdFetch.askersEnv(rpc)))
                    .containsAllEntriesOf(ProcessEnv.all())
                    .containsEntry("HTTPS_PROXY", "http://p:1");
            peer.close();
            serving.join(Duration.ofSeconds(10));
        }
    }

    private final List<String> answers = new ArrayList<>();

    /** One thread for every answer: a pipe whose writing thread ended reads as broken. */
    private final ExecutorService jkdSide = Executors.newSingleThreadExecutor();

    @AfterEach
    void stopAnswering() {
        jkdSide.shutdownNow();
    }

    /** {@code asks}' result, the peer's answer {@code n} written once the request had time to be registered. */
    private <T> T answering(PipedOutputStream peer, int n, Callable<T> asks) throws Exception {
        jkdSide.submit(() -> {
            Thread.sleep(100);
            peer.write((answers.get(n) + "\n").getBytes(StandardCharsets.UTF_8));
            peer.flush();
            return null;
        });
        return asks.call();
    }
}
