// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a pinned third-party plugin runs on besides its own jar, and the SDK version it is pinned at. */
class PluginSdkFloorTest {

    @TempDir
    Path tmp;

    @Test
    void the_floor_is_the_sdk_then_its_host_at_one_version() {
        assertThat(PluginSdkFloor.floor("0.0.1-sdk-test"))
                .extracting(Coordinate::toGav)
                .containsExactly("cc.jumpkick:jk-plugin-sdk:0.0.1-sdk-test", "cc.jumpkick:jk-host:0.0.1-sdk-test");
    }

    @Test
    void the_floor_s_version_is_the_manifest_s_sdk_else_the_running_jk_s() {
        assertThat(PluginSdkFloor.version(manifest("sdk = \"0.0.1-sdk-test\""))).isEqualTo("0.0.1-sdk-test");
        assertThat(PluginSdkFloor.version(manifest(""))).isEqualTo(JkVersion.VERSION);
        assertThat(PluginSdkFloor.version(null)).isEqualTo(JkVersion.VERSION);
    }

    @Test
    void a_plugin_pinned_from_any_group_but_jk_s_own_needs_the_floor() throws Exception {
        JkBuild build = project("""
                [java.plugins]
                hello = { group = "com.acme", name = "hello-plugin", version = "1.0", sha256 = "%1$s" }
                own   = { group = "cc.jumpkick", name = "jk-lint", version = "1.0", sha256 = "%1$s" }
                """.formatted("ab".repeat(32)));

        assertThat(build.plugins())
                .filteredOn(PluginSdkFloor::needsFloor)
                .singleElement()
                .satisfies(d -> assertThat(d.group()).isEqualTo("com.acme"));
    }

    @Test
    void a_plugin_s_closure_is_what_its_poms_name_at_run_time_without_the_plugin_itself() throws Exception {
        pom("hello-plugin", dependency("runs", "compile") + dependency("checks", "test"));
        pom("runs", dependency("deeper", "runtime"));
        pom("deeper", "");
        RepoGroup repos = RepoGroupBuilder.buildFor(
                project("""
                [java.repositories.acme]
                url    = "%s"
                groups = ["com.acme"]
                """.formatted(tmp.resolve("repo").toUri())), null, new Cas(tmp.resolve("cas")));

        List<ClosureJar> closure =
                PluginSdkFloor.closure(repos, Coordinate.of("com.acme", "hello-plugin", "1.0"), Platform.ALL);

        assertThat(closure)
                .extracting(ClosureJar::toString)
                .containsExactlyInAnyOrder("com.acme:runs:1.0", "com.acme:deeper:1.0");
    }

    @Test
    void a_floor_nothing_serves_is_named_with_its_remedy() {
        assertThat(PluginSdkFloor.missing(
                        "com.acme:hello-plugin:1.0", PluginSdkFloor.floor("9.9").getFirst()))
                .isEqualTo("com.acme:hello-plugin:1.0 needs cc.jumpkick:jk-plugin-sdk:9.9, which no repository serves;"
                        + " add one to [java.repositories] and run jk lock");
    }

    private static PluginDescriptor manifest(String line) {
        return PluginDescriptors.parse("""
                [plugin]
                id      = "hello"
                table   = "hello"
                version = "0.1.0"
                %s
                """.formatted(line), "hello.jar!jk-plugin.toml");
    }

    private JkBuild project(String tables) throws IOException {
        Path manifest = tmp.resolve("app/jk.toml");
        Files.createDirectories(manifest.getParent());
        Files.writeString(manifest, """
                name    = "app"
                version = "0.1.0"

                [java]
                group   = "com.example"

                %s""".formatted(tables));
        return JkBuildParser.parse(manifest);
    }

    private void pom(String artifact, String dependencies) throws IOException {
        Path dir = Files.createDirectories(
                tmp.resolve("repo/com/acme").resolve(artifact).resolve("1.0"));
        Files.writeString(dir.resolve(artifact + "-1.0.pom"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>%s</artifactId>
                  <version>1.0</version>
                  <dependencies>%s</dependencies>
                </project>
                """.formatted(artifact, dependencies));
        Files.writeString(dir.resolve(artifact + "-1.0.jar"), artifact);
    }

    private static String dependency(String artifact, String scope) {
        return "<dependency><groupId>com.acme</groupId><artifactId>" + artifact
                + "</artifactId><version>1.0</version><scope>" + scope + "</scope></dependency>";
    }
}
