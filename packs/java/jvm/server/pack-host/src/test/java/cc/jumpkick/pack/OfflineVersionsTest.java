// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A version an offline resolve chose for a floating selector is said to be this machine's newest alone. */
class OfflineVersionsTest {

    @TempDir
    Path dir;

    private final Lockfile lock = Lockfile.EMPTY.withArtifacts(List.of(
            row("com.foo:floating:jar:", "1.4", null),
            row("com.foo:exact:jar:", "1.0", null),
            row("com.foo:managed:jar:", "3.0", "com.foo:the-bom:2.5")));

    @BeforeEach
    void offline() {
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
    }

    @AfterEach
    void online() {
        SessionContext.reset();
    }

    @Test
    void the_floating_ones_are_named_and_no_other() throws Exception {
        assertThat(chosen(null, "https://repo.invalid/maven/"))
                .singleElement()
                .asString()
                .startsWith("jk is offline and ")
                .contains("com.foo:floating 1.4 for `^1.0`", "com.foo:the-bom 2.5 for `^2.0`", "`jk update` online")
                .doesNotContain("exact");
    }

    @Test
    void what_the_lock_before_held_was_not_chosen_now() throws Exception {
        assertThat(chosen(lock, "https://repo.invalid/maven/")).isEmpty();
    }

    @Test
    void a_repository_on_disk_and_an_online_run_know_the_newest() throws Exception {
        assertThat(chosen(null, dir.toUri().toString())).isEmpty();
        SessionContext.reset();
        assertThat(chosen(null, "https://repo.invalid/maven/")).isEmpty();
    }

    private List<String> chosen(Lockfile before, String url) throws Exception {
        Path manifest = dir.resolve("jk.toml");
        Files.writeString(manifest, """
                name = "app"
                version = "0.1.0"

                [java]
                group = "com.example"

                [java.dependencies]
                floating = "com.foo:floating:^1.0"
                exact = "com.foo:exact:=1.0"

                [java.platform-dependencies]
                the-bom = "com.foo:the-bom:^2.0"
                """);
        JkBuild build = JkBuildParser.parse(manifest);
        RepoGroup repos =
                new RepoGroup(List.of(new MavenRepo("r", URI.create(url), new Http(), new Cas(dir.resolve("cas")))));
        return OfflineVersions.chosen(build, dir, lock, before, repos);
    }

    private static Lockfile.Artifact row(String name, String version, String pinnedBy) {
        return new Lockfile.Artifact(
                name, version, "r+https://repo.invalid/maven/", null, null, List.of(Scope.MAIN), List.of(), pinnedBy);
    }
}
