// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.JkBuildParserFixtures.PROJECT;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import java.nio.file.Path;
import java.util.List;
import org.assertj.core.groups.Tuple;
import org.junit.jupiter.api.Test;
import org.tomlj.Toml;

class JkBuildParserRepositoryTest {

    @Test
    void parses_repositories_string_and_table_form() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories]
                central = "https://repo.maven.apache.org/maven2/"
                internal = { url = "https://nexus.example/repository/maven-releases/" }
                """);
        assertThat(parsed.repositories()).extracting(r -> r.name()).containsExactlyInAnyOrder("central", "internal");
        // No inline credential on either repo.
        assertThat(parsed.repositories())
                .allSatisfy(r -> assertThat(r.credentialOpt()).isEmpty());
    }

    /** A quoted table key with dots names one repository: {@code [repositories."nexus.internal"]}. */
    @Test
    void a_quoted_dotted_repository_name_is_one_repository() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories."nexus.internal"]
                url = "https://nexus.internal/repository/maven-releases/"
                """);
        assertThat(parsed.repositories())
                .extracting(r -> r.name(), r -> r.url().toString())
                .containsExactly(Tuple.tuple("nexus.internal", "https://nexus.internal/repository/maven-releases/"));
    }

    @Test
    void parses_repository_exclusive_groups() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.central]
                url = "https://repo.maven.apache.org/maven2/"

                [java.repositories.internal]
                url = "https://repo.acme.com/maven"
                groups = ["com.acme", "com.acme.*"]
                """);
        var internal = parsed.repositories().stream()
                .filter(r -> r.name().equals("internal"))
                .findFirst()
                .orElseThrow();
        assertThat(internal.groups()).containsExactly("com.acme", "com.acme.*");
        var central = parsed.repositories().stream()
                .filter(r -> r.name().equals("central"))
                .findFirst()
                .orElseThrow();
        assertThat(central.groups()).isEmpty();
    }

    /**
     * {@code ~} is the home of whoever builds: a project manifest is refused with why and the fix,
     * where it failed later as "URI has an authority component".
     */
    @Test
    void a_home_relative_file_url_is_refused_in_a_project_naming_the_fix() {
        for (String url : List.of("file://~/.m2/repository", "file:~/repo/")) {
            assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                    [java.repositories]
                    mine = "%s"
                    """.formatted(url)))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining(
                            "java.repositories.mine: " + url + " names a directory under the home of whoever builds")
                    .hasMessageContaining("declare it in ~/.jk/config.toml")
                    .hasMessageContaining("Using another project's install");
        }
    }

    @Test
    void repositories_local_install_is_reserved() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories]
                local-install = "https://example.invalid/maven/"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.local-install: name reserved for JumpKick");
    }

    @Test
    void repositories_jk_local_is_reserved() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories]
                jk-local = "https://example.invalid/maven/"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.jk-local: name reserved for JumpKick");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories.jk-local]
                url = "file:///tmp/repo"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.jk-local: name reserved for JumpKick");
    }

    @Test
    void a_plaintext_http_repository_is_refused_by_name_unless_it_allows_insecure() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories.mirror]
                url = "http://nexus.corp.example/maven"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.mirror: http://nexus.corp.example/maven is plain http")
                .hasMessageContaining("allow-insecure = true");
        // The string form has nowhere to put the key, so it is refused the same way.
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories]
                mirror = "http://nexus.corp.example/maven"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.mirror: http://nexus.corp.example/maven is plain http");

        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.mirror]
                url = "http://nexus.corp.example/maven"
                allow-insecure = true
                """);
        assertThat(parsed.repositories().get(0).allowInsecure()).isTrue();
        assertThat(parsed.repositories().get(0).allowUnverified()).isFalse();
    }

    /** A password in a URL is in no refusal of it, nor in what the refusal was caused by. */
    @Test
    void a_refused_url_is_shown_without_its_login() {
        for (String table : List.of(
                "url = \"https://me:s3cret@corp.example/a b\"",
                "url = \"https://me:s3/c#r?et@corp.example/a b\"",
                "url = \"http://me:s3cret@corp.example/a\"",
                "url = \"file://~/me:s3cret@corp\"",
                "url = \"https://corp.example/a\"\npublish-url = \"https://me:s3cret@corp.example/a b\"",
                "url = \"https://corp.example/a\"\npublish-url = \"http://me:s3cret@corp.example/a\"")) {
            assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + "[java.repositories.corp]\n" + table + "\n"))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("corp")
                    .satisfies(e -> {
                        for (Throwable t = e; t != null; t = t.getCause()) {
                            assertThat(String.valueOf(t.getMessage())).doesNotContain("s3", "et@");
                        }
                    });
        }
    }

    /** An explicit {@code false} is kept apart from a key that is not there. */
    @Test
    void a_refused_permission_is_not_an_absent_one() {
        List<RepositorySpec> repositories = JkBuildParser.parse(PROJECT + """
                        [java.repositories.said]
                        url = "https://one.example/m2"
                        allow-unverified = false
                        optional = true

                        [java.repositories.silent]
                        url = "https://two.example/m2"
                        """).repositories();

        assertThat(repositories.get(0).withheld()).containsOnlyKeys(RepositorySpec.Permission.ALLOW_UNVERIFIED);
        assertThat(repositories.get(1).withheld()).isEmpty();
    }

    @Test
    void a_blocked_plaintext_repository_parses_and_a_blocked_one_cannot_also_allow_insecure() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.nm-repo]
                url = "http://repo.numericalmethod.com/maven/"
                blocked = true
                """);
        assertThat(parsed.repositories().get(0).blocked()).isTrue();
        assertThat(parsed.repositories().get(0).allowInsecure()).isFalse();

        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories.nm-repo]
                url = "http://repo.numericalmethod.com/maven/"
                blocked = true
                allow-insecure = true
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.nm-repo sets both blocked and allow-insecure");
    }

    @Test
    void optional_is_parsed_and_defaults_to_false() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories]
                vendor = { url = "https://vendor.example/maven/", optional = true }
                corp = "https://nexus.corp.example/maven/"
                """);
        assertThat(parsed.repositories())
                .extracting(RepositorySpec::name, RepositorySpec::optional)
                .containsExactly(Tuple.tuple("vendor", true), Tuple.tuple("corp", false));
    }

    @Test
    void allow_unverified_is_parsed_and_defaults_to_false() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.legacy]
                url = "https://old.example/maven"
                allow-unverified = true

                [java.repositories.plain]
                url = "https://repo.example/maven"
                """);
        assertThat(parsed.repositories())
                .extracting(r -> r.name(), r -> r.allowUnverified())
                .containsExactly(Tuple.tuple("legacy", true), Tuple.tuple("plain", false));
    }

    @Test
    void the_release_and_snapshot_policies_default_to_maven_s_and_a_repository_must_serve_something() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories]
                plain = "https://repo.example/maven"
                nightly = { url = "https://repo.example/snapshots", releases = false }
                stable = { url = "https://repo.example/releases", snapshots = false }
                """);
        assertThat(parsed.repositories())
                .extracting(r -> r.name(), r -> r.releases(), r -> r.snapshots())
                .containsExactly(
                        Tuple.tuple("plain", true, true),
                        Tuple.tuple("nightly", false, true),
                        Tuple.tuple("stable", true, false));
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories.idle]
                url = "https://repo.example/maven"
                releases = false
                snapshots = false
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.idle serves neither releases nor snapshots");
    }

    @Test
    void the_trust_keys_are_refused_on_central() {
        for (String key : List.of("allow-insecure", "allow-unverified")) {
            assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                    [java.repositories.central]
                    url = "https://repo.maven.apache.org/maven2/"
                    %s = true
                    """.formatted(key)))
                    .as(key)
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("java.repositories.central")
                    .hasMessageContaining("allow-insecure and allow-unverified are not allowed on Maven Central");
        }
    }

    @Test
    void a_trust_key_must_be_a_boolean() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories.mirror]
                url = "https://repo.example/maven"
                allow-unverified = "yes"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.mirror.allow-unverified must be true or false");
    }

    @Test
    void an_unknown_repository_key_fails_the_parse() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                [java.repositories.mirror]
                url = "https://repo.example/maven"
                allow-insecrue = true
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java.repositories.mirror unknown key `allow-insecrue`")
                .hasMessageContaining("allow-insecure");
    }

    @Test
    void parses_inline_token_and_basic_credentials() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.ghp]
                url = "https://maven.pkg.github.com/JumpKickOSS/jk"
                token = "ghp_literaltoken"

                [java.repositories.nexus]
                url = "https://nexus.example/repository/maven-releases/"
                username = "deployer"
                password = "s3cr3t"
                """);

        var ghp = parsed.repositories().stream()
                .filter(r -> r.name().equals("ghp"))
                .findFirst()
                .orElseThrow();
        assertThat(ghp.credentialOpt()).contains(new RepoCredential.Bearer("ghp_literaltoken"));

        var nexus = parsed.repositories().stream()
                .filter(r -> r.name().equals("nexus"))
                .findFirst()
                .orElseThrow();
        assertThat(nexus.credentialOpt()).contains(new RepoCredential.Basic("deployer", "s3cr3t"));
    }

    @Test
    void parses_object_store_config_for_s3_repo() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.s3-releases]
                url = "s3://acme-artifacts/releases"
                region = "us-west-2"
                endpoint = "https://minio.internal:9000"
                access-key = "AKID"
                secret-key = "SEKRIT"
                """);
        var spec = parsed.repositories().get(0);
        assertThat(spec.objectStoreOpt()).hasValueSatisfying(c -> {
            assertThat(c.region()).isEqualTo("us-west-2");
            assertThat(c.endpoint()).isEqualTo("https://minio.internal:9000");
            assertThat(c.accessKey()).isEqualTo("AKID");
            assertThat(c.secretKey()).isEqualTo("SEKRIT");
            assertThat(c.hasExplicitCredentials()).isTrue();
        });
    }

    @Test
    void object_store_config_absent_when_no_keys() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.plain]
                url = "https://repo.example/maven"
                """);
        assertThat(parsed.repositories().get(0).objectStoreOpt()).isEmpty();
    }

    @Test
    void object_store_keys_keep_their_raw_env_references() {
        // Same contract as credentialsraw out of the parse, expanded by RepoGroupBuilder
        // where the request's environment is in scope. Object-store keys are secrets, so they must
        // not be committed literally — but the parse is not the place to resolve them.
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.s3]
                url = "s3://bucket/maven"
                access-key = "${AWS_KEY}"
                secret-key = "literal-secret"
                """);
        assertThat(parsed.repositories().get(0).objectStoreOpt()).hasValueSatisfying(c -> {
            assertThat(c.accessKey()).isEqualTo("${AWS_KEY}");
            assertThat(c.secretKey()).isEqualTo("literal-secret");
        });
    }

    @Test
    void an_inline_credential_keeps_its_raw_env_reference() {
        // The parse deliberately does NOT interpolateit stays a pure function of the
        // file's bytes, so the memo needs no environment in its key and the engine cannot
        // accidentally resolve against the daemon's environment instead of the caller's.
        // Expansion — and its strictness — is RepoCredentialResolver's job; see
        // RepoCredentialResolverTest.
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.r]
                url = "https://nexus.example/repo/"
                token = "${PATH}"
                """);
        assertThat(parsed.repositories().get(0).credentialOpt()).contains(new RepoCredential.Bearer("${PATH}"));
    }

    @Test
    void an_unset_env_var_no_longer_fails_the_parse() {
        // It fails when the repository is USED, not when a manifest merely mentions it — so a
        // manifest may reference a private mirror this machine has no credentials for.
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.r]
                url = "https://nexus.example/repo/"
                token = "${JK_DEFINITELY_UNSET_VAR_XYZ}"
                """);
        assertThat(parsed.repositories().get(0).credentialOpt())
                .contains(new RepoCredential.Bearer("${JK_DEFINITELY_UNSET_VAR_XYZ}"));
    }

    @Test
    void a_plaintext_repository_on_loopback_needs_no_opt_in() {
        JkBuild b = JkBuildParser.parse(JkBuildParserFixtures.PROJECT + """
                [java.repositories.local]
                url = "http://127.0.0.1:8081/maven"
                [java.repositories.tunnel]
                url = "http://localhost:8082/maven"
                [java.repositories.six]
                url = "http://[::1]:8083/maven"
                """);
        assertThat(b.repositories()).extracting(r -> r.name()).contains("local", "tunnel", "six");
        assertThat(RepositoryToml.loopback("10.0.0.7")).isFalse();
        assertThat(RepositoryToml.loopback("nexus.corp.example")).isFalse();
    }

    @Test
    void publish_url_is_parsed_beside_the_url_and_resolvers_keep_the_url() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                [java.repositories.acme]
                url = "https://maven.acme.dev/"
                publish-url = "s3://acme-maven/"

                [java.repositories.plain]
                url = "https://plain.example/maven/"
                """);
        RepositorySpec acme = parsed.repositories().get(0);
        assertThat(acme.url()).hasToString("https://maven.acme.dev/");
        assertThat(acme.publishUrl()).hasToString("s3://acme-maven/");
        assertThat(acme.publishTarget()).hasToString("s3://acme-maven/");
        RepositorySpec plain = parsed.repositories().get(1);
        assertThat(plain.publishUrl()).isNull();
        assertThat(plain.publishTarget()).isEqualTo(plain.url());
    }

    @Test
    void publish_url_follows_the_url_s_plaintext_rule() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                        [java.repositories.acme]
                        url = "https://maven.acme.dev/"
                        publish-url = "http://nexus.acme.dev/hosted/"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("java.repositories.acme.publish-url: http://nexus.acme.dev/hosted/ is plain http;"
                        + " use https or set allow-insecure = true");
        JkBuild insecure = JkBuildParser.parse(PROJECT + """
                [java.repositories.acme]
                url = "https://maven.acme.dev/"
                publish-url = "http://nexus.acme.dev/hosted/"
                allow-insecure = true
                """);
        assertThat(insecure.repositories().get(0).publishUrl()).hasToString("http://nexus.acme.dev/hosted/");
        JkBuild loopback = JkBuildParser.parse(PROJECT + """
                [java.repositories.acme]
                url = "https://maven.acme.dev/"
                publish-url = "http://127.0.0.1:8081/hosted/"
                """);
        assertThat(loopback.repositories().get(0).publishUrl()).hasToString("http://127.0.0.1:8081/hosted/");
    }

    @Test
    void publish_url_is_refused_on_the_built_in_repositories() {
        for (String builtIn : List.of("central", "google", "jumpkick")) {
            assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                            [java.repositories.%s]
                            url = "https://repo.example/maven/"
                            publish-url = "https://upload.example/maven/"
                            """.formatted(builtIn)))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessage("java.repositories." + builtIn
                            + ".publish-url: not allowed on a built-in repository; declare your own");
        }
    }

    @Test
    void publish_url_must_be_a_string_and_a_project_s_cannot_name_home() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                        [java.repositories.acme]
                        url = "https://maven.acme.dev/"
                        publish-url = 7
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("java.repositories.acme.publish-url must be a URL string");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                        [java.repositories.acme]
                        url = "https://maven.acme.dev/"
                        publish-url = "file://~/repo/"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageStartingWith("java.repositories.acme.publish-url: file://~/repo/ names a directory");
    }

    @Test
    void a_login_lookup_drops_a_repository_whose_publish_url_is_refused() {
        var table = Toml.parse("""
                [repositories.acme]
                url = "https://maven.acme.dev/"
                publish-url = "http://nexus.acme.dev/hosted/"

                [repositories.ok]
                url = "https://ok.example/"
                publish-url = "https://upload.ok.example/"
                """).getTable("repositories");
        assertThat(RepositoryToml.repositories(
                        table, RepositoryToml.VarPolicy.LENIENT, Path.of("config.toml"), RepositoryToml.OnBad.SKIP))
                .extracting(RepositorySpec::name, r -> String.valueOf(r.publishUrl()))
                .containsExactly(Tuple.tuple("ok", "https://upload.ok.example/"));
    }
}
