// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class SecretNamesTest {

    @ParameterizedTest
    @ValueSource(
            strings = {
                "nexusPassword",
                "nexus.pw",
                "signing.keyId",
                "systemProp.http.proxyPassword",
                "npm_config__auth",
                "GITHUB_PAT",
                "corpToken",
                "REMOTE_CACHE_KEY",
                "ORG_GRADLE_PROJECT_ossrhPassword"
            })
    void a_credentials_name(String name) {
        assertThat(SecretNames.looksSecret(name)).isTrue();
    }

    @ParameterizedTest
    @ValueSource(
            strings = {"nexusUser", "org.gradle.jvmargs", "AUTHOR", "PWD", "cache-key", "publicKey", "compass", ""})
    void another_name(String name) {
        assertThat(SecretNames.looksSecret(name)).isFalse();
    }
}
