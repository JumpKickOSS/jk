// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.testing.LoopbackHttp;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.Signature;
import java.util.Base64;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;

/** Whether the release site serves a version is answered by its signed checksums alone. */
class ReleaseArtifactsTest {

    private static final String SUMS = "abc123  jk-1.0.0.jar\n";

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private KeyPair pair;

    @BeforeEach
    void key() throws Exception {
        KeyPairGenerator generator = KeyPairGenerator.getInstance("RSA");
        generator.initialize(2048);
        pair = generator.generateKeyPair();
    }

    @Test
    void a_published_version_has_signed_sums_and_an_absent_one_is_not_published() throws Exception {
        http.serve("/1.0.0/SHA256SUMS", SUMS).serve("/1.0.0/SHA256SUMS.sig", sign(SUMS));
        assertThat(ReleaseArtifacts.manifest(site(), "1.0.0", verifier())).isNotNull();

        assertThatThrownBy(() -> ReleaseArtifacts.manifest(site(), "9.9.9", verifier()))
                .isInstanceOf(ReleaseArtifacts.NotPublished.class)
                .hasMessageContaining("no jk 9.9.9 release");
    }

    @Test
    void sums_whose_signature_is_absent_or_not_theirs_are_an_error_not_an_absence() throws Exception {
        http.serve("/1.0.0/SHA256SUMS", SUMS);
        assertThatThrownBy(() -> ReleaseArtifacts.manifest(site(), "1.0.0", verifier()))
                .isInstanceOf(IOException.class)
                .isNotInstanceOf(ReleaseArtifacts.NotPublished.class)
                .hasMessageContaining("release signature");

        http.serve("/1.0.0/SHA256SUMS.sig", sign("other sums\n"));
        assertThatThrownBy(() -> ReleaseArtifacts.manifest(site(), "1.0.0", verifier()))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("refusing this release");
    }

    @Test
    void the_latest_version_is_the_signed_pointers() throws Exception {
        String pointer = "version 1.2.3\nissued 1757700000\n";
        http.serve("/latest/LATEST", pointer + "signature " + sign(pointer) + "\n");
        assertThat(ReleaseArtifacts.latestVersion(site(), verifier())).isEqualTo("1.2.3");
    }

    private URI site() {
        return URI.create(http.baseUrl().replaceAll("/$", ""));
    }

    private ReleaseVerifier verifier() {
        return ReleaseVerifier.of(
                List.of(Base64.getEncoder().encodeToString(pair.getPublic().getEncoded())));
    }

    private String sign(String text) throws Exception {
        Signature signer = Signature.getInstance("SHA256withRSA");
        signer.initSign(pair.getPrivate());
        signer.update(text.getBytes(StandardCharsets.UTF_8));
        return Base64.getEncoder().encodeToString(signer.sign());
    }
}
