// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.forge.ForgeIdentity;
import cc.jumpkick.forge.ForgeTokens;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.OwnerOnlyFiles;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.RepositorySpec;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.nio.file.attribute.PosixFilePermissions;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.UnaryOperator;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/**
 * File-sourced repository credentials: a {@code ${file:...}} reference in the user's own config, the
 * same reference refused from a project manifest, and the {@code JK_REPO_<ID>_*_FILE} convention.
 */
class RepoCredentialFileSourcesTest {

    private static final URI CORP = URI.create("https://corp.example/maven/");

    @BeforeEach
    @AfterEach
    void forget() {
        RunNotices.clear();
    }

    private static Path secret(Path dir, String name, String body) throws IOException {
        Path file = dir.resolve(name);
        Files.writeString(file, body);
        OwnerOnlyFiles.setOwnerOnly(file, "rw-------");
        return file;
    }

    private static RepoCredentialResolver resolver(
            Path dir, Map<String, String> env, Map<String, String> shell, List<RepositorySpec> user) {
        return new RepoCredentialResolver(
                env::get,
                MavenSettings.empty(),
                ForgeTokens.NONE,
                (ForgeIdentity) (endpoint, field, token) -> Optional.empty(),
                shell::get,
                () -> user);
    }

    private static String warningsFrom(Runnable body) {
        var err = new ByteArrayOutputStream();
        Log.install(
                new PrintStream(err, true, StandardCharsets.UTF_8), System.Logger.Level.INFO, UnaryOperator.identity());
        try {
            SessionContext.runWhere(Session.defaults(), body);
        } finally {
            Log.install(System.err, System.Logger.Level.INFO, UnaryOperator.identity());
        }
        return err.toString(StandardCharsets.UTF_8);
    }

    @Test
    void a_user_config_file_reference_authenticates_and_follows_rotation(@TempDir Path dir) throws IOException {
        Path token = secret(dir, "corp-token", "first-token\n");
        var declared = new RepoCredential.Bearer("${file:" + token + "}");
        var r = resolver(dir, Map.of(), Map.of(), List.of(new RepositorySpec("corp", CORP, declared)));

        assertThat(r.resolve("corp", CORP, Optional.of(declared))).isEqualTo(new RepoCredential.Bearer("first-token"));

        Files.writeString(token, "rotated-token-2\n");
        Files.setLastModifiedTime(token, FileTime.from(Instant.now().plusSeconds(5)));
        assertThat(r.resolve("corp", CORP, Optional.of(declared)))
                .isEqualTo(new RepoCredential.Bearer("rotated-token-2"));
    }

    /** So that whoever keeps an answer knows when it no longer holds. */
    @Test
    void the_files_a_login_was_read_from_are_named(@TempDir Path dir) throws IOException {
        Path props = secret(dir, "corp.properties", "token=t-1\n");
        var declared = new RepoCredential.Bearer("${file:" + props + "#token}");
        var own = resolver(dir, Map.of(), Map.of(), List.of(new RepositorySpec("corp", CORP, declared)));
        assertThat(own.resolve("corp", CORP, Optional.empty())).isEqualTo(new RepoCredential.Bearer("t-1"));
        assertThat(own.files()).containsExactly(props);

        Path token = secret(dir, "ci-token", "ci-secret\n");
        Map<String, String> shell =
                Map.of("JK_REPO_CORP_TOKEN_FILE", token.toString(), "JK_REPO_CORP_HOST", "corp.example");
        var named = resolver(dir, Map.of(), shell, List.of());
        assertThat(named.resolve("corp", CORP, Optional.empty())).isEqualTo(new RepoCredential.Bearer("ci-secret"));
        assertThat(named.files()).containsExactly(token);
    }

    @Test
    void a_project_file_reference_is_refused_with_a_warning_naming_the_scheme(@TempDir Path dir) throws IOException {
        Path token = secret(dir, "corp-token", "must-not-leak");
        var declared = new RepoCredential.Bearer("${file:" + token + "}");
        var r = resolver(dir, Map.of(), Map.of("JK_REPO_CORP_HOST", "corp.example"), List.of());

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("corp", CORP, Optional.of(declared))));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains("jk.toml cannot use ${file:" + token + "}")
                .contains("move the reference to ~/.jk/config.toml")
                .doesNotContain("must-not-leak");
    }

    @Test
    void a_missing_file_is_an_error_naming_the_repository_key(@TempDir Path dir) {
        var declared = new RepoCredential.Bearer("${file:" + dir.resolve("absent") + "}");
        var r = resolver(dir, Map.of(), Map.of(), List.of(new RepositorySpec("corp", CORP, declared)));

        assertThatThrownBy(() -> r.resolve("corp", CORP, Optional.of(declared)))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageStartingWith("repositories.corp.token");
    }

    @Test
    void a_token_file_variable_authenticates_a_bound_repository(@TempDir Path dir) throws IOException {
        Path token = secret(dir, "ci-token", "ci-secret\n");
        var r = resolver(
                dir,
                Map.of(),
                Map.of("JK_REPO_CORP_TOKEN_FILE", token.toString(), "JK_REPO_CORP_HOST", "corp.example"),
                List.of());

        assertThat(r.resolve("corp", CORP, Optional.empty())).isEqualTo(new RepoCredential.Bearer("ci-secret"));
    }

    @Test
    void username_and_password_file_variables_make_a_basic_credential(@TempDir Path dir) throws IOException {
        Path user = secret(dir, "user", "deployer\n");
        Path pass = secret(dir, "pass", "pa55\n");
        var r = resolver(
                dir,
                Map.of(),
                Map.of(
                        "JK_REPO_CORP_USERNAME_FILE", user.toString(),
                        "JK_REPO_CORP_PASSWORD_FILE", pass.toString(),
                        "JK_REPO_CORP_HOST", "corp.example"),
                List.of());

        assertThat(r.resolve("corp", CORP, Optional.empty())).isEqualTo(new RepoCredential.Basic("deployer", "pa55"));
    }

    @Test
    void a_token_and_a_token_file_both_set_is_an_error(@TempDir Path dir) throws IOException {
        Path token = secret(dir, "ci-token", "ci-secret");
        var r = resolver(
                dir,
                Map.of("JK_REPO_CORP_TOKEN", "direct"),
                Map.of("JK_REPO_CORP_TOKEN_FILE", token.toString(), "JK_REPO_CORP_HOST", "corp.example"),
                List.of());

        assertThatThrownBy(() -> r.resolve("corp", CORP, Optional.empty()))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("JK_REPO_CORP_TOKEN and JK_REPO_CORP_TOKEN_FILE are both set");
    }

    /** Windows has no group or other read bit, so jk checks nothing there. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_token_file_others_can_read_is_refused(@TempDir Path dir) throws IOException {
        Path token = secret(dir, "ci-token", "ci-secret");
        Files.setPosixFilePermissions(token, PosixFilePermissions.fromString("rw-r-----"));
        var r = resolver(
                dir,
                Map.of(),
                Map.of("JK_REPO_CORP_TOKEN_FILE", token.toString(), "JK_REPO_CORP_HOST", "corp.example"),
                List.of());

        assertThatThrownBy(() -> r.resolve("corp", CORP, Optional.empty()))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageStartingWith("JK_REPO_CORP_TOKEN_FILE")
                .hasMessageContaining("chmod 600 " + token);
    }
}
