// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.node;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.DownloadOrigin;
import cc.jumpkick.compat.DownloadOrigins;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.repo.RepoCredentialResolver;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

/**
 * Where Node and npm packages come from: the environment over {@code ~/.jk/config.toml} over a
 * Maven {@code settings.xml} mirror over the public default, and the credential each origin carries.
 */
class NodeSourcesTest {

    @Test
    void an_origin_s_credential_is_sent_to_that_origin_alone() {
        DownloadOrigin registry = new DownloadOrigin(URI.create("https://nexus.corp:8443/npm/"), "nexus.corp:8443");
        Map<String, String> env = Map.of("JK_REPO_NEXUS_CORP_8443_TOKEN", "t0ken");
        Function<URI, Optional<String>> auth = DownloadOrigins.authorization(List.of(registry), resolver(env::get));

        assertThat(auth.apply(URI.create("https://nexus.corp:8443/npm/left-pad/-/left-pad-1.0.0.tgz")))
                .contains("Bearer t0ken");
        assertThat(auth.apply(URI.create("https://nexus.corp:8443/maven/a.jar")))
                .as("another path on the host")
                .isEmpty();
        assertThat(auth.apply(URI.create("https://registry.npmjs.org/left-pad")))
                .isEmpty();
        assertThat(DownloadOrigins.header(new RepoCredential.Basic("u", "p")))
                .contains("Basic " + Base64.getEncoder().encodeToString("u:p".getBytes(StandardCharsets.UTF_8)));
        assertThat(DownloadOrigins.header(RepoCredential.ANONYMOUS)).isEmpty();
    }

    private static RepoCredentialResolver resolver(Function<String, @Nullable String> env) {
        return resolver(env, MavenSettings.empty());
    }

    private static RepoCredentialResolver resolver(Function<String, @Nullable String> env, MavenSettings maven) {
        return RepoCredentialResolver.withEnv(env, maven);
    }
}
