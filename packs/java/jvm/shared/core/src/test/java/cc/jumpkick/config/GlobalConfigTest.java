// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Settled;
import cc.jumpkick.model.RepositorySpec;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Root-level {@code nerd-font} reading from ~/.jk/config.toml, leniently, plus the
 * {@code [repositories]} layer this file shares with the project manifest.
 */
class GlobalConfigTest {

    // Precedence is asserted through nerdFontMode, which is pure. nerdFont() resolves "auto" against
    // the real terminal, so asserting caps through it would make the test a property of this machine.

    @Test
    void mirrors_maps_each_tool_to_its_base(@TempDir Path dir) throws IOException {
        Path file = dir.resolve("config.toml");
        Files.writeString(file, """
                [mirrors]
                kotlin = "https://nexus.corp/kotlin/"
                gradle = "${NEXUS}/gradle"
                node = ""
                """);

        assertThat(GlobalConfig.mirrors(file))
                .as("as written, a blank value dropped")
                .containsOnly(
                        Map.entry("kotlin", "https://nexus.corp/kotlin/"), Map.entry("gradle", "${NEXUS}/gradle"));
        assertThat(GlobalConfig.mirrors(dir.resolve("absent.toml"))).isEmpty();
    }

    /** The user's own config means its own home: {@code file://~/…} is expanded, where it failed as a URI. */
    @Test
    void a_home_relative_file_repository_is_this_users_home(@TempDir Path dir) throws IOException {
        Path file = dir.resolve("config.toml");
        Files.writeString(file, """
                [repositories]
                m2 = "file://~/.m2/repository"
                other = { url = "file:~/repos/other/" }
                """);

        Path home = Path.of(System.getProperty("user.home"));
        assertThat(GlobalConfig.repositories(file))
                .extracting(r -> r.name(), r -> Path.of(r.url()))
                .containsExactly(
                        tuple(
                                "m2",
                                home.resolve(".m2/repository").toAbsolutePath().normalize()),
                        tuple(
                                "other",
                                home.resolve("repos/other").toAbsolutePath().normalize()));
        assertThat(GlobalConfig.repositories(file).get(1).url().toString()).endsWith("/repos/other/");
    }

    // ───────────────────────────────────────────────────────────────
    // The no-ANSI gate: one owner, two predicates

    private static Path write(Path dir, String content) throws IOException {
        Path f = Files.createTempFile(dir, "config", ".toml");
        Files.writeString(f, content);
        return f;
    }

    // ───────────────────────────────────────────────────────────────
    // [repositories]: one reader, two policies
    // ───────────────────────────────────────────────────────────────

    /**
     * The user-config layer and the project manifest read the same table with the same reader
     * ({@link RepositoryToml#repositories}), differing only in {@link RepositoryToml.OnBad}. The
     * same text therefore yields the same {@link RepositorySpec} on both sides.
     */
    /**
     * A credential-only table lends its credential to a project that declares the repository and is
     * no repository of its own: every project on the machine would otherwise ask it for everything.
     */
    @Test
    void a_credential_only_table_is_a_credential_not_a_repository(@TempDir Path dir) throws IOException {
        Path config = dir.resolve("config.toml");
        Files.writeString(config, """
                [repositories.corp]
                url = "https://nexus.example.com/repo"

                [repositories.gitlab]
                url = "https://gitlab.example/api/v4/projects/7/packages/maven/"
                credential-only = true
                token = "glpat-test"
                """);

        assertThat(GlobalConfig.repositories(config))
                .extracting(RepositorySpec::name)
                .containsExactly("corp");
        assertThat(GlobalConfig.credentialOnly(config)).singleElement().satisfies(spec -> {
            assertThat(spec.name()).isEqualTo("gitlab");
            assertThat(spec.credentialOpt()).isPresent();
        });
    }

    /** Its claim would hold nothing, so one that is no repository may not carry it. */
    @Test
    void a_credential_only_table_that_guards_something_is_refused(@TempDir Path dir) throws IOException {
        Path config = dir.resolve("config.toml");
        for (String more : List.of(
                "groups = [\"com.acme\"]",
                "blocked = true",
                "releases = false",
                "snapshots = false",
                "allow-unverified = false")) {
            Files.writeString(config, """
                    [repositories.corp]
                    url = "https://nexus.example.com/repo"
                    credential-only = true
                    token = "t"
                    """ + more + "\n");
            assertThatThrownBy(() -> GlobalConfig.repositories(config))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("repositories.corp: a credential-only table")
                    .hasMessageContaining("its " + more.substring(0, more.indexOf(' ')) + " would hold nothing")
                    .hasMessageContaining(config.toString());
        }
    }

