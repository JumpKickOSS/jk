// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import java.net.URI;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class SafeUriTest {

    @Test
    void userinfo_never_survives_into_a_message() {
        assertThat(SafeUri.forMessage(URI.create("https://alice:s3cr3t-token@nexus.example.com/repo/a.jar")))
                .isEqualTo("https://nexus.example.com/repo/a.jar");
        assertThat(SafeUri.forMessage(URI.create("https://ghp_deadbeef@maven.pkg.github.com/acme/lib/1.0/lib.jar")))
                .as("a bare token as the whole userinfo, no colon")
                .isEqualTo("https://maven.pkg.github.com/acme/lib/1.0/lib.jar");
        assertThat(SafeUri.forMessage(URI.create("http://alice:pw@127.0.0.1:8081/x")))
                .as("the port is part of the authority and stays")
                .isEqualTo("http://127.0.0.1:8081/x");
    }

    @Test
    void credential_query_values_are_masked_and_the_rest_is_not() {
        assertThat(SafeUri.forMessage(URI.create("https://h/cb?code=abc123&state=xyz")))
                .isEqualTo("https://h/cb?code=***&state=xyz");
        assertThat(SafeUri.forMessage(URI.create("https://h/p?client_secret=shh&client_id=public")))
                .as("client_id is not a secret; client_secret is")
                .isEqualTo("https://h/p?client_secret=***&client_id=public");
        assertThat(SafeUri.forMessage(URI.create("https://h/p?token=t&access_token=a&refresh_token=r")))
                .isEqualTo("https://h/p?token=***&access_token=***&refresh_token=***");
        assertThat(SafeUri.forMessage(URI.create("https://h/p?Token=T")))
                .as("query names are matched case-insensitively")
                .isEqualTo("https://h/p?Token=***");
        assertThat(SafeUri.forMessage(URI.create("https://h/p?a=1&b=2#frag")))
                .as("nothing to mask, fragment intact")
                .isEqualTo("https://h/p?a=1&b=2#frag");
        assertThat(SafeUri.forMessage(URI.create("https://alice:pw@h/p?token=t#f")))
                .as("both passes compose")
                .isEqualTo("https://h/p?token=***#f");
    }

    @Test
    void pre_signed_and_api_key_query_values_are_masked() {
        assertThat(SafeUri.forMessage(URI.create("https://b.s3.amazonaws.com/x.jar?X-Amz-Algorithm=AWS4-HMAC-SHA256"
                        + "&X-Amz-Credential=AKIA%2F20261120&X-Amz-Security-Token=tok&X-Amz-Signature=abc")))
                .isEqualTo("https://b.s3.amazonaws.com/x.jar?X-Amz-Algorithm=AWS4-HMAC-SHA256"
                        + "&X-Amz-Credential=***&X-Amz-Security-Token=***&X-Amz-Signature=***");
        assertThat(SafeUri.forMessage(URI.create("https://a.blob.core.windows.net/c/x.jar?sv=2024-11-04&sig=s1g")))
                .as("an Azure SAS signature")
                .isEqualTo("https://a.blob.core.windows.net/c/x.jar?sv=2024-11-04&sig=***");
        assertThat(SafeUri.forMessage(URI.create("https://h/p?api_key=k1&apikey=k2&api-key=k3&X-Api-Key=k4")))
                .isEqualTo("https://h/p?api_key=***&apikey=***&api-key=***&X-Api-Key=***");
        assertThat(SafeUri.forMessage(URI.create("https://h/p?signed=1&keys=2")))
                .as("a name that only resembles one is kept")
                .isEqualTo("https://h/p?signed=1&keys=2");
    }

    @Test
    void withoutUserInfo_keeps_a_usable_url_and_its_encoding() {
        URI clean = URI.create("https://nexus.example.com/repo/a%2Bb/1.0/x.jar?q=1");
        assertThat(SafeUri.withoutUserInfo(clean))
                .as("nothing to strip — the same instance, not a re-encoding")
                .isSameAs(clean);

        URI stripped = requireNonNull(
                SafeUri.withoutUserInfo(URI.create("https://alice:pw@nexus.example.com/repo/a%2Bb/x.jar")));
        assertThat(stripped.toString())
                .as("percent-encoding survives: no decode/re-encode round trip")
                .isEqualTo("https://nexus.example.com/repo/a%2Bb/x.jar");
        assertThat(stripped.getUserInfo()).isNull();
        assertThat(stripped.resolve("../y.jar").toString()).isEqualTo("https://nexus.example.com/repo/y.jar");
    }

    @Test
    void shapes_that_have_no_userinfo_to_strip() {
        assertThat(SafeUri.forMessage((URI) null)).isEqualTo("null");
        assertThat(SafeUri.withoutUserInfo((URI) null)).isNull();
        assertThat(SafeUri.forMessage(URI.create("file:///var/tmp/repo/x.jar")))
                .isEqualTo("file:///var/tmp/repo/x.jar");
        assertThat(SafeUri.forMessage(URI.create("s3://bucket/prefix/x.jar"))).isEqualTo("s3://bucket/prefix/x.jar");
        assertThat(SafeUri.forMessage(URI.create("mailto:dev@example.com")))
                .as("an opaque URI has no authority — the '@' is not a userinfo delimiter")
                .isEqualTo("mailto:dev@example.com");
        assertThat(SafeUri.forMessage(URI.create("https://h/path@with@ats")))
                .as("'@' after the authority ends is path text")
                .isEqualTo("https://h/path@with@ats");
    }

    @ParameterizedTest
    @CsvSource({
        "https://bob:pw@h/x, https://h/x, true",
        "https://ghp_token@h/x, https://h/x, true",
        "https://bob:p/w#1@h/x, https://h/x, true",
        "https://bob:p%zz@h/x, https://h/x, true",
        "https://h/x?private_token=t, https://h/x?private_token=***, true",
        "bob:pw@h/x, h/x, true",
        "ssh://git@h/x.git, ssh://h/x.git, false",
        "ssh://git:pw@h/x.git, ssh://h/x.git, true",
        "git@h:x/y.git, git@h:x/y.git, false",
        "gh:owner/repo@v1, gh:owner/repo@v1, false",
        "https://h/@scope/x, https://h/@scope/x, false",
        "https://h:8443/a@b, https://h:8443/a@b, false",
        "https://h/x@v1, https://h/x@v1, false",
    })
    void a_url_as_a_person_wrote_it(String url, String shown, boolean login) {
        assertThat(SafeUri.forMessage(url)).isEqualTo(shown);
        assertThat(SafeUri.hasLogin(url)).isEqualTo(login);
    }

    @Test
    void every_url_a_text_quotes_loses_its_login() {
        assertThat(SafeUri.inText(
                        "fatal: unable to access 'https://bob:pw@h/x.git/': no; see \"https://t@two/y?token=q\""))
                .isEqualTo("fatal: unable to access 'https://h/x.git/': no; see \"https://two/y?token=***\"");
        assertThat(SafeUri.inText("https://a:b@one,https://c:d@two")).isEqualTo("https://one,https://two");
        assertThat(SafeUri.inText("mail bob@example.com")).isEqualTo("mail bob@example.com");
    }
}
