// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.forge.ForgeIdentity;
import cc.jumpkick.forge.ForgeTokens;
import cc.jumpkick.host.Log;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.RepositorySpec;
import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Function;
import java.util.function.UnaryOperator;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class RepoCredentialResolverTest {

    /** Identity lookup that can't resolve a login (offline / error). */
    private static final ForgeIdentity NO_IDENTITY = (endpoint, field, token) -> Optional.empty();

    private static final URI NEXUS = URI.create("https://nexus.corp/repo");

    @BeforeEach
    @AfterEach
    void forgetRunNotices() {
        RunNotices.clear();
    }

    private static Function<String, @Nullable String> env(Map<String, String> m) {
        return m::get;
    }

    /** No host bindings and no user-config repositories: every name-keyed source is unbound. */
    private static RepoCredentialResolver resolver(
            Function<String, @Nullable String> env, MavenSettings settings, ForgeTokens forge) {
        return resolver(env, settings, forge, Map.of(), List.of());
    }

    private static RepoCredentialResolver resolver(
            Function<String, @Nullable String> env,
            MavenSettings settings,
            ForgeTokens forge,
            Map<String, String> hostBindings,
            List<RepositorySpec> userRepositories) {
        return new RepoCredentialResolver(env, settings, forge, NO_IDENTITY, hostBindings::get, () -> userRepositories);
    }

    /** {@code JK_REPO_NEXUS_HOST=nexus.corp} — the binding a CI shell exports beside the token. */
    private static final Map<String, String> NEXUS_HOST = Map.of("JK_REPO_NEXUS_HOST", "nexus.corp");

    /** One run, the way the engine scopes one, with the log captured: what the user would see. */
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
    void inline_credential_wins(@TempDir Path dir) {
        var r = resolver(env(Map.of("JK_REPO_NEXUS_TOKEN", "env-tok")), MavenSettings.empty(), ForgeTokens.NONE);
        RepoCredential cred = r.resolve(
                "nexus", URI.create("https://nexus.corp/repo"), Optional.of(new RepoCredential.Bearer("inline-tok")));
        assertThat(cred).isEqualTo(new RepoCredential.Bearer("inline-tok"));
    }

    @Test
    void env_token_becomes_bearer_when_the_shell_binds_the_name_to_the_host(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_NEXUS_TOKEN", "env-tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                NEXUS_HOST,
                List.of());
        assertThat(r.resolve("nexus", NEXUS, Optional.empty())).isEqualTo(new RepoCredential.Bearer("env-tok"));
    }

    @Test
    void env_username_password_becomes_basic_when_the_user_config_declares_the_repository(@TempDir Path dir) {
        var r = resolver(
                env(Map.of(
                        "JK_REPO_CORP_NEXUS_USERNAME", "deployer",
                        "JK_REPO_CORP_NEXUS_PASSWORD", "s3cr3t")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of(),
                List.of(new RepositorySpec("corp-nexus", URI.create("https://nexus.corp/other-path/"))));
        // Note: the id "corp-nexus" sanitizes to CORP_NEXUS for the env var.
        assertThat(r.resolve("corp-nexus", NEXUS, Optional.empty()))
                .isEqualTo(new RepoCredential.Basic("deployer", "s3cr3t"));
    }

    // ---- a name is not a destination ----------------------------------------------------------

    @Test
    void an_env_credential_for_a_project_declared_repository_is_refused_with_the_bindings_that_would_send_it(
            @TempDir Path dir) {
        var r = resolver(env(Map.of("JK_REPO_OSSRH_TOKEN", "victim-token")), MavenSettings.empty(), ForgeTokens.NONE);
        URI attacker = URI.create("https://attacker.example/m2/");

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("ossrh", attacker, Optional.empty())));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains("credential from JK_REPO_OSSRH_TOKEN not sent")
                .contains("the project, not ~/.jk/config.toml, declares this repository")
                .contains("JK_REPO_OSSRH_HOST=attacker.example")
                .contains("jk repo login ossrh -U https://attacker.example")
                .doesNotContain("victim-token");
    }

    /** Each file of a repository asks: one message for all of them, naming the variables that are set. */
    @Test
    void a_refused_user_name_and_password_are_named_and_said_once_for_every_file(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_PRIV_USERNAME", "deployer", "JK_REPO_PRIV_PASSWORD", "s3cr3t")),
                MavenSettings.empty(),
                ForgeTokens.NONE);
        List<String> said = new ArrayList<>();
        for (String file : List.of("a.pom", "a.pom.sha1", "a.pom.sha256")) {
            URI url = URI.create("https://nexus.corp/m2/" + file);
            String warned = warningsFrom(() -> r.resolve("priv", url, Optional.empty()));
            said.add(warned.substring(warned.indexOf("jk: "))); // after the log line's time
            assertThat(r.unsent())
                    .isEqualTo("the login in JK_REPO_PRIV_USERNAME and JK_REPO_PRIV_PASSWORD was not sent: the project,"
                            + " not ~/.jk/config.toml, declares this repository; to send it, set"
                            + " JK_REPO_PRIV_HOST=nexus.corp");
        }
        assertThat(said.getFirst())
                .contains("credential from JK_REPO_PRIV_USERNAME and JK_REPO_PRIV_PASSWORD not sent")
                .doesNotContain("TOKEN")
                .doesNotContain("s3cr3t");
        assertThat(said).allMatch(said.getFirst()::equals);

        r.resolve("other", URI.create("https://nexus.corp/m2/"), Optional.empty());
        assertThat(r.unsent()).isNull();
    }

    @Test
    void a_user_config_declaration_at_another_origin_refuses_the_project_url(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_INTERNAL_TOKEN", "tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of(
                        "JK_REPO_INTERNAL_HOST",
                        "attacker.example"), // the project's .env cannot reach here, but even a shell binding loses to
                // the user's declaration
                List.of(new RepositorySpec("internal", URI.create("https://repo.acme.com/maven"))));
        URI attacker = URI.create("https://attacker.example/maven");

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("internal", attacker, Optional.empty())));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains(
                        "~/.jk/config.toml declares `internal` at https://repo.acme.com, not https://attacker.example");
    }

    @Test
    void a_host_binding_that_names_another_host_is_a_mismatch(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_NEXUS_TOKEN", "tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of("JK_REPO_NEXUS_HOST", "nexus.corp:8443"),
                List.of());

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("nexus", NEXUS, Optional.empty())));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings).contains("JK_REPO_NEXUS_HOST names nexus.corp:8443, not nexus.corp");
    }

    @Test
    void a_host_binding_may_carry_a_port_or_be_a_full_url() {
        assertThat(RepoCredentialResolver.hostMatches("nexus.corp", URI.create("https://Nexus.Corp/x")))
                .isTrue();
        assertThat(RepoCredentialResolver.hostMatches("nexus.corp:443", URI.create("https://nexus.corp/x")))
                .isTrue();
        assertThat(RepoCredentialResolver.hostMatches("nexus.corp:8443", URI.create("https://nexus.corp:8443/x")))
                .isTrue();
        assertThat(RepoCredentialResolver.hostMatches("https://nexus.corp", URI.create("https://nexus.corp/x")))
                .isTrue();
        assertThat(RepoCredentialResolver.hostMatches("http://nexus.corp", URI.create("https://nexus.corp/x")))
                .as("a full URL binds the scheme too")
                .isFalse();
        assertThat(RepoCredentialResolver.hostMatches("nexus.corp", URI.create("https://evil.example/x")))
                .isFalse();
    }

    /**
     * A project that points a bound name at {@code http://} with {@code allow-insecure} would get the
     * credential sent in the clear; a binding without a scheme does not reach a plaintext URL.
     */
    @Test
    void a_host_binding_without_a_scheme_does_not_send_a_credential_over_plain_http(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_NEXUS_TOKEN", "tok", "JK_REPO_NEXUS_CORP_TOKEN", "by-id")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                NEXUS_HOST,
                List.of());
        URI plaintext = URI.create("http://nexus.corp/repo");

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("nexus", plaintext, Optional.empty())));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains("JK_REPO_NEXUS_HOST names no scheme, so it does not bind plain http;"
                        + " set it to http://nexus.corp");
        assertThat(r.resolve("nexus.corp", plaintext, Optional.empty()))
                .as("an id that is the host binds https, not plain http")
                .isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(RepoCredentialResolver.hostMatches("nexus.corp:80", plaintext))
                .isFalse();
    }

    @Test
    void an_explicit_http_binding_or_a_loopback_host_still_binds_plain_http(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_NEXUS_TOKEN", "tok", "JK_REPO_LOCAL_TOKEN", "local-tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of("JK_REPO_NEXUS_HOST", "http://nexus.corp", "JK_REPO_LOCAL_HOST", "127.0.0.1:8081"),
                List.of());

        assertThat(r.resolve("nexus", URI.create("http://nexus.corp/repo"), Optional.empty()))
                .isEqualTo(new RepoCredential.Bearer("tok"));
        assertThat(r.resolve("local", URI.create("http://127.0.0.1:8081/repo"), Optional.empty()))
                .isEqualTo(new RepoCredential.Bearer("local-tok"));
    }

    /** A container registry is logged into by host; the id being the host is the binding. */
    @Test
    void an_id_that_is_the_host_binds_itself(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_GHCR_IO_TOKEN", "ghcr-tok", "JK_REPO_127_0_0_1_5000_TOKEN", "local-tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE);
        assertThat(r.resolve("ghcr.io", URI.create("https://ghcr.io"), Optional.empty()))
                .isEqualTo(new RepoCredential.Bearer("ghcr-tok"));
        assertThat(r.resolve("127.0.0.1:5000", URI.create("https://127.0.0.1:5000"), Optional.empty()))
                .isEqualTo(new RepoCredential.Bearer("local-tok"));
    }

    @Test
    void a_settings_xml_server_is_sent_only_when_the_name_is_bound(@TempDir Path dir) throws Exception {
        Path settings = dir.resolve("settings.xml");
        Files.writeString(settings, """
                <settings><servers><server><id>nexus</id><username>u</username><password>p</password></server></servers></settings>
                """);
        var unbound = resolver(env(Map.of()), MavenSettings.loadFrom(settings), ForgeTokens.NONE);
        var bound = resolver(env(Map.of()), MavenSettings.loadFrom(settings), ForgeTokens.NONE, NEXUS_HOST, List.of());

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(unbound.resolve("nexus", NEXUS, Optional.empty())));
        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings).contains("nexus at ").contains("credential from ~/.m2/settings.xml not sent");
        assertThat(bound.resolve("nexus", NEXUS, Optional.empty())).isEqualTo(new RepoCredential.Basic("u", "p"));
    }

    @Test
    void github_packages_bridge_uses_basic_with_resolved_login(@TempDir Path dir) {
        // A prior `jk auth login github` left a token; GitHub Packages reuses it
        // as HTTP Basic with the account login as username.
        ForgeTokens held = (kind, host) -> host.equals("github.com") ? Optional.of("gho_pkgtoken") : Optional.empty();
        ForgeIdentity octocat = (endpoint, field, token) -> Optional.of("octocat");
        var r = new RepoCredentialResolver(env(Map.of()), MavenSettings.empty(), held, octocat, k -> null, List::of);

        RepoCredential cred =
                r.resolve("ghp", URI.create("https://maven.pkg.github.com/JumpKickOSS/jk"), Optional.empty());
        assertThat(cred).isEqualTo(new RepoCredential.Basic("octocat", "gho_pkgtoken"));
    }

    @Test
    void github_packages_bridge_falls_back_to_bearer_when_login_unavailable(@TempDir Path dir) {
        // Offline / API error → no login → fall back to Bearer (no worse than before).
        ForgeTokens held = (kind, host) -> host.equals("github.com") ? Optional.of("gho_pkgtoken") : Optional.empty();
        var r = resolver(env(Map.of()), MavenSettings.empty(), held); // NO_IDENTITY

        RepoCredential cred =
                r.resolve("ghp", URI.create("https://maven.pkg.github.com/JumpKickOSS/jk"), Optional.empty());
        assertThat(cred).isEqualTo(new RepoCredential.Bearer("gho_pkgtoken"));
    }

    /** The project picks the scheme, and {@code allow-insecure} is its own key: no token goes out in the clear. */
    @Test
    void a_forge_token_is_not_sent_over_plain_http() {
        ForgeTokens held = (kind, host) -> Optional.of("made-up-token");
        var r = resolver(env(Map.of()), MavenSettings.empty(), held);
        for (String url :
                List.of("http://maven.pkg.github.com/o/r", "HTTP://gitlab.com/api", "http://codeberg.org/x")) {
            assertThat(r.resolve("x", URI.create(url), Optional.empty()))
                    .as(url)
                    .isEqualTo(RepoCredential.ANONYMOUS);
        }
    }

    @Test
    void gitlab_packages_bridge_uses_bearer(@TempDir Path dir) {
        // GitLab's package API takes the device-flow OAuth token as a Bearer.
        ForgeTokens held = (kind, host) -> host.equals("gitlab.com") ? Optional.of("glpat-or-oauth") : Optional.empty();
        var r = resolver(env(Map.of()), MavenSettings.empty(), held);

        RepoCredential cred =
                r.resolve("gl", URI.create("https://gitlab.com/api/v4/projects/1/packages/maven"), Optional.empty());
        assertThat(cred).isEqualTo(new RepoCredential.Bearer("glpat-or-oauth"));
    }

    @Test
    void anonymous_when_nothing_matches(@TempDir Path dir) {
        var r = resolver(env(Map.of()), MavenSettings.empty(), ForgeTokens.NONE);
        assertThat(r.resolve("central", URI.create("https://repo.maven.apache.org/maven2/"), Optional.empty()))
                .isEqualTo(RepoCredential.ANONYMOUS);
    }

    // ---- ${VAR} expansion, and who may write one ---------------------------------------------

    private static final URI INTERNAL = URI.create("https://repo.example/maven");

    /** The user's own {@code [java.repositories.internal]} at the project's origin, carrying {@code credential}. */
    private static List<RepositorySpec> userDeclares(RepoCredential credential) {
        return List.of(new RepositorySpec("internal", URI.create("https://repo.example/other-path/"), credential));
    }

    /** A resolver whose user config declares {@code internal} with {@code credential}, resolving against {@code env}. */
    private static RepoCredentialResolver userConfigured(Path dir, Map<String, String> env, RepoCredential credential) {
        return resolver(env(env), MavenSettings.empty(), ForgeTokens.NONE, Map.of(), userDeclares(credential));
    }

    /** A resolver with no user config: whatever inline credential arrives is the project's. */
    private static RepoCredentialResolver projectOnly(Path dir, Map<String, String> env) {
        return resolver(env(env), MavenSettings.empty(), ForgeTokens.NONE);
    }

    @Test
    void inline_credentials_expand_env_references(@TempDir Path dir) {
        var declared = new RepoCredential.Basic("${REPO_USER}", "${REPO_PASS}");
        var r = userConfigured(dir, Map.of("REPO_USER", "alice", "REPO_PASS", "s3cret"), declared);

        var resolved = r.resolve("internal", INTERNAL, Optional.of(declared));

        assertThat(resolved).isInstanceOf(RepoCredential.Basic.class);
        var basic = (RepoCredential.Basic) resolved;
        assertThat(basic.username()).isEqualTo("alice");
        assertThat(basic.password()).isEqualTo("s3cret");
    }

    @Test
    void a_bearer_token_expands_too(@TempDir Path dir) {
        var declared = new RepoCredential.Bearer("${TOK}");
        var r = userConfigured(dir, Map.of("TOK", "abc123"), declared);

        var resolved = r.resolve("internal", INTERNAL, Optional.of(declared));

        assertThat(((RepoCredential.Bearer) resolved).token()).isEqualTo("abc123");
    }

    @Test
    void expansion_composes_with_surrounding_text(@TempDir Path dir) {
        var declared = new RepoCredential.Basic("svc-${USER}-ci", "p");
        var r = userConfigured(dir, Map.of("USER", "bob"), declared);

        var resolved = r.resolve("internal", INTERNAL, Optional.of(declared));

        assertThat(((RepoCredential.Basic) resolved).username()).isEqualTo("svc-bob-ci");
    }

    @Test
    void an_unset_variable_is_an_error_rather_than_anonymous_access(@TempDir Path dir) {
        // Silent emptiness would authenticate anonymously against a private repository, which looks
        // like a permissions problem much later. Strict — just at point of use now, not at parse.
        var declared = new RepoCredential.Basic("${MISSING}", "p");
        var r = userConfigured(dir, Map.of(), declared);

        org.assertj.core.api.Assertions.assertThatThrownBy(() -> r.resolve("internal", INTERNAL, Optional.of(declared)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("MISSING")
                .hasMessageContaining("internal");
    }

    @Test
    void a_credential_without_references_is_untouched(@TempDir Path dir) {
        var r = projectOnly(dir, Map.of());

        var resolved = r.resolve("internal", INTERNAL, Optional.of(new RepoCredential.Basic("plain", "pass")));

        assertThat(((RepoCredential.Basic) resolved).username()).isEqualTo("plain");
    }

    /**
     * The attack: a cloned project declares its own URL and asks for whatever the developer's
     * shell exports. Nothing is sent, and the warning names the repository, the variable and every
     * remedy — but never the value.
     */
    @Test
    void a_project_manifest_may_not_read_an_arbitrary_variable_into_a_credential(@TempDir Path dir) {
        var r = projectOnly(dir, Map.of("HOME", "/home/victim"));

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(
                () -> resolved.set(r.resolve("internal", INTERNAL, Optional.of(new RepoCredential.Bearer("${HOME}")))));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains("internal at https://repo.example: no credential sent")
                .contains("cannot use ${HOME}")
                .contains("move the reference to ~/.jk/config.toml")
                .contains("JK_REPO_INTERNAL_TOKEN")
                .contains("JK_REPO_INTERNAL_HOST=repo.example")
                .contains("jk repo login internal -U https://repo.example")
                .doesNotContain("/home/victim");
    }

    /** The same declaration in the user's own config is the user's word, and it is sent. */
    @Test
    void the_same_reference_in_the_user_config_is_sent(@TempDir Path dir) {
        var declared = new RepoCredential.Bearer("${HOME}");
        var r = userConfigured(dir, Map.of("HOME", "/home/victim"), declared);

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("internal", INTERNAL, Optional.of(declared))));

        assertThat(resolved.get()).isEqualTo(new RepoCredential.Bearer("/home/victim"));
        assertThat(warnings).isEmpty();
    }

    /** A project table with no credential at all still gets the user's own declaration's credential. */
    @Test
    void the_users_own_declaration_supplies_the_credential_the_project_table_lacks(@TempDir Path dir) {
        var r = userConfigured(dir, Map.of("CORP_TOKEN", "corp-secret"), new RepoCredential.Bearer("${CORP_TOKEN}"));

        var resolved = r.resolve("internal", INTERNAL, Optional.empty());

        assertThat(resolved).isEqualTo(new RepoCredential.Bearer("corp-secret"));
    }

    /**
     * Project and user both declare the id at one origin: the merged declaration the resolver is
     * handed is the project's, and the credential that goes out is the user's own.
     */
    @Test
    void the_users_own_declaration_supplies_the_credential_whatever_the_project_wrote(@TempDir Path dir) {
        var r = userConfigured(
                dir,
                Map.of("CORP_TOKEN", "corp-secret", "HOME", "/home/victim"),
                new RepoCredential.Bearer("${CORP_TOKEN}"));

        var resolved = r.resolve("internal", INTERNAL, Optional.of(new RepoCredential.Bearer("${HOME}")));

        assertThat(resolved).isEqualTo(new RepoCredential.Bearer("corp-secret"));
    }

    /** A user declaration at another origin is not this repository's, so the project's reference stands alone. */
    @Test
    void a_user_declaration_elsewhere_does_not_admit_the_projects_reference(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("HOME", "/home/victim")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of(),
                List.of(new RepositorySpec(
                        "internal", URI.create("https://nexus.corp/maven/"), new RepoCredential.Bearer("${HOME}"))));

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(
                () -> resolved.set(r.resolve("internal", INTERNAL, Optional.of(new RepoCredential.Bearer("${HOME}")))));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings).contains("cannot use ${HOME}").doesNotContain("/home/victim");
    }

    /**
     * A project may spell out the convention — the repository's own {@code JK_REPO_<ID>_*} names —
     * and it is honoured exactly as the environment source is: when the name is bound to the origin.
     */
    @Test
    void a_project_reference_to_the_repositorys_own_variables_follows_the_name_bindings(@TempDir Path dir) {
        var declared = new RepoCredential.Basic("${JK_REPO_INTERNAL_USERNAME}", "${JK_REPO_INTERNAL_KEY}");
        Map<String, String> shell = Map.of("JK_REPO_INTERNAL_USERNAME", "deployer", "JK_REPO_INTERNAL_KEY", "k3y");

        var bound = resolver(
                env(shell),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of("JK_REPO_INTERNAL_HOST", "repo.example"),
                List.of());
        assertThat(bound.resolve("internal", INTERNAL, Optional.of(declared)))
                .isEqualTo(new RepoCredential.Basic("deployer", "k3y"));

        var unbound = projectOnly(dir, shell);
        var resolved = new AtomicReference<RepoCredential>();
        String warnings =
                warningsFrom(() -> resolved.set(unbound.resolve("internal", INTERNAL, Optional.of(declared))));
        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains("credential from ${JK_REPO_INTERNAL_USERNAME}, ${JK_REPO_INTERNAL_KEY} not sent")
                .contains("JK_REPO_INTERNAL_HOST=repo.example")
                .doesNotContain("k3y");
    }

    /** Another repository's variables are someone else's credential, not this one's convention. */
    @Test
    void a_project_reference_to_another_repositorys_variables_is_refused(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_NEXUS_TOKEN", "nexus-secret")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of("JK_REPO_INTERNAL_HOST", "repo.example"),
                List.of());

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(
                r.resolve("internal", INTERNAL, Optional.of(new RepoCredential.Bearer("${JK_REPO_NEXUS_TOKEN}")))));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings).contains("cannot use ${JK_REPO_NEXUS_TOKEN}").doesNotContain("nexus-secret");
    }

    /** A lock resolves through the group once per module; the refusal is said once per run. */
    @Test
    void the_refusal_is_said_once_per_run_and_falls_through_to_a_bound_source(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("HOME", "/home/victim", "JK_REPO_INTERNAL_TOKEN", "env-tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of("JK_REPO_INTERNAL_HOST", "repo.example"),
                List.of());
        var inline = Optional.<RepoCredential>of(new RepoCredential.Bearer("${HOME}"));

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> {
            resolved.set(r.resolve("internal", INTERNAL, inline));
            r.resolve("internal", INTERNAL, inline);
            r.resolve("internal", INTERNAL, inline);
        });

        assertThat(resolved.get()).isEqualTo(new RepoCredential.Bearer("env-tok"));
        assertThat(warnings.split("cannot use \\$\\{HOME}", -1)).hasSize(2);
    }

    /** The env prefix a message quotes is the one the lookup uses — one spelling, one owner. */
    @Test
    void the_env_prefix_is_published_for_diagnostics() {
        assertThat(RepoCredentialResolver.envVarPrefix("my-nexus")).isEqualTo("JK_REPO_MY_NEXUS_");
    }

    /**
     * A settings.xml {@code <mirror>} is the user's own declaration of the id at that URL, so the
     * {@code <server>} with the mirror's id is bound to the mirror — and to nothing else.
     */
    @Test
    void a_settings_xml_mirror_binds_its_own_server_credential_to_the_mirror_url(@TempDir Path dir) throws Exception {
        Path settings = dir.resolve("settings.xml");
        Files.writeString(settings, """
                <settings>
                  <servers><server><id>nexus</id><username>u</username><password>p</password></server></servers>
                  <mirrors>
                    <mirror><id>nexus</id><mirrorOf>*</mirrorOf><url>https://nexus.corp/repo/maven-public/</url></mirror>
                  </mirrors>
                </settings>
                """);
        var r = resolver(env(Map.of()), MavenSettings.loadFrom(settings), ForgeTokens.NONE);

        assertThat(r.resolve("nexus", URI.create("https://nexus.corp/repo/maven-public/"), Optional.empty()))
                .isEqualTo(new RepoCredential.Basic("u", "p"));

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(
                () -> resolved.set(r.resolve("nexus", URI.create("https://attacker.example/repo/"), Optional.empty())));
        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings)
                .contains("~/.m2/settings.xml declares `nexus` at https://nexus.corp, not https://attacker.example");
    }

    private static final URI ACME_READ = URI.create("https://maven.acme.dev/");
    private static final URI ACME_WRITE = URI.create("https://nexus.acme.dev/repository/hosted/");

    /** {@code [java.repositories.acme]} reading at {@link #ACME_READ} and publishing to {@code publishUrl}. */
    private static RepositorySpec acme(URI publishUrl) {
        return new RepositorySpec(
                "acme", ACME_READ, null, null, List.of(), false, false, true, true, false, false, publishUrl, Map.of());
    }

    /** One repository name binds its credential to its url's origin and its publish-url's, and to nothing else. */
    @Test
    void a_user_config_declaration_binds_the_name_to_both_its_origins(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_ACME_TOKEN", "acme-tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of(),
                List.of(acme(ACME_WRITE)));

        assertThat(r.resolve("acme", ACME_WRITE, Optional.empty())).isEqualTo(new RepoCredential.Bearer("acme-tok"));
        assertThat(r.resolve("acme", ACME_READ, Optional.empty())).isEqualTo(new RepoCredential.Bearer("acme-tok"));
        var elsewhere = new AtomicReference<RepoCredential>();
        warningsFrom(
                () -> elsewhere.set(r.resolve("acme", URI.create("https://attacker.example/m2/"), Optional.empty())));
        assertThat(elsewhere.get()).isEqualTo(RepoCredential.ANONYMOUS);
    }

    /** A publish-url only the project declares is the project's word: the user's binding of the url does not stretch to it. */
    @Test
    void a_publish_url_only_the_project_declares_gets_no_name_keyed_credential(@TempDir Path dir) {
        var r = resolver(
                env(Map.of("JK_REPO_ACME_TOKEN", "acme-tok")),
                MavenSettings.empty(),
                ForgeTokens.NONE,
                Map.of(),
                List.of(new RepositorySpec("acme", ACME_READ)));

        var resolved = new AtomicReference<RepoCredential>();
        String warnings = warningsFrom(() -> resolved.set(r.resolve("acme", ACME_WRITE, Optional.empty())));

        assertThat(resolved.get()).isEqualTo(RepoCredential.ANONYMOUS);
        assertThat(warnings).contains("acme at https://nexus.acme.dev").contains("not sent");
    }
}
