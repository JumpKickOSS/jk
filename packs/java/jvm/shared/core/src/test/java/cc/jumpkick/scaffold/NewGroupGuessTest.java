// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.scaffold;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.testing.ShortTempDirs;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class NewGroupGuessTest {

    @Test
    void github_email_uses_io_github_username() {
        assertThat(NewGroupGuess.groupForEmail("octocat@github.com")).isEqualTo("io.github.octocat");
        assertThat(NewGroupGuess.groupForEmail("Octocat@GitHub.IO")).isEqualTo("io.github.octocat");
    }

    @Test
    void github_noreply_strips_digit_prefix() {
        // GitHub-issued noreply format: <userid>+<username>@users.noreply.github.com
        assertThat(NewGroupGuess.groupForEmail("12345+octocat@users.noreply.github.com"))
                .isEqualTo("io.github.octocat");
    }

    @Test
    void wellknown_free_mail_collapses_to_example() {
        assertThat(NewGroupGuess.groupForEmail("alice@gmail.com")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("alice@hotmail.com")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("alice@outlook.com")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("alice@proton.me")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("alice@yahoo.com")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("alice@icloud.com")).isEqualTo("com.example");
    }

    @Test
    void custom_domain_reverses_to_group() {
        assertThat(NewGroupGuess.groupForEmail("ada@widgetco.com")).isEqualTo("com.widgetco");
        assertThat(NewGroupGuess.groupForEmail("user@team.example.co.uk")).isEqualTo("uk.co.example.team");
    }

    @Test
    void digit_leading_label_is_underscored() {
        // "3com" is a real historical company; the reverse must yield a valid
        // Java identifier segment (so the package compiles).
        assertThat(NewGroupGuess.groupForEmail("user@3com.com")).isEqualTo("com._3com");
    }

    @Test
    void malformed_email_falls_back() {
        assertThat(NewGroupGuess.groupForEmail("noatsign")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("@nopart.com")).isEqualTo("com.example");
        assertThat(NewGroupGuess.groupForEmail("local@")).isEqualTo("com.example");
    }

    @Test
    void reads_user_email_from_repo_gitconfig(@TempDir Path tempDir) throws IOException {
        var repo = tempDir.resolve("project");
        Files.createDirectories(repo);
        Files.writeString(repo.resolve(".gitconfig"), """
                [user]
                    name = Alice
                    email = alice@widgetco.com
                """);
        assertThat(NewGroupGuess.guess(repo, tempDir.resolve("home"))).isEqualTo("com.widgetco");
    }

    @Test
    void repo_local_git_config_wins_over_home_gitconfig(@TempDir Path tempDir) throws IOException {
        // `git config user.email` writes .git/config — a repo-local work identity must beat
        // the global personal one.
        var repo = tempDir.resolve("project");
        var home = tempDir.resolve("home");
        Files.createDirectories(repo.resolve(".git"));
        Files.createDirectories(home);
        Files.writeString(repo.resolve(".git/config"), """
                [core]
                    bare = false
                [user]
                    email = work@widgetco.com
                """);
        Files.writeString(home.resolve(".gitconfig"), """
                [user]
                    email = personal@gmail.com
                """);
        assertThat(NewGroupGuess.guess(repo, home)).isEqualTo("com.widgetco");
    }

    @Test
    void repo_local_git_config_wins_over_in_tree_gitconfig(@TempDir Path tempDir) throws IOException {
        var repo = tempDir.resolve("project");
        Files.createDirectories(repo.resolve(".git"));
        Files.writeString(repo.resolve(".git/config"), """
                [user]
                    email = repo@corp.io
                """);
        Files.writeString(repo.resolve(".gitconfig"), """
                [user]
                    email = tree@other.org
                """);
        assertThat(NewGroupGuess.guess(repo, tempDir.resolve("home"))).isEqualTo("io.corp");
    }

    @Test
    void walks_up_to_find_gitconfig(@TempDir Path tempDir) throws IOException {
        var nested = tempDir.resolve("a/b/c");
        Files.createDirectories(nested);
        Files.writeString(tempDir.resolve(".gitconfig"), """
                [user]
                    email = bob@example.org
                """);
        assertThat(NewGroupGuess.guess(nested, tempDir.resolve("home"))).isEqualTo("org.example");
    }

    @Test
    void falls_back_to_home_gitconfig(@TempDir Path tempDir) throws IOException {
        // `work` must be walk-clean: readEmail walks its ancestors to the filesystem root, and a
        // @TempDir under the checkout would hit the repo's (or the dev's ~/.gitconfig) config before
        // reaching the home fallback.
        var work = walkCleanDir();
        var home = tempDir.resolve("home");
        try {
            Files.createDirectories(home);
            Files.writeString(home.resolve(".gitconfig"), """
                    [user]
                        email = carol@github.com
                    """);
            assertThat(NewGroupGuess.guess(work, home, null)).isEqualTo("io.github.carol");
        } finally {
            Files.deleteIfExists(work);
        }
    }

    /**
     * The account's home, an ancestor of the project when the private home is elsewhere (on Windows
     * the temporary directory is in the profile): its {@code .gitconfig} is not read as the
     * project's; the private home's is.
     */
    @Test
    void the_walk_passes_the_accounts_home_by(@TempDir Path tempDir) throws IOException {
        var account = walkCleanDir();
        var work = account.resolve("AppData/Local/Temp/project");
        var home = tempDir.resolve("private");
        Files.createDirectories(work);
        Files.createDirectories(home);
        Files.writeString(account.resolve(".gitconfig"), """
                [user]
                    email = owner@acme.org
                """);
        Files.writeString(home.resolve(".gitconfig"), """
                [user]
                    email = made-up@users.noreply.github.com
                """);
        assertThat(NewGroupGuess.readEmail(work, home, null, List.of(home, account)))
                .contains("made-up@users.noreply.github.com");
        assertThat(NewGroupGuess.readEmail(work, home, null, List.of(home)))
                .contains("owner@acme.org"); // what the walk read before it knew the account's home
    }

    @Test
    void no_gitconfig_returns_fallback(@TempDir Path tempDir) throws IOException {
        var work = walkCleanDir();
        var home = tempDir.resolve("home");
        try {
            assertThat(NewGroupGuess.guess(work, home, null)).isEqualTo("com.example");
        } finally {
            Files.deleteIfExists(work);
        }
    }

    /** {@code GIT_CONFIG_GLOBAL} names git's user file, and the home's is not read, as git does. */
    @Test
    void the_file_git_config_global_names_stands_for_the_homes(@TempDir Path tempDir) throws IOException {
        var work = walkCleanDir();
        var home = tempDir.resolve("home");
        Path named = tempDir.resolve("sandbox/gitconfig");
        try {
            Files.createDirectories(home);
            Files.writeString(home.resolve(".gitconfig"), "[user]\n    email = carol@github.com\n");
            assertThat(NewGroupGuess.guess(work, home, named)).isEqualTo("com.example");
            Files.createDirectories(named.getParent());
            Files.writeString(named, "[user]\n    email = dave@corp.io\n");
            assertThat(NewGroupGuess.guess(work, home, named)).isEqualTo("io.corp");
        } finally {
            Files.deleteIfExists(work);
        }
    }

    /**
     * The engine's form reads git's user file and walks nothing: the engine's working directory is
     * whichever one it started in, and from a checkout the walk read that repository's .git/config.
     */
    @Test
    void the_form_guess_reads_the_users_file_and_walks_nothing(@TempDir Path tempDir) throws IOException {
        Path home = Files.createDirectories(tempDir.resolve("home"));
        // A repository config right under the home's parent: a walk from anywhere below would read it.
        Files.createDirectories(tempDir.resolve(".git"));
        Files.writeString(tempDir.resolve(".git/config"), "[user]\n    email = dave@corp.io\n");
        assertThat(NewGroupGuess.forUser(home, null)).isEqualTo("com.example");
        Files.writeString(home.resolve(".gitconfig"), "[user]\n    email = carol@github.com\n");
        assertThat(NewGroupGuess.forUser(home, null)).isEqualTo("io.github.carol");
    }

    /** A temp dir whose ancestor chain carries no git config (unlike a @TempDir under the checkout). */
    private static Path walkCleanDir() throws IOException {
        return Files.createTempDirectory(ShortTempDirs.root(), "jk-grp-test-");
    }

    @Test
    void ignores_email_outside_user_section(@TempDir Path tempDir) throws IOException {
        var work = tempDir.resolve("work");
        Files.createDirectories(work);
        Files.writeString(work.resolve(".gitconfig"), """
                [committer]
                    email = ignored@widgetco.com
                [user]
                    email = real@widgetco.com
                """);
        assertThat(NewGroupGuess.guess(work, tempDir.resolve("home"))).isEqualTo("com.widgetco");
    }

    @Test
    void quoted_email_is_unquoted(@TempDir Path tempDir) throws IOException {
        var work = tempDir.resolve("work");
        Files.createDirectories(work);
        Files.writeString(work.resolve(".gitconfig"), """
                [user]
                    email = "user@widgetco.com"
                """);
        assertThat(NewGroupGuess.guess(work, tempDir.resolve("home"))).isEqualTo("com.widgetco");
    }
}
