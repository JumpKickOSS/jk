// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.repo.RepoGroup;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.concurrent.Callable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The version pinned for a coordinate named without one, from what the repositories advertise. */
class StableVersionsTest {

    private static final String GROUP = "com.acme";

    @TempDir
    Path tmp;

    @Test
    void the_newest_stable_release_wins_over_a_newer_pre_release() throws Exception {
        module("lib", "1.9.0", "1.10.0", "2.0.0-RC1", "1.2.0");

        assertThat(StableVersions.newest(local(), GROUP, "lib")).isEqualTo("1.10.0");
    }

    @Test
    void only_pre_releases_is_refused_naming_the_newest() throws Exception {
        module("lib", "2.0.0-M1", "2.0.0-RC1");

        assertThatThrownBy(() -> StableVersions.newest(local(), GROUP, "lib"))
                .isInstanceOf(IOException.class)
                .hasMessage("com.acme:lib has no stable release; to use the pre-release, pass com.acme:lib:2.0.0-RC1");
    }

    @Test
    void a_coordinate_no_repository_lists_is_refused() {
        assertThatThrownBy(() -> StableVersions.newest(local(), GROUP, "absent"))
                .isInstanceOf(IOException.class)
                .hasMessageStartingWith("no com.acme:absent in the configured repositories; ");
    }

    @Test
    void offline_a_repository_on_disk_still_answers() throws Exception {
        module("lib", "1.0.0", "1.1.0");

        assertThat(offline(() -> StableVersions.newest(local(), GROUP, "lib"))).isEqualTo("1.1.0");
    }

    @Test
    void offline_a_coordinate_only_a_remote_repository_may_serve_is_refused_for_a_version() {
        assertThatThrownBy(
                        () -> offline(() -> StableVersions.newest(repos("https://repo.invalid/maven/"), GROUP, "lib")))
                .isInstanceOf(IOException.class)
                .hasMessage(
                        "jk is offline and the newest version of com.acme:lib is not known: run the same command once"
                                + " without --offline (or JK_OFFLINE), or pass a version as com.acme:lib:<version>");
    }

    private RepoGroup local() throws IOException {
        return repos(Files.createDirectories(tmp.resolve("repo")).toUri().toString());
    }

    /** What a project whose repository for {@code com.acme} is {@code url} asks. */
    private RepoGroup repos(String url) throws IOException {
        Path manifest = tmp.resolve("app/jk.toml");
        Files.createDirectories(manifest.getParent());
        Files.writeString(manifest, """
                name    = "app"
                version = "0.1.0"

                [java]
                group   = "com.example"

                [java.repositories.acme]
                url    = "%s"
                groups = ["com.acme"]
                """.formatted(url));
        return RepoGroupBuilder.buildFor(JkBuildParser.parse(manifest), null, new Cas(tmp.resolve("cas")));
    }

    private static String offline(Callable<String> body) throws Exception {
        return SessionContext.where(
                Session.defaults().withConfig(JkConfig.empty().withOffline(true)), body);
    }

    private void module(String artifact, String... versions) throws IOException {
        Path dir = Files.createDirectories(tmp.resolve("repo/com/acme").resolve(artifact));
        StringBuilder listed = new StringBuilder();
        for (String v : versions) listed.append("<version>").append(v).append("</version>");
        Files.writeString(dir.resolve("maven-metadata.xml"), """
                <metadata>
                  <groupId>com.acme</groupId>
                  <artifactId>%s</artifactId>
                  <versioning><versions>%s</versions></versioning>
                </metadata>
                """.formatted(artifact, listed));
    }

    /** A repository that asks for a login may hold the package: the refusal is what the reader is told. */
    @Test
    void a_repository_that_refuses_is_named_and_nothing_is_said_to_be_missing() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        server.createContext("/", exchange -> {
            exchange.sendResponseHeaders(401, -1);
            exchange.close();
        });
        server.start();
        try {
            RepoGroup repos = repos("http://127.0.0.1:" + server.getAddress().getPort() + "/maven/");
            assertThatThrownBy(() -> StableVersions.newest(repos, GROUP, "lib"))
                    .isInstanceOf(IOException.class)
                    .hasMessageStartingWith("no repository that answered has com.acme:lib; repository acme")
                    .hasMessageContaining("401");
        } finally {
            server.stop(0);
        }
    }
}
