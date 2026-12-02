// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.protocol;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.RepositoryRoute;
import java.io.ByteArrayInputStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A step's spec carries its repositories without logins; the logins the worker hands at run time
 * (in memory, or on a fork's standard input) join each route as the spec is read, and a route
 * the spec gave a credential, or one nothing was handed for, stays as it is.
 */
class StepLoginsTest {

    @AfterEach
    void uninstall() {
        StepLogins.install(null);
    }

    @Test
    void a_handed_login_joins_its_route_as_the_spec_is_read(@TempDir Path dir) throws Exception {
        Path spec = dir.resolve("spec.jsonl");
        Files.write(
                spec,
                new SpecWriter()
                        .op(PluginProtocol.OP_RUN_STEP, "augment", "fixture")
                        .repository(RepositoryRoute.anonymous("corp", URI.create("https://maven.corp.example/r")))
                        .repository(RepositoryRoute.anonymous("gh", URI.create("https://maven.pkg.github.com/acme")))
                        .repository(RepositoryRoute.anonymous("open", URI.create("https://open.example/m2")))
                        .lines(),
                StandardCharsets.UTF_8);
        assertThat(Files.readString(spec)).doesNotContain("fake-pw").doesNotContain("fake-token");

        Map<String, @Nullable String[]> handed = Map.of(
                "corp\nhttps://maven.corp.example/r", new String[] {"ci", "fake-pw"},
                "gh\nhttps://maven.pkg.github.com/acme", new String[] {null, "fake-token"});
        StepLogins.install((id, url) -> handed.get(id + "\n" + url));
        List<RepositoryRoute> routes = PluginSpec.read(spec).repositories();
        assertThat(routes).hasSize(3);
        assertThat(routes.get(0).username()).isEqualTo("ci");
        assertThat(routes.get(0).secret()).isEqualTo("fake-pw");
        assertThat(routes.get(1).bearer()).isTrue();
        assertThat(routes.get(1).secret()).isEqualTo("fake-token");
        assertThat(routes.get(2).anonymous()).isTrue();

        // Nothing installed: the routes are the spec's.
        StepLogins.install(null);
        assertThat(PluginSpec.read(spec).repositories())
                .allSatisfy(r -> assertThat(r.anonymous()).isTrue());
    }

    @Test
    void a_route_the_spec_gave_a_credential_keeps_it() {
        StepLogins.install((id, url) -> new String[] {"other", "other-pw"});
        RepositoryRoute r = new RepositoryRoute("corp", URI.create("https://maven.corp.example/r"), "ci", "own");
        assertThat(StepLogins.withLogin(r)).isSameAs(r);
    }

    @Test
    void a_forks_logins_are_read_from_its_standard_input_and_a_bad_line_is_named_by_its_number() throws Exception {
        String in = StepLogins.line("corp", "https://maven.corp.example/r", "ci", "fake-pw") + "\n\n"
                + StepLogins.line("gh", "https://maven.pkg.github.com/acme", null, "fake-token") + "\n";
        Map<String, @Nullable String[]> read =
                StepLogins.readFrom(new ByteArrayInputStream(in.getBytes(StandardCharsets.UTF_8)));
        assertThat(read.get("corp\nhttps://maven.corp.example/r")).containsExactly("ci", "fake-pw");
        assertThat(read.get("gh\nhttps://maven.pkg.github.com/acme")).containsExactly(null, "fake-token");

        String bad = "{\"id\":\"corp\",\"url\":\"https://x\",\"username\":\"fake-secret-in-text\"}\n";
        assertThatThrownBy(() -> StepLogins.readFrom(new ByteArrayInputStream(bad.getBytes(StandardCharsets.UTF_8))))
                .hasMessageContaining("line 1")
                .hasMessageNotContaining("fake-secret-in-text");
    }
}
