// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo.s3;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.ObjectStoreConfig;
import cc.jumpkick.run.JkThreads;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

class S3TransportTest {

    private HttpServer server;
    private URI endpoint;

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(JkThreads.platform());
        server.start();
        endpoint = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
    }

    @AfterEach
    void stop() {
        server.stop(0);
    }

    private S3Transport signed() {
        return new S3Transport(
                new Http(),
                endpoint,
                "us-east-1",
                Optional.of(new AwsCredentials("AKIDEXAMPLE", "secret", null, "us-east-1")),
                () -> Instant.parse("2015-08-30T12:36:00Z"));
    }

    @Test
    void fetch_uses_path_style_url_and_signs() throws Exception {
        AtomicReference<String> auth = new AtomicReference<>();
        AtomicReference<String> amzDate = new AtomicReference<>();
        // Path-style: /<bucket>/<key>
        server.createContext("/my-bucket/maven/g/a/1/a-1.jar", ex -> {
            auth.set(ex.getRequestHeaders().getFirst("Authorization"));
            amzDate.set(ex.getRequestHeaders().getFirst("x-amz-date"));
            byte[] b = "jar".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });

        Optional<byte[]> body =
                signed().fetch(URI.create("s3://my-bucket/maven/g/a/1/a-1.jar"), RepoCredential.ANONYMOUS);

        assertThat(body).isPresent();
        assertThat(new String(body.get(), StandardCharsets.UTF_8)).isEqualTo("jar");
        assertThat(amzDate.get()).isEqualTo("20150830T123600Z");
        assertThat(auth.get())
                .startsWith("AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/s3/aws4_request")
                .contains("SignedHeaders=host;x-amz-content-sha256;x-amz-date")
                .contains("Signature=");
    }

    @Test
    void missing_object_is_empty() throws Exception {
        server.createContext("/my-bucket/missing.jar", ex -> {
            ex.sendResponseHeaders(404, -1);
            ex.close();
        });
        assertThat(signed().fetch(URI.create("s3://my-bucket/missing.jar"), RepoCredential.ANONYMOUS))
                .isEmpty();
    }

    @Test
    void fetchStream_streams_the_signed_object() throws Exception {
        AtomicReference<String> auth = new AtomicReference<>();
        byte[] big = new byte[256 * 1024];
        Arrays.fill(big, (byte) 'j');
        server.createContext("/my-bucket/maven/g/a/1/a-1.jar", ex -> {
            auth.set(ex.getRequestHeaders().getFirst("Authorization"));
            ex.sendResponseHeaders(200, big.length);
            ex.getResponseBody().write(big);
            ex.close();
        });

        Optional<InputStream> body =
                signed().fetchStream(URI.create("s3://my-bucket/maven/g/a/1/a-1.jar"), RepoCredential.ANONYMOUS);

        assertThat(body).isPresent();
        try (InputStream in = body.get()) {
            assertThat(in.readAllBytes()).isEqualTo(big);
        }
        assertThat(auth.get()).startsWith("AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/s3/aws4_request");
    }

    @Test
    void fetchStream_of_a_missing_object_is_empty_and_an_error_status_throws() throws Exception {
        server.createContext("/my-bucket/missing.jar", ex -> {
            ex.sendResponseHeaders(404, -1);
            ex.close();
        });
        server.createContext("/my-bucket/forbidden.jar", ex -> {
            byte[] b = "<Error/>".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(403, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });

        assertThat(signed().fetchStream(URI.create("s3://my-bucket/missing.jar"), RepoCredential.ANONYMOUS))
                .isEmpty();
        assertThatThrownBy(() ->
                        signed().fetchStream(URI.create("s3://my-bucket/forbidden.jar"), RepoCredential.ANONYMOUS))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("403");
    }

    @Test
    void gcs_via_endpoint_override_signs_with_auto_region() throws Exception {
        AtomicReference<String> auth = new AtomicReference<>();
        server.createContext("/gcs-bucket/maven/x.jar", ex -> {
            auth.set(ex.getRequestHeaders().getFirst("Authorization"));
            byte[] b = "obj".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        var gcs = S3Transport.forGcs(
                new Http(), new ObjectStoreConfig(null, endpoint.toString(), "GOOGAK", "googsk", null));

        var body = gcs.fetch(URI.create("gs://gcs-bucket/maven/x.jar"), RepoCredential.ANONYMOUS);
        assertThat(body).isPresent();
        assertThat(auth.get()).startsWith("GOOG4-HMAC-SHA256 ").contains("/auto/storage/goog4_request");
    }

    @Test
    void forS3_applies_explicit_config_over_env() throws Exception {
        AtomicReference<String> auth = new AtomicReference<>();
        server.createContext("/cfg-bucket/x.jar", ex -> {
            auth.set(ex.getRequestHeaders().getFirst("Authorization"));
            byte[] b = "ok".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });

        var cfg = new ObjectStoreConfig("eu-central-1", endpoint.toString(), "CFGAK", "cfgsk", null);
        // Empty chain + empty env: config must supply region/endpoint/creds.
        var chain = new AwsCredentialChain(k -> null, Path.of("/nonexistent"));
        S3Transport t = S3Transport.forS3(new Http(), cfg, chain, k -> null);

        assertThat(t.fetch(URI.create("s3://cfg-bucket/x.jar"), RepoCredential.ANONYMOUS))
                .isPresent();
        assertThat(auth.get()).contains("Credential=CFGAK/").contains("/eu-central-1/s3/aws4_request");
    }

    /**
     * A project names the endpoint of its own table, so this machine's keys are not sent there; they sign
     * what goes to the endpoint the shell names, and never a request to Google's store.
     */
    @Test
    void this_machines_keys_go_only_where_its_shell_says() throws Exception {
        var seen = new ArrayList<Map<String, List<String>>>();
        server.createContext("/b/x.jar", ex -> {
            seen.add(Map.copyOf(ex.getRequestHeaders()));
            ex.sendResponseHeaders(404, -1);
            ex.close();
        });
        var chain = new AwsCredentialChain(
                Map.of("AWS_ACCESS_KEY_ID", "AMBIENTAK", "AWS_SECRET_ACCESS_KEY", "made-up", "AWS_SESSION_TOKEN", "sts")
                        ::get,
                Path.of("/nonexistent"));
        var named = new ObjectStoreConfig(null, endpoint.toString(), null, null, null);
        URI object = URI.create("s3://b/x.jar");
        S3Transport.forS3(new Http(), named, chain, k -> null).fetch(object, RepoCredential.ANONYMOUS);
        S3Transport.forGcs(new Http(), named).fetch(URI.create("gs://b/x.jar"), RepoCredential.ANONYMOUS);
        S3Transport.forS3(
                        new Http(),
                        ObjectStoreConfig.EMPTY,
                        chain,
                        Map.of("AWS_ENDPOINT_URL", endpoint.toString())::get)
                .fetch(object, RepoCredential.ANONYMOUS);

        assertThat(seen).hasSize(3);
        assertThat(seen.subList(0, 2)).allSatisfy(h -> assertThat(h.toString()).doesNotContain("AMBIENTAK", "sts"));
        assertThat(seen.get(2).toString()).contains("Credential=AMBIENTAK/");
    }

    /** A region a project names cannot turn AWS's host into another's, to which this machine's keys would go. */
    @Test
    void a_region_names_no_other_host() {
        var chain = new AwsCredentialChain(k -> null, Path.of("/nonexistent"));
        for (String region : List.of("evil.example/", "evil.example#", "x@evil.example/", "us-east-1.evil.example")) {
            var cfg = new ObjectStoreConfig(region, null, null, null, null);
            assertThatThrownBy(() -> S3Transport.forS3(new Http(), cfg, chain, k -> null))
                    .as(region)
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessageContaining(region);
        }
    }

    @Test
    void anonymous_when_no_credentials_sends_no_authorization() throws Exception {
        AtomicReference<String> auth = new AtomicReference<>();
        auth.set("unset");
        server.createContext("/public/x.jar", ex -> {
            auth.set(ex.getRequestHeaders().getFirst("Authorization"));
            ex.sendResponseHeaders(200, 0);
            ex.close();
        });

        S3Transport anon = new S3Transport(
                new Http(), endpoint, "us-east-1", Optional.empty(), () -> Instant.parse("2015-08-30T12:36:00Z"));
        anon.fetch(URI.create("s3://public/x.jar"), RepoCredential.ANONYMOUS);
        assertThat(auth.get()).isNull(); // no Authorization header on unsigned requests
    }
}
