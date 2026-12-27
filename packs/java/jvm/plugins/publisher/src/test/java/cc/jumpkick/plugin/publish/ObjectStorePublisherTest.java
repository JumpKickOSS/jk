// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.publish;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.http.Http;
import cc.jumpkick.model.ObjectStoreConfig;
import cc.jumpkick.model.Project;
import cc.jumpkick.plugin.publish.testkit.GpgTestFixture;
import cc.jumpkick.repo.s3.ObjectStore;
import cc.jumpkick.repo.s3.S3Transport;
import cc.jumpkick.repo.s3.testing.FakeObjectStore;
import cc.jumpkick.repo.transport.RepoTransports;
import java.io.IOException;
import java.io.RandomAccessFile;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.atomic.AtomicInteger;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class ObjectStorePublisherTest {

    private static final String DIR = "maven/com/example/widget/1.0/";
    private static final String POM = DIR + "widget-1.0.pom";
    private static final String JAR = DIR + "widget-1.0.jar";
    private static final String LIST = "maven/com/example/widget/maven-metadata.xml";

    @TempDir
    Path dir;

    private MavenPublisher.Result publish(FakeObjectStore fake, String version, String jar, String pom)
            throws Exception {
        return publish(fake, false, version, jar, pom, null, Clock.systemUTC());
    }

    private MavenPublisher.Result publish(
            FakeObjectStore fake,
            boolean google,
            String version,
            String jar,
            String pom,
            @Nullable GpgSigner gpg,
            Clock clock)
            throws Exception {
        return publisher(fake, google, clock)
                .publish(new Project("com.example", "widget", version, 0), artifacts(jar, pom), gpg);
    }

    private ObjectStorePublisher publisher(FakeObjectStore fake, boolean google, Clock clock) throws IOException {
        var cfg = new ObjectStoreConfig(
                FakeObjectStore.REGION,
                fake.endpoint(),
                FakeObjectStore.KEY,
                FakeObjectStore.SECRET,
                google ? null : FakeObjectStore.SESSION);
        S3Transport signer = (S3Transport) RepoTransports.forUrl(fake.url("maven"), new Http(), cfg, name -> null);
        return new ObjectStorePublisher(
                fake.url("maven"), new ObjectStore(signer, FakeObjectStore.direct(dir), "the entry"), clock);
    }

    private List<MavenPublisher.Artifact> artifacts(String jar, String pom) throws IOException {
        Path at = Files.createTempDirectory(dir, "a-");
        return List.of(
                new MavenPublisher.Artifact(".jar", Files.writeString(at.resolve("a.jar"), jar)),
                new MavenPublisher.Artifact(".pom", Files.writeString(at.resolve("a.pom"), pom)),
                new MavenPublisher.Artifact("-sources.jar", Files.writeString(at.resolve("a-sources.jar"), "src")));
    }

    private static Map<String, String> held(FakeObjectStore fake) {
        Map<String, String> out = new TreeMap<>();
        fake.objects.forEach((k, v) -> out.put(k, new String(v.bytes(), StandardCharsets.UTF_8)));
        return out;
    }

    private static void agrees(FakeObjectStore fake, String key) {
        String body = requireNonNull(fake.text(key), key);
        Checksums.Set sums = Checksums.of(body.getBytes(StandardCharsets.UTF_8));
        for (String[] s : MavenPublisher.sidecars(sums))
            assertThat(fake.text(key + s[0])).isEqualTo(s[1]);
    }

    @ParameterizedTest
    @ValueSource(booleans = {false, true})
    void a_version_goes_up_with_its_pom_last_and_then_the_list(boolean google) throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(google)) {
            fake.put(
                    LIST,
                    "<metadata><groupId>com.example</groupId><artifactId>widget</artifactId><versioning>"
                            + "<versions><version>0.9</version></versions></versioning></metadata>");
            GpgSigner gpg =
                    GpgSigner.fromKeyFile(GpgTestFixture.generate(dir, "pass").secretKeyFile(), "pass".toCharArray());
            publish(fake, google, "1.0", "jar", "<project/>", gpg, Clock.systemUTC());

            List<String> written = fake.written();
            assertThat(written.getFirst()).isEqualTo(POM + ".sha1");
            int pom = written.indexOf(POM);
            assertThat(written.subList(0, pom))
                    .contains(JAR, JAR + ".asc", JAR + ".asc.sha512", DIR + "widget-1.0-sources.jar", POM + ".asc");
            assertThat(written.subList(pom + 1, written.size())).allMatch(k -> k.startsWith(LIST));
            for (String key : List.of(JAR, DIR + "widget-1.0-sources.jar", POM, LIST)) agrees(fake, key);
            assertThat(fake.text(LIST)).contains("<version>0.9</version>", "<version>1.0</version>");
            fake.objects.forEach((k, v) -> {
                if (k.startsWith(DIR)) assertThat(v.generation()).as(k).isEqualTo(1);
            });
            // The same again changes nothing.
            Map<String, String> before = held(fake);
            var again = publish(fake, google, "1.0", "jar", "<project/>", gpg, Clock.systemUTC());
            assertThat(held(fake)).isEqualTo(before);
            assertThat(again.bytes()).isZero();
            assertThat(again.alreadyThere()).contains("com/example/widget/1.0/widget-1.0.jar");
        }
    }

    @ParameterizedTest
    @ValueSource(strings = {"jar", "pom"})
    void a_version_there_with_other_bytes_is_left_alone(String differs) throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            publish(fake, "1.0", "jar", "<project/>");
            Map<String, String> before = held(fake);
            assertThatThrownBy(() -> publish(
                            fake,
                            "1.0",
                            differs.equals("jar") ? "jar2" : "jar",
                            differs.equals("pom") ? "<project>2</project>" : "<project/>"))
                    .hasMessageContaining("widget-1.0." + differs)
                    .hasMessageContaining("already published with other bytes")
                    .hasMessageContaining("raise the version in jk.toml");
            assertThat(held(fake)).isEqualTo(before);
        }
    }

    /** Cut short before each of its writes in turn, a version has no POM; run again, it is whole. */
    @Test
    void a_publish_cut_short_anywhere_leaves_no_version_and_can_be_run_again() throws Exception {
        for (int stop = 0; ; stop++) {
            try (FakeObjectStore fake = new FakeObjectStore(false)) {
                AtomicInteger puts = new AtomicInteger();
                int at = stop;
                fake.refuses = r -> r.startsWith("PUT") && puts.getAndIncrement() >= at ? "AccessDenied" : null;
                boolean done = true;
                try {
                    publish(fake, "1.0", "jar", "<project/>");
                } catch (IOException cut) {
                    assertThat(cut).hasMessageContaining("AccessDenied");
                    done = false;
                }
                if (fake.text(POM) != null) {
                    for (String key : List.of(JAR, DIR + "widget-1.0-sources.jar", POM)) agrees(fake, key);
                } else {
                    assertThat(fake.text(LIST)).isNull();
                }
                fake.refuses = r -> null;
                publish(fake, "1.0", "jar", "<project/>");
                for (String key : List.of(JAR, DIR + "widget-1.0-sources.jar", POM, LIST)) agrees(fake, key);
                if (done) {
                    assertThat(stop).isGreaterThan(15);
                    return;
                }
            }
        }
    }

    @Test
    void an_answer_that_is_lost_is_no_conflict() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            AtomicInteger puts = new AtomicInteger();
            fake.losesAnswer =
                    r -> (r.equals("PUT " + JAR) || r.equals("PUT " + LIST)) && puts.incrementAndGet() % 2 == 1;
            publish(fake, "1.0", "jar", "<project/>");
            assertThat(puts.get()).isGreaterThan(2);
            assertThat(requireNonNull(fake.objects.get(JAR)).generation()).isEqualTo(1);
            for (String key : List.of(JAR, POM, LIST)) agrees(fake, key);
        }
    }

    /** Another publish adds its version between this one's read of the list and its write. */
    @Test
    void no_version_another_publish_lists_is_lost() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            AtomicInteger others = new AtomicInteger();
            fake.before = () -> {
                if (fake.text(POM) == null || others.getAndIncrement() != 2) return;
                fake.before = () -> {};
                try {
                    publish(fake, "2.0", "jar2", "<project>2</project>");
                } catch (Exception e) {
                    throw new IllegalStateException(e);
                }
            };
            publish(fake, "1.0", "jar", "<project/>");
            assertThat(fake.text(LIST)).contains("<version>1.0</version>", "<version>2.0</version>");
            agrees(fake, LIST);
        }
    }

    /** Of two publishes of one version with different files, one is whole and the other is refused. */
    @Test
    void two_publishes_of_one_version_do_not_mix() throws Exception {
        for (int round = 0; round < 5; round++) {
            try (FakeObjectStore fake = new FakeObjectStore(false)) {
                AtomicInteger failed = new AtomicInteger();
                Runnable[] runs = new Runnable[2];
                for (int i = 0; i < 2; i++) {
                    int n = i;
                    runs[i] = () -> {
                        try {
                            publish(fake, "1.0", "jar" + n, "<project>" + n + "</project>");
                        } catch (Exception e) {
                            assertThat(e).hasMessageContaining("other bytes");
                            failed.incrementAndGet();
                        }
                    };
                }
                Thread a = Thread.ofPlatform().start(runs[0]);
                Thread b = Thread.ofPlatform().start(runs[1]);
                a.join();
                b.join();
                assertThat(failed).hasValue(1);
                String won = requireNonNull(fake.text(POM)).contains("0") ? "jar0" : "jar1";
                assertThat(fake.text(JAR)).isEqualTo(won);
                for (String key : List.of(JAR, POM, LIST)) agrees(fake, key);
            }
        }
    }

    @Test
    void nothing_is_written_over_at_a_store_that_ignores_conditions() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            publish(fake, "1.0", "jar", "<project/>");
            Map<String, String> before = held(fake);
            fake.ignoresConditions = true;
            assertThatThrownBy(() -> publish(fake, "1.0", "jar2", "<project/>"))
                    .hasMessageContaining("ignores the condition");
            assertThat(held(fake)).isEqualTo(before);
            assertThatThrownBy(() -> publish(fake, "1.0", "jar2", "<project>2</project>"))
                    .hasMessageContaining("other bytes");
            assertThat(held(fake)).isEqualTo(before);
        }
    }

    @Test
    void a_file_too_large_for_the_store_ends_it_before_anything_is_sent() throws Exception {
        Path big = dir.resolve("big-sources.jar");
        try (RandomAccessFile f = new RandomAccessFile(big.toFile(), "rw")) {
            f.setLength((5L << 30) + 1);
        }
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            var files = new ArrayList<>(artifacts("jar", "<project/>"));
            files.add(new MavenPublisher.Artifact("-big.jar", big));
            assertThatThrownBy(() -> publisher(fake, false, Clock.systemUTC())
                            .publish(new Project("com.example", "widget", "1.0", 0), files, null))
                    .hasMessageContaining(big.toString());
            assertThat(fake.seen).isEmpty();
        }
    }

    @Test
    void each_snapshot_adds_a_build() throws Exception {
        try (FakeObjectStore fake = new FakeObjectStore(false)) {
            Instant t = Instant.parse("2026-12-27T12:00:00Z");
            for (int i = 1; i <= 2; i++) {
                publish(
                        fake,
                        false,
                        "1.1-SNAPSHOT",
                        "jar" + i,
                        "<project/>",
                        null,
                        Clock.fixed(t.plusSeconds(i), ZoneOffset.UTC));
            }
            String at = "maven/com/example/widget/1.1-SNAPSHOT/";
            assertThat(fake.text(at + "widget-1.1-20261227.120001-1.jar")).isEqualTo("jar1");
            assertThat(fake.text(at + "widget-1.1-20261227.120002-2.jar")).isEqualTo("jar2");
            assertThat(fake.text(at + "maven-metadata.xml"))
                    .contains("<buildNumber>2</buildNumber>", "<value>1.1-20261227.120002-2</value>")
                    .doesNotContain("120001");
            agrees(fake, at + "maven-metadata.xml");
            agrees(fake, LIST);
        }
    }
}