    @Test
    void credential_only_in_a_project_manifest_is_refused() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                        name = "demo"

                        [java.repositories.gitlab]
                        url = "https://gitlab.example/maven/"
                        credential-only = true
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("java.repositories.gitlab.credential-only: only in ~/.jk/config.toml");
    }

    @Test
    void a_well_formed_table_reads_identically_in_both_layers(@TempDir Path dir) throws IOException {
        String table = """
                [repositories.internal]
                url = "https://nexus.example.com/repo"
                groups = ["com.acme", "com.acme.*"]
                """;
        Path config = dir.resolve("config.toml");
        Files.writeString(config, table);
        List<RepositorySpec> global = GlobalConfig.repositories(config);
        List<RepositorySpec> project = JkBuildParser.parse(inProject(table)).repositories();

        // Pinned to the declared values, not merely to each other: two readers that both went
        // blank would compare equal and prove nothing.
        assertThat(global).hasSize(1);
        assertThat(global.getFirst().name()).isEqualTo("internal");
        assertThat(global.getFirst().url()).hasToString("https://nexus.example.com/repo");
        assertThat(global.getFirst().groups()).containsExactly("com.acme", "com.acme.*");
        assertThat(project.getFirst().name()).isEqualTo(global.getFirst().name());
        assertThat(project.getFirst().url()).isEqualTo(global.getFirst().url());
        assertThat(project.getFirst().groups()).isEqualTo(global.getFirst().groups());
    }

    /**
     * A table that lies fails in both files, the user's named with its path: a dropped entry would
     * drop the claim it makes. Only a login's lookup reads past it.
     */
    @Test
    void a_malformed_entry_is_rejected_by_the_manifest_and_by_the_user_config(@TempDir Path dir) throws IOException {
        String table = """
                [repositories.good]
                url = "https://ok.example.com/repo"

                [repositories.bad]
                groups = ["com.acme"]
                """;
        Path config = dir.resolve("config.toml");
        Files.writeString(config, table);
        assertThatThrownBy(() -> GlobalConfig.repositories(config))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessage("repositories.bad requires a string `url` field (" + config + ")");
        assertThat(GlobalConfig.readableRepositories(config))
                .extracting(RepositorySpec::name)
                .containsExactly("good");

        assertThatThrownBy(() -> JkBuildParser.parse(inProject(table)))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("repositories.bad");
    }

    /** A plaintext repository without its opt-in is a malformed entry in both files. */
    @Test
    void a_plaintext_repository_without_allow_insecure_is_refused_like_any_bad_entry(@TempDir Path dir)
            throws IOException {
        String table = """
                [repositories.mirror]
                url = "http://nexus.example.com/repo"

                [repositories.allowed]
                url = "http://mirror.example.com/repo"
                allow-insecure = true
                """;
        Path config = dir.resolve("config.toml");
        Files.writeString(config, table);
        assertThatThrownBy(() -> GlobalConfig.repositories(config))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("is plain http; use https or set allow-insecure = true");
        assertThat(GlobalConfig.readableRepositories(config))
                .extracting(RepositorySpec::name)
                .containsExactly("allowed");

        assertThatThrownBy(() -> JkBuildParser.parse(inProject(table)))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("is plain http; use https or set allow-insecure = true");
    }

    /** A pattern that can match no group is refused with what to write, in either file. */
    @Test
    void a_groups_pattern_that_matches_nothing_is_refused_with_the_right_form(@TempDir Path dir) throws IOException {
        Map<String, String> right = Map.of(
                "com.corp*", "write `com.corp`, `com.corp.*` or both",
                "com.corp.**", "write `com.corp`, `com.corp.*` or both",
                "com.corp:lib", "write `com.corp`",
                "com.corp.", "write `com.corp`",
                ".*", "write `*` or a group");
        for (Map.Entry<String, String> bad : right.entrySet()) {
            String table =
                    "[repositories.corp]\nurl = \"https://corp.example.com/m2\"\ngroups = [\"" + bad.getKey() + "\"]\n";
            Path config = dir.resolve("config.toml");
            Files.writeString(config, table);
            assertThatThrownBy(() -> GlobalConfig.repositories(config))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("`" + bad.getKey() + "` matches no group; " + bad.getValue());
            assertThatThrownBy(() -> JkBuildParser.parse(inProject(table)))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining(bad.getValue());
        }
        Path config = dir.resolve("config.toml");
        Files.writeString(
                config,
                "[repositories.corp]\nurl = \"https://corp.example.com/m2\"\n"
                        + "groups = [\"*\", \"com.corp\", \"com.corp.*\", \"corp-lib_2\"]\n");
        assertThat(GlobalConfig.repositories(config).getFirst().groups())
                .containsExactly("*", "com.corp", "com.corp.*", "corp-lib_2");
    }

    /** {@code jk-local} is the first-party install store: reserved in a manifest, ignored globally. */
    @Test
    void the_reserved_name_is_rejected_by_the_manifest_and_skipped_by_the_user_config(@TempDir Path dir)
            throws IOException {
        String table = "[repositories]\njk-local = \"https://elsewhere.example.com/\"\n";
        Path config = dir.resolve("config.toml");
        Files.writeString(config, table);
        assertThat(GlobalConfig.repositories(config)).isEmpty();
        assertThatThrownBy(() -> JkBuildParser.parse(inProject(table)))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("jk-local");
    }

    /**
     * The two {@code ${VAR}} policies, from one {@link RepositoryToml.VarPolicy}. The user layer is
     * lenient — an unset variable stays literal rather than failing a build — while the manifest
     * defers expansion entirely, so a parsed manifest never carries a secret.
     */
    @Test
    void unset_variables_are_left_literal_in_the_user_layer(@TempDir Path dir) throws IOException {
        Path config = dir.resolve("config.toml");
        Files.writeString(config, """
                [repositories.internal]
                url = "https://nexus.example.com/repo"
                token = "${JK_TEST_DEFINITELY_UNSET_TOKEN}"
                """);
        // Read through secret(), not toString(): a credential no longer prints what it holds.
        assertThat(GlobalConfig.repositories(config).getFirst().credentialOpt())
                .get()
                .extracting(c -> ((RepoCredential) c).secret())
                .isEqualTo("${JK_TEST_DEFINITELY_UNSET_TOKEN}");

        var manifest = JkBuildParser.parse("""
                name = "demo"
                [java.repositories.internal]
                url = "https://nexus.example.com/repo"
                token = "${JK_TEST_DEFINITELY_UNSET_TOKEN}"
                """);
        assertThat(manifest.repositories().getFirst().credentialOpt())
                .get()
                .extracting(c -> ((RepoCredential) c).secret())
                .isEqualTo("${JK_TEST_DEFINITELY_UNSET_TOKEN}");
    }

    /**
     * The owner's policies against an injected environment — the build path resolves the layered
     * request env ({@code .env} under shell), so neither STRICT nor LENIENT may be welded to
     * {@code System.getenv}.
     */
    @Test
    void interpolate_resolves_against_an_injected_environment() {
        Function<String, @Nullable String> env = var -> "TOKEN".equals(var) ? "s3cr3t" : null;
        assertThat(RepositoryToml.interpolate(
                        "x-${TOKEN}-y", RepositoryToml.VarPolicy.STRICT, "repositories.corp", env))
                .isEqualTo("x-s3cr3t-y");
        assertThat(RepositoryToml.interpolate("${UNSET}", RepositoryToml.VarPolicy.LENIENT, "repositories.corp", env))
                .isEqualTo("${UNSET}");
        assertThatThrownBy(() -> RepositoryToml.interpolate(
                        "${UNSET}", RepositoryToml.VarPolicy.STRICT, "repositories.corp", env))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("repositories.corp")
                .hasMessageContaining("${UNSET}");
    }

    // ---- [network] ---------------------------------------------------------------------------

    @Test
    void the_network_table_names_a_proxy_an_https_proxy_and_a_bypass_list(@TempDir Path dir) throws IOException {
        NetworkConfig network = GlobalConfig.network(write(dir, """
                [network]
                proxy = "http://proxy.corp:3128"
                https-proxy = "http://proxy.corp:3129"
                no-proxy = ["nexus.corp", ".internal.corp"]
                """));

        assertThat(network.proxy()).isEqualTo("http://proxy.corp:3128");
        assertThat(network.httpsProxy()).isEqualTo("http://proxy.corp:3129");
        assertThat(network.noProxy()).containsExactly("nexus.corp", ".internal.corp");
    }

    @Test
    void the_bypass_list_may_be_the_comma_string_the_environment_variable_takes(@TempDir Path dir) throws IOException {
        NetworkConfig network =
                GlobalConfig.network(write(dir, "[network]\nno-proxy = \"nexus.corp, .internal.corp,\"\n"));

        assertThat(network.proxy()).isNull();
        assertThat(network.noProxy()).containsExactly("nexus.corp", ".internal.corp");
    }

    @Test
    void an_absent_file_table_or_value_is_no_proxy_at_all(@TempDir Path dir) throws IOException {
        assertThat(GlobalConfig.network(dir.resolve("nope.toml"))).isEqualTo(NetworkConfig.EMPTY);
        assertThat(GlobalConfig.network(write(dir, "nerd-font = true\n"))).isEqualTo(NetworkConfig.EMPTY);
        assertThat(GlobalConfig.network(write(dir, "[network]\nproxy = 3128\n")))
                .as("a wrong type is unset, never a failed build")
                .isEqualTo(NetworkConfig.EMPTY);
    }

    @Test
    void the_network_table_is_read_once_per_version_of_the_file(@TempDir Path dir) throws IOException {
        Path file = write(dir, "[network]\nproxy = \"http://proxy.corp:3128\"\n");

        NetworkConfig fresh = GlobalConfig.network(file);
        assertThat(GlobalConfig.network(file))
                .as("a file written inside the settle window is parsed again")
                .isNotSameAs(fresh);

        Settled.aheadForTests(Duration.ofMinutes(1));
        try {
            NetworkConfig first = GlobalConfig.network(file);
            assertThat(GlobalConfig.network(file))
                    .as("an unchanged settled file is answered from the memo, not parsed again")
                    .isSameAs(first);

            Files.writeString(file, "[network]\nproxy = \"http://other-proxy.corp:3128\"\n");
            assertThat(GlobalConfig.network(file).proxy())
                    .as("off a request, an edit is seen by the next ask")
                    .isEqualTo("http://other-proxy.corp:3128");
        } finally {
            Settled.aheadForTests(null);
        }
    }

    @Test
    void within_one_request_the_network_table_is_what_it_was_when_the_request_began(@TempDir Path dir)
            throws IOException {
        Path file = write(dir, "[network]\nproxy = \"http://proxy.corp:3128\"\n");

        inRequest(() -> {
            assertThat(GlobalConfig.network(file).proxy()).isEqualTo("http://proxy.corp:3128");
            try {
                Files.writeString(file, "[network]\nproxy = \"http://other-proxy.corp:3128\"\n");
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
            assertThat(GlobalConfig.network(file).proxy())
                    .as("the proxy selector asks per HTTP request; one request reads the file once")
                    .isEqualTo("http://proxy.corp:3128");
        });
        assertThat(GlobalConfig.network(file).proxy())
                .as("the next request sees the edit")
                .isEqualTo("http://other-proxy.corp:3128");
    }

    /** Run {@code body} the way a real request runs: with an {@link IoLedger} opened around it. */
    private static void inRequest(Runnable body) {
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger).run(() -> {
            try {
                SessionContext.runWhere(Session.defaults().withIo(ledger), body);
            } finally {
                RequestScope.release();
            }
        });
    }

    /** One mistyped entry is dropped on its own; the rest of the table still reads. */
    @Test
    void a_mistyped_mirror_drops_only_itself(@TempDir Path dir) throws IOException {
        Path file = dir.resolve("config.toml");
        Files.writeString(file, """
                [mirrors]
                kotlin = "https://nexus.corp/kotlin/"
                gradle = 3
                """);

        assertThat(GlobalConfig.mirrors(file)).containsOnly(Map.entry("kotlin", "https://nexus.corp/kotlin/"));
    }

    /** A jk.toml whose repositories are {@code table}'s, as the user's config.toml writes them. */
    private static String inProject(String table) {
        return "name = \"demo\"\n" + table.replace("[repositories", "[java.repositories");
    }
}
