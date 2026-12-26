// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.time.Clock;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicInteger;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LibraryRegistryTest {

    /** A jkd that answers fetch/get with the registry, or refuses when {@code down}. */
    private static final class FakeJkd implements JkdFetch.Caller {
        final List<String> asked = Collections.synchronizedList(new ArrayList<>());
        final Path dir;
        volatile boolean down;
        volatile long delayMillis;
        volatile @Nullable String etag;
        final List<@Nullable String> held = Collections.synchronizedList(new ArrayList<>());
        final AtomicInteger bodies = new AtomicInteger();

        FakeJkd(Path dir) {
            this.dir = dir;
        }

        @Override
        public Map<String, Object> fetch(
                String url,
                @Nullable String realm,
                String method,
                @Nullable String bodyPath,
                @Nullable String contentType,
                @Nullable String ifNoneMatch,
                Map<String, String> signed)
                throws IOException {
            held.add(ifNoneMatch);
            if (ifNoneMatch != null && ifNoneMatch.equals(etag)) return J.obj("notModified", true, "etag", etag);
            bodies.incrementAndGet();
            Map<String, Object> r = fetch(url, realm);
            r.put("etag", etag);
            return r;
        }

        @Override
        public Map<String, Object> fetch(String url, @Nullable String realm) throws IOException {
            asked.add(url);
            if (down) throw new IOException(url + ": connection refused");
            if (delayMillis > 0) {
                try {
                    Thread.sleep(delayMillis);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    throw new IOException(e);
                }
            }
            Path f = Files.createTempFile(dir, "fetch", ".body");
            Files.writeString(f, "[libraries]\neasymock = \"org.easymock:easymock\"\n");
            return J.obj("path", f.toString());
        }
    }

    @AfterEach
    void reset() {
        JkdHttp.through(null);
        System.clearProperty("jk.env.JK_HOME");
        System.clearProperty("jk.env.JK_LIBRARIES_DIST_MIRROR");
    }

    /** jk's model reading a manifest naming {@code name}: refused unless the store's registry names it. */
    private static String read(Path registry, String name) throws IOException {
        if (Files.isRegularFile(registry) && Files.readString(registry).contains(name + " =")) return name;
        throw new JkBuildParseException("jk.toml: test-dependencies." + name + ": unknown library `" + name
                + "`; write it as \"group:artifact:1.2.3\"");
    }

    private static FakeJkd home(Path tmp, int port) throws IOException {
        System.setProperty("jk.env.JK_HOME", tmp.resolve("home").toString());
        // A source of its own per test: a failed fetch closes its source for minutes.
        System.setProperty("jk.env.JK_LIBRARIES_DIST_MIRROR", "http://127.0.0.1:" + port + "/libs/");
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        JkdHttp.through(jkd);
        return jkd;
    }

    @Test
    void anUnknownNameFetchesTheRegistryOnceThenReadsAgain(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9101);
        Path registry = tmp.resolve("home/store/libs.global.toml");

        assertThat(LibraryRegistry.reading(false, () -> read(registry, "easymock")))
                .isEqualTo("easymock");
        assertThat(jkd.asked).containsExactly("http://127.0.0.1:9101/libs/libraries.toml");
        assertThat(registry).content().contains("easymock");

        // A fresh copy: a typo asks nothing and is refused as jk refuses it, the registry not blamed.
        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> read(registry, "easymok")))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("unknown library `easymok`")
                .hasMessageNotContaining("library registry");
        assertThat(jkd.asked).hasSize(1);

        // A name the catalog knows never reaches the network.
        assertThat(LibraryRegistry.reading(false, () -> "known")).isEqualTo("known");
        assertThat(jkd.asked).hasSize(1);
    }

    /** An old copy still current is confirmed by its ETag, with no download, and is fresh again. */
    @Test
    void anOldCopyStillCurrentIsNotDownloadedAgain(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9120);
        jkd.etag = "\"v1\"";
        Path registry = tmp.resolve("home/store/libs.global.toml");
        LibraryRegistry.reading(false, () -> read(registry, "easymock"));
        FileTime old = FileTime.from(Clock.SYSTEM.instant().minus(Duration.ofDays(3)));
        Files.setLastModifiedTime(registry, old);

        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> read(registry, "easymok")))
                .hasMessageContaining("unknown library `easymok`");
        assertThat(jkd.held).containsExactly(null, "\"v1\"");
        assertThat(jkd.bodies.get()).isEqualTo(1);
        assertThat(Files.getLastModifiedTime(registry)).isGreaterThan(old);

        // Another document upstream: the old copy's ETag no longer answers for it.
        Files.setLastModifiedTime(registry, old);
        jkd.etag = "\"v2\"";
        assertThat(LibraryRegistry.ensure(false)).isTrue();
        assertThat(jkd.bodies.get()).isEqualTo(2);
    }

    @Test
    void noCopyAndNoFetchSaysWhatIsMissingAndWhereItComesFrom(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9102);
        jkd.down = true;
        Path registry = tmp.resolve("home/store/libs.global.toml");
        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> read(registry, "easymock")))
                .hasMessageContaining("unknown library `easymock`")
                .hasMessageContaining(registry + " is missing")
                .hasMessageContaining("its fetch failed")
                .hasMessageContaining("http://127.0.0.1:9102/libs/libraries.toml");

        // Offline, by the request or by the session: nothing is asked, and the refusal says so.
        FakeJkd offlineJkd = home(tmp, 9103);
        assertThatThrownBy(() -> LibraryRegistry.reading(true, () -> read(registry, "easymock")))
                .hasMessageContaining("is missing, jk is offline");
        Session s = SessionContext.current();
        Session offline = s.withConfig(s.config().withOffline(true));
        assertThatThrownBy(() -> SessionContext.where(
                        offline, () -> LibraryRegistry.reading(false, () -> read(registry, "easymock"))))
                .hasMessageContaining("is missing, jk is offline");
        assertThat(offlineJkd.asked).isEmpty();
    }

    @Test
    void otherRefusalsAreNotTheRegistrys(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9104);
        assertThatThrownBy(() -> LibraryRegistry.reading(false, () -> {
                    throw new JkBuildParseException("jk.toml: [java] version: expected an integer");
                }))
                .hasMessage("jk.toml: [java] version: expected an integer");
        assertThat(jkd.asked).isEmpty();
        assertThat(LibraryRegistry.unknownName(new IllegalStateException(
                        "x", new JkBuildParseException("a: unknown library `foo-bar`; did you mean foo?"))))
                .isEqualTo("foo-bar");
    }

    /**
     * What a member/read answer says it read of the registry, for jkd's plan cache: nothing when
     * the read began with no copy and met no name the catalog lacked (a copy another member's read
     * fetched meanwhile is none of its inputs); the copy, with the content it read, when one was
     * here as it began or when it met an unknown name and read again with the copy fetched for it;
     * the copy with no content when the copy moved under the read.
     */
    @Test
    void aReadNamesTheRegistryOnlyWhenItMayHaveUsedIt(@TempDir Path tmp) throws Exception {
        home(tmp, 9105);
        Path registry = tmp.resolve("home/store/libs.global.toml");
        String path = registry.toAbsolutePath().normalize().toString();
        Map<String, Object> answer = J.obj("name", "app");

        LibraryRegistry.Use use = LibraryRegistry.Use.begin();
        Files.createDirectories(registry.getParent());
        Files.writeString(registry, "[libraries]\nother = \"com.acme:other\"\n"); // another member's fetch
        assertThat(use.withReads(answer)).doesNotContainKey("reads");

        use = LibraryRegistry.Use.begin();
        Map<String, Object> read = use.withReads(answer);
        Map<String, Object> reads = J.map(read, "reads");
        assertThat(J.strs(reads, "files")).containsExactly(path);
        assertThat(J.map(reads, "digests")).containsEntry(path, "sha256:" + Hashing.sha256Hex(registry));
        // The host's kept answer stands while the copy holds what it read, and one that used no
        // copy stands whatever the copy holds.
        assertThat(LibraryRegistry.stillAsRead(read)).isTrue();
        Files.writeString(registry, "[libraries]\nother = \"com.acme:other1\"\n");
        assertThat(LibraryRegistry.stillAsRead(read)).as("the copy changed").isFalse();
        assertThat(LibraryRegistry.stillAsRead(answer)).isTrue();

        use = LibraryRegistry.Use.begin();
        Files.writeString(registry, "[libraries]\nother = \"com.acme:other2\"\n");
        reads = J.map(use.withReads(answer), "reads");
        assertThat(J.strs(reads, "files")).containsExactly(path);
        assertThat(J.map(reads, "digests")).as("the copy moved under the read").isEmpty();

        // A name the copy lacks: fetched, read again, and named with the copy it was read with.
        Files.delete(registry);
        use = LibraryRegistry.Use.begin();
        assertThat(use.reading(false, () -> read(registry, "easymock"))).isEqualTo("easymock");
        reads = J.map(use.withReads(answer), "reads");
        assertThat(J.map(reads, "digests")).containsEntry(path, "sha256:" + Hashing.sha256Hex(registry));
    }

    /**
     * A read that missed a name while another member's read fetched the registry reads again with
     * that copy rather than refusing the name: its own fetch finds the copy fresh and changes
     * nothing.
     */
    @Test
    void aCopyFetchedMeanwhileIsReadAgain(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9106);
        Path registry = tmp.resolve("home/store/libs.global.toml");
        boolean[] first = {true};
        assertThat(LibraryRegistry.reading(false, () -> {
                    if (first[0]) {
                        first[0] = false;
                        Files.createDirectories(registry.getParent());
                        Files.writeString(registry, "[libraries]\neasymock = \"org.easymock:easymock\"\n");
                        throw new JkBuildParseException("jk.toml: dependencies.easymock: unknown library `easymock`");
                    }
                    return read(registry, "easymock");
                }))
                .isEqualTo("easymock");
        assertThat(jkd.asked).as("the copy fetched meanwhile is fresh").isEmpty();
    }

    /**
     * {@code jk deps add} of a short name the catalog lacks asks {@link LibraryRegistry#ensure}
     * whether to look again: a copy another member's host fetched moments before is fresh, so
     * nothing is fetched and nothing changes here, and the answer is still yes.
     */
    @Test
    void aFreshCopyAnotherHostFetchedIsOneToLookAgainIn(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9107);
        Path registry = tmp.resolve("home/store/libs.global.toml");
        assertThat(LibraryRegistry.ensure(true)).as("offline, no copy").isFalse();
        Files.createDirectories(registry.getParent());
        Files.writeString(registry, "[libraries]\ntestng = \"org.testng:testng\"\n");
        assertThat(LibraryRegistry.ensure(false)).isTrue();
        assertThat(LibraryRegistry.ensure(true)).as("offline, a copy").isTrue();
        assertThat(jkd.asked).isEmpty();
    }

    /**
     * Many members' reads from an empty store at once, each taking a while between looking at the
     * registry and answering (a manifest's parse), the fetch slow: every one reads the name, though
     * many find a copy another read fetched while theirs was being refused.
     */
    @Test
    void readsAtOnceFromAnEmptyStoreAllSeeTheRegistry(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = home(tmp, 9108);
        jkd.delayMillis = 30;
        Path registry = tmp.resolve("home/store/libs.global.toml");
        int n = 32;
        ExecutorService pool = Executors.newFixedThreadPool(n);
        try {
            List<Future<String>> reads = new ArrayList<>();
            for (int i = 0; i < n; i++) {
                long startAfter = i * 2L;
                reads.add(pool.submit(() -> {
                    Thread.sleep(startAfter);
                    return LibraryRegistry.reading(false, () -> {
                        boolean known = Files.isRegularFile(registry);
                        try {
                            Thread.sleep(15);
                        } catch (InterruptedException e) {
                            Thread.currentThread().interrupt();
                            throw new IOException(e);
                        }
                        return known ? read(registry, "easymock") : read(tmp.resolve("absent"), "easymock");
                    });
                }));
            }
            for (Future<String> r : reads) assertThat(r.get()).isEqualTo("easymock");
        } finally {
            pool.shutdownNow();
        }
    }
}
