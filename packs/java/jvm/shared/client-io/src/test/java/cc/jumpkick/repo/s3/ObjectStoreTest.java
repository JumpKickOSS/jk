// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo.s3;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.http.Http;
import cc.jumpkick.model.ObjectStoreConfig;
import cc.jumpkick.repo.s3.testing.FakeObjectStore;
import cc.jumpkick.repo.transport.RepoTransports;
import java.io.IOException;
import java.io.RandomAccessFile;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class ObjectStoreTest {

    private static final String TEXT = "text/plain";

    @TempDir
    Path dir;

    private ObjectStore open(FakeObjectStore fake, boolean google, ObjectStore.Sender sender) throws IOException {
        return new ObjectStore(
                signer(
                        google,
                        new ObjectStoreConfig(
                                FakeObjectStore.REGION,
                                fake.endpoint(),
                                FakeObjectStore.KEY,
                                FakeObjectStore.SECRET,
                                google ? null : FakeObjectStore.SESSION)),
                sender,
                "[java.repositories.corp]");
    }

    private static S3Transport signer(boolean google, ObjectStoreConfig cfg) {
        return (S3Transport)
                RepoTransports.forUrl(URI.create((google ? "gs" : "s3") + "://b/"), new Http(), cfg, name -> null);
    }

    private static byte[] bytes(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    @ParameterizedTest
    @ValueSource(booleans = {false, true})
    void a_write_happens_only_under_its_condition(boolean google) throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(google)) {
            ObjectStore store = open(fake, google, FakeObjectStore.direct(dir));
            URI at = fake.url("a%20b/1.0+rc/x~1.txt");
            assertThat(store.read(at)).isEmpty();
            assertThat(store.create(at, bytes("one"), TEXT)).isTrue();
            assertThat(store.create(at, bytes("two"), TEXT)).isFalse();
            assertThat(fake.text("a b/1.0+rc/x~1.txt")).isEqualTo("one");

            ObjectStore.Held held = store.read(at).orElseThrow();
            assertThat(store.replace(at, bytes("two"), TEXT, held)).isTrue();
            assertThat(store.replace(at, bytes("three"), TEXT, held)).isFalse();
            assertThat(store.replace(at, bytes("three"), TEXT, null)).isFalse();
            assertThat(fake.text("a b/1.0+rc/x~1.txt")).isEqualTo("two");
            store.checkConditions(at, store.read(at).orElseThrow(), TEXT);
            fake.objects.clear();
            assertThat(store.replace(at, bytes("three"), TEXT, held)).isFalse();
        }
    }

    @ParameterizedTest
    @ValueSource(booleans = {false, true})
    void a_store_that_ignores_conditions_is_refused(boolean google) throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(google)) {
            fake.ignoresConditions = true;
            fake.put("x", "one");
            ObjectStore store = open(fake, google, FakeObjectStore.direct(dir));
            ObjectStore.Held held = store.read(fake.url("x")).orElseThrow();
            assertThatThrownBy(() -> store.checkConditions(fake.url("x"), held, TEXT))
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining("ignores the condition of a write")
                    .hasMessageContaining("nothing was published");
        }
    }

    @Test
    void a_send_that_fails_is_sent_again_signed_anew() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            AtomicInteger sends = new AtomicInteger();
            fake.busy = r -> sends.incrementAndGet() < 3;
            // The third is a second after the first at the earliest (0.2 s, then 0.4 s), or shares it.
            assertThat(open(fake, false, FakeObjectStore.direct(dir)).create(fake.url("x"), bytes("one"), TEXT))
                    .isTrue();
            assertThat(fake.seen).extracting(FakeObjectStore.Seen::status).containsExactly(503, 503, 200);

            fake.busy = r -> true;
            assertThatThrownBy(() ->
                            open(fake, false, FakeObjectStore.direct(dir)).create(fake.url("y"), bytes("one"), TEXT))
                    .hasMessageContaining("503 SlowDown")
                    .hasMessageContaining("run the publish again");
        }
    }

    /** The date and the body's digest of each send are its own: the clock moves between two. */
    @Test
    void each_send_has_its_own_signature() throws Exception {
        List<Map<String, String>> sent = new ArrayList<>();
        Instant[] now = {Instant.parse("2026-12-27T12:00:00Z")};
        S3Transport signer = new S3Transport(
                new Http(),
                URI.create("https://s3.example"),
                "us-east-1",
                Optional.of(new AwsCredentials("AKID", "secret", null, "us-east-1")),
                () -> now[0] = now[0].plusSeconds(60));
        ObjectStore store = new ObjectStore(
                signer,
                (url, signed, body, type) -> {
                    sent.add(Map.copyOf(signed));
                    if (sent.size() == 1) throw new IOException("connection reset");
                    return new ObjectStore.Reply(200, null);
                },
                "entry");
        assertThat(store.create(URI.create("s3://b/x"), bytes("one"), TEXT)).isTrue();
        assertThat(sent).hasSize(2);
        assertThat(sent.get(0).get("x-amz-date")).isEqualTo("20261227T120100Z");
        assertThat(sent.get(1).get("x-amz-date")).isEqualTo("20261227T120200Z");
        assertThat(sent.get(0).get("Authorization")).isNotEqualTo(sent.get(1).get("Authorization"));
        assertThat(sent.get(0).get("x-amz-content-sha256")).isEqualTo(SigV4Signer.sha256Hex(bytes("one")));
        assertThat(sent.get(0)).containsEntry("If-None-Match", "*");
        assertThat(sent.get(0).get("Authorization")).contains("content-type;").contains("if-none-match;");
    }

    @Test
    void a_file_that_changes_before_it_is_sent_ends_the_publish() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            Path file = Files.writeString(dir.resolve("a.jar"), "one");
            ObjectStore.Sender direct = FakeObjectStore.direct(dir);
            // The first send is lost, and the file is written again before the second.
            assertThatThrownBy(() -> open(fake, false, (url, signed, body, type) -> {
                                Files.writeString(file, "two, longer");
                                throw new IOException("connection reset");
                            })
                            .create(fake.url("a.jar"), file, TEXT))
                    .hasMessage(file + " changed while it was being published; run the publish again");
            // As it is sent: the store has the digest that was signed.
            assertThatThrownBy(() -> open(fake, false, (url, signed, body, type) -> {
                                Files.writeString(file, "one");
                                return direct.send(url, signed, body, type);
                            })
                            .create(fake.url("a.jar"), file, TEXT))
                    .hasMessageContaining("changed while it was being published");
            assertThat(fake.objects).isEmpty();
        }
    }

    @Test
    void a_file_s3_does_not_take_whole_is_refused_before_it_is_read() throws Exception {
        Path big = dir.resolve("big.jar");
        try (RandomAccessFile f = new RandomAccessFile(big.toFile(), "rw")) {
            f.setLength(ObjectStore.S3_LIMIT + 1);
        }
        var keys = new ObjectStoreConfig(null, "https://store.example", "ak", "sk", null);
        ObjectStore.Sender none = (url, signed, body, type) -> {
            throw new AssertionError("sent " + url);
        };
        assertThatThrownBy(() -> new ObjectStore(signer(false, keys), none, "entry").admit(big))
                .hasMessageContaining(big.toString())
                .hasMessageContaining("at most 5 GiB")
                .hasMessageContaining("make it smaller");
        new ObjectStore(signer(true, keys), none, "entry").admit(big);
    }

    @Test
    void a_refusal_says_what_to_do_and_none_of_the_request() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            ObjectStore store = open(fake, false, FakeObjectStore.direct(dir));
            Map<String, String> said = Map.of(
                    "AccessDenied", "s3:PutObject",
                    "SignatureDoesNotMatch", "check access-key, secret-key and region in [java.repositories.corp]",
                    "ExpiredToken", "get new keys",
                    "RequestTimeTooSkewed", "clock",
                    "AuthorizationHeaderMalformed", "set region",
                    "NotImplemented", "conditional writes");
            for (Map.Entry<String, String> e : said.entrySet()) {
                fake.refuses = r -> e.getKey();
                assertThatThrownBy(() -> store.create(fake.url("x"), bytes("one"), TEXT))
                        .as(e.getKey())
                        .hasMessageContaining(e.getKey())
                        .hasMessageContaining(e.getValue())
                        .hasMessageNotContainingAny(
                                FakeObjectStore.KEY, FakeObjectStore.SECRET, FakeObjectStore.SESSION, "Signature=");
                // A read that is refused is no missing file.
                assertThatThrownBy(() -> store.read(fake.url("x"))).hasMessageContaining(e.getKey());
            }
            fake.refuses = r -> null;
            assertThatThrownBy(() -> store.read(URI.create("s3://other/x")))
                    .hasMessageContaining("NoSuchBucket")
                    .hasMessageContaining("create the bucket");
        }
    }

    @Test
    void a_store_without_keys_is_refused() {
        assertThatThrownBy(() -> new ObjectStore(
                        signer(false, new ObjectStoreConfig(null, "https://store.example", null, null, null)),
                        (url, signed, body, type) -> new ObjectStore.Reply(200, null),
                        "[java.repositories.corp]"))
                .hasMessageContaining(
                        "no keys to publish with: set access-key and secret-key in [java.repositories.corp]");
    }
}
