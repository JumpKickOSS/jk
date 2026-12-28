// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.http.Http;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.repo.ReleaseArtifacts;
import cc.jumpkick.repo.ReleaseVerifier;
import cc.jumpkick.testing.DeadEndpoint;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpRequest;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** No request leaves this process on its own once jkd serves fetch/get. */
class JkdHttpTest {

    @AfterEach
    void reset() {
        JkdHttp.through(null);
    }

    @Test
    void everyHttpClientOfTheProcessAsksJkd(@TempDir Path tmp) throws Exception {
        List<String> asked = new ArrayList<>();
        JkdHttp.through(new JkdFetch.Caller() {
            @Override
            public Map<String, Object> fetch(String url, @Nullable String realm) throws IOException {
                asked.add(url);
                if (!url.endsWith("/tool.jar")) return J.obj("notFound", true);
                return J.obj(
                        "path", Files.writeString(tmp.resolve("body"), "jar").toString());
            }
        });
        // A request that went out itself would find a connection dropped.
        try (DeadEndpoint dead = DeadEndpoint.open()) {
            URI tool = dead.uri("/tool.jar");
            assertThat(new Http().get(tool).body()).isEqualTo("jar".getBytes(StandardCharsets.UTF_8));
            // Code of another module, which makes its client itself.
            URI site = dead.uri("");
            assertThatThrownBy(() -> ReleaseArtifacts.manifest(site, "9.9.9", ReleaseVerifier.current(List.of())))
                    .isInstanceOf(ReleaseArtifacts.NotPublished.class);
            assertThat(asked).containsExactly(tool.toString(), site + "/9.9.9/SHA256SUMS");
        }
    }

    /** An offline run's refusal says so, not that an address failed to answer. */
    @Test
    void anOfflineRefusalIsSaidAsOne() throws Exception {
        JkdHttp.through(new JkdFetch.Caller() {
            @Override
            public Map<String, Object> fetch(String url, @Nullable String realm) throws IOException {
                throw new OfflineException(URI.create(url));
            }
        });
        try (DeadEndpoint dead = DeadEndpoint.open()) {
            assertThatThrownBy(() -> new Http().get(dead.uri("/kotlin.zip")))
                    .isInstanceOf(OfflineException.class)
                    .hasMessageStartingWith("jk is offline and ");
        }
    }

    /** Of what a client sets on its request, jkd is told a signature over it, never a login. */
    @Test
    void aSignatureGoesToJkdAndALoginDoesNot() {
        URI object = URI.create("https://s3.eu-west-1.amazonaws.com/bucket/a.jar");
        HttpRequest.Builder request = HttpRequest.newBuilder(object)
                .header("x-amz-date", "20261226T120000Z")
                .header("Accept", "*/*");
        assertThat(JkdHttp.signed(request.copy()
                        .header("Authorization", "AWS4-HMAC-SHA256 Credential=made-up")
                        .build()))
                .containsOnlyKeys("Authorization", "x-amz-date");
        for (String login : List.of("Basic bWFkZTp1cA==", "Bearer AWS4-HMAC-SHA256")) {
            assertThat(JkdHttp.signed(
                            request.copy().header("Authorization", login).build()))
                    .isEmpty();
        }
        assertThat(JkdHttp.signed(request.build())).isEmpty();
    }
}
