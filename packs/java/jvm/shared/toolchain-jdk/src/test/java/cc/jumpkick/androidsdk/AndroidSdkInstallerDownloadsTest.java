// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.androidsdk;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.task.TransferBoard;
import cc.jumpkick.testing.FakeClock;
import com.sun.net.httpserver.HttpServer;
import java.io.ByteArrayInputStream;
import java.io.FilterInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** An SDK archive shows on the run's download board beside every other download. */
class AndroidSdkInstallerDownloadsTest {

    private final FakeClock clock = new FakeClock();
    private final IoLedger io = new IoLedger(clock);

    /** Two components of one build, each by an installer of its own, read Google's feed once. */
    @Test
    void the_feed_is_fetched_once_for_every_installer(@TempDir Path dir) throws Exception {
        AtomicInteger asked = new AtomicInteger();
        HttpServer server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        server.createContext("/feed.xml", exchange -> {
            asked.incrementAndGet();
            byte[] body = "<sdk-repository/>".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, body.length);
            exchange.getResponseBody().write(body);
            exchange.close();
        });
        server.start();
        System.setProperty(
                AndroidSdkInstaller.FEED_URL_PROPERTY,
                "http://127.0.0.1:" + server.getAddress().getPort() + "/feed.xml");
        try {
            AndroidSdk sdk = AndroidSdk.resolve(name -> null, dir.resolve("sdk"));
            for (String component : List.of("platform-tools", "platforms;android-35")) {
                assertThatThrownBy(() -> new AndroidSdkInstaller(sdk).ensure(component))
                        .hasMessageContaining("unknown Android SDK component: " + component);
            }
            assertThat(asked).hasValue(1);
            assertThatThrownBy(() -> new AndroidSdkInstaller(sdk).ensure("platforms;../../x"))
                    .hasMessageContaining("not an Android SDK component");
        } finally {
            System.clearProperty(AndroidSdkInstaller.FEED_URL_PROPERTY);
            server.stop(0);
        }
    }

    @Test
    void the_archive_streams_onto_the_run_board_sized_by_the_feed_when_the_server_declares_nothing(@TempDir Path dir)
            throws Exception {
        byte[] bytes = new byte[100_000];
        AndroidRepoFeed.Archive archive = new AndroidRepoFeed.Archive("platform-28_r06.zip", "", bytes.length, "");
        AtomicReference<TransferBoard.Snapshot> midway = new AtomicReference<>();
        InputStream body = watching(new ByteArrayInputStream(bytes), midway);
        Path target = dir.resolve("platform.zip");
        MessageDigest sha1 = Hashing.newDigest("SHA-1");

        SessionContext.where(Session.defaults().withIo(io), () -> {
            AndroidSdkInstaller.receive(body, -1L, archive, "platforms;android-28", sha1, target);
            return null;
        });

        assertThat(midway.get().rows()).singleElement().satisfies(row -> {
            assertThat(row.label()).isEqualTo("Android SDK platforms;android-28");
            assertThat(row.total()).as("the feed's size stands in").isEqualTo(bytes.length);
        });
        TransferBoard.Snapshot after = io.transfers().snapshot();
        assertThat(after.files()).isEqualTo(1);
        assertThat(after.bytes()).isEqualTo(bytes.length);
        assertThat(after.inflight()).isZero();
        assertThat(Files.size(target)).isEqualTo(bytes.length);
    }

    /** Offline refuses the request itself, before a byte moves. */
    @Test
    void a_request_that_fails_leaves_no_file(@TempDir Path dir) throws Exception {
        Path feed = Files.writeString(dir.resolve("feed.xml"), """
                <sdk-repository><remotePackage path="platform-tools"><channelRef ref="channel-0"/>
                  <revision><major>35</major></revision>
                  <archives><archive><complete><size>12</size><checksum>abc</checksum><url>pt.zip</url></complete></archive>
                  </archives></remotePackage></sdk-repository>""");
        System.setProperty(AndroidSdkInstaller.FEED_URL_PROPERTY, feed.toUri().toString());
        try {
            AndroidSdk sdk = AndroidSdk.resolve(name -> null, dir.resolve("sdk"));
            Session session = Session.defaults();
            SessionContext.where(session.withConfig(session.config().withOffline(true)), () -> {
                assertThatThrownBy(() -> new AndroidSdkInstaller(sdk).ensure("platform-tools"))
                        .isInstanceOf(IOException.class)
                        .hasMessageContaining("offline");
                return null;
            });
            assertThat(sdk.root().resolve(".downloads")).isEmptyDirectory();
        } finally {
            System.clearProperty(AndroidSdkInstaller.FEED_URL_PROPERTY);
        }
    }

    /**
     * {@code in}, moving the clock past the dwell on its second read and recording the board then:
     * the transfer has started and run long enough to have a row.
     */
    private InputStream watching(InputStream in, AtomicReference<TransferBoard.Snapshot> midway) {
        return new FilterInputStream(in) {
            private int reads;

            @Override
            public int read(byte[] b, int off, int len) throws IOException {
                if (++reads == 2) {
                    clock.advance(Duration.ofMillis(300));
                    midway.set(io.transfers().snapshot());
                }
                return super.read(b, off, len);
            }
        };
    }
}
