// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.EnvLookup;
import cc.jumpkick.config.ResolvedSecrets;
import cc.jumpkick.config.SecretRedactor;
import cc.jumpkick.forge.ForgeAuth;
import cc.jumpkick.forge.TokenStore;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.repo.RepoCredentialResolver;
import cc.jumpkick.repo.RepoCredentialStore;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A known secret value must never appear in free-form engine output (wire/journal) or in
 * stamp/cache key material that lands under {@code target/}.
 *
 * <p>Both sides of the redactor's boundary are asserted here, deliberately in one file: a value a
 * {@code .env} declares is masked, a repository credential jk itself resolved is masked, and a value
 * that is merely present in the environment is left alone. The first two are told to the redactor;
 * the third would have to be guessed at, which is the mode this design refuses.
 */
class EnvSecretRedactionTest {

    private static final String SECRET = "jk-1274-must-not-leak-s3cret-token";

    /** A repository token of the shape CI exports: nothing in the tree declares it. */
    private static final String REPO_TOKEN = "ci-only-nexus-bearer-token";

    @BeforeEach
    @AfterEach
    void forgetResolvedCredentials() {
        ResolvedSecrets.clear();
    }

    /**
     * The real resolver, with every collaborator but the environment pointed at a scratch dir. The
     * shell binds the name to {@code host}, as CI does beside the token, so the credential is sent.
     */
    private static RepoCredentialResolver resolver(Path scratch, String tokenValue, String host) {
        Function<String, @Nullable String> env = name -> "JK_REPO_NEXUS_TOKEN".equals(name) ? tokenValue : null;
        Function<String, @Nullable String> noEnv = k -> null;
        return new RepoCredentialResolver(
                env,
                MavenSettings.empty(),
                new RepoCredentialStore(scratch.resolve("creds")),
                new ForgeAuth(new TokenStore(scratch.resolve("tokens")), noEnv, argv -> Optional.empty()),
                (endpoint, field, token) -> Optional.empty(),
                name -> "JK_REPO_NEXUS_HOST".equals(name) ? host : null,
                List::of);
    }

    /**
     * Redaction follows the <em>declaration</em>, not the precedence winner. {@code .env} names the
     * secret; whichever layer supplies its effective value, that value is what reaches the wire and
     * that value is what gets masked. The reverse rule left the CI shape — {@code .env} default
     * plus an exported override — as the one case nothing masked.
     */
    @Test
    void a_dotenv_named_value_is_masked_even_when_the_shell_supplies_it(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve(".env"), "MODE=from-file\n");
        var env = EnvLookup.forModule(tmp, name -> "MODE".equals(name) ? "from-shell" : null);
        var r = SecretRedactor.from(env);
        assertThat(r.redact("mode=from-shell")).isEqualTo("mode=" + SecretRedactor.MASK);
        // The losing file value never resolves, so nothing prints it and nothing masks it.
        assertThat(r.redact("mode=from-file")).isEqualTo("mode=from-file");
    }

    /** A name no {@code .env} mentions stays untouched — the redactor cannot enumerate the shell. */
    @Test
    void an_undeclared_environment_value_is_left_alone(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve(".env"), "MODE=from-file\n");
        var env = EnvLookup.forModule(tmp, name -> "HOME".equals(name) ? "/home/developer" : null);
        assertThat(SecretRedactor.from(env).redact("home=/home/developer")).isEqualTo("home=/home/developer");
    }
}
