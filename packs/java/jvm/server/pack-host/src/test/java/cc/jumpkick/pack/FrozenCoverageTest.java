// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A frozen lock that does not cover its manifest is named at plan time: the artifact a row
 * depends on that has no row, or the closure a plugin resolves for the lock that has none.
 */
class FrozenCoverageTest {

    private static final String HEAD = """
            version = 1
            generated-by = "jk 0.70.0"
            resolution-algorithm = "pubgrub-v1"
            jk-min = "0.52.0"

            """;

    private static final String APP = """
            [[artifact]]
            name     = "g:app:jar:"
            version  = "1.0"
            source   = "central+https://repo.maven.apache.org/maven2/"
            checksum = "sha256:0addec670fedcd3f113c5c8091d783280d23f75e3acb841b61a9cdb079376a08"
            scopes   = ["main"]
            deps = [
              "g:lib:jar:@2.0",
            ]

            """;

    private static final String LIB = """
            [[artifact]]
            name     = "g:lib:jar:"
            version  = "2.0"
            source   = "central+https://repo.maven.apache.org/maven2/"
            checksum = "sha256:deeac157c8de6822878d85d0c7bc8467a19cc8484d37788f7804f039dde280b1"
            scopes   = ["main"]

            """;

    @Test
    void a_lock_whose_rows_close_over_their_deps_covers() {
        assertThat(FrozenCoverage.missingRow(LockfileReader.parse(HEAD + APP + LIB), Set.of()))
                .isNull();
    }

    @Test
    void a_dep_without_a_row_is_named_with_the_row_that_needs_it() {
        Lockfile lock = LockfileReader.parse(HEAD + APP);
        assertThat(FrozenCoverage.missingRow(lock, Set.of()))
                .isEqualTo("it has no row for g:lib, which g:app 1.0 depends on");
        assertThat(FrozenCoverage.refusal("app", FrozenCoverage.missingRow(lock, Set.of())))
                .isEqualTo("jk-lock.toml does not cover app's jk.toml: it has no row for g:lib, which g:app 1.0"
                        + " depends on; run `jk lock` to complete it");
    }

    /** {@code g:fx}'s jar, depending on its platform jars, and one row per {@code platforms} entry. */
    private static Lockfile platformLock(String... platforms) {
        StringBuilder deps = new StringBuilder();
        StringBuilder rows = new StringBuilder();
        for (String p : platforms) {
            deps.append("  \"g:fx:jar:").append(p).append("@1.0\",\n");
            rows.append("""
                    [[artifact]]
                    name     = "g:fx:jar:%s"
                    version  = "1.0"
                    source   = "central+https://repo.maven.apache.org/maven2/"
                    checksum = "sha256:0addec670fedcd3f113c5c8091d783280d23f75e3acb841b61a9cdb079376a08"
                    scopes   = ["main"]
                    platforms = ["%s"]

                    """.formatted(p, p));
        }
        return LockfileReader.parse(HEAD + """
                [[artifact]]
                name     = "g:fx:jar:"
                version  = "1.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:deeac157c8de6822878d85d0c7bc8467a19cc8484d37788f7804f039dde280b1"
                scopes   = ["main"]
                deps = [
                %s]

                """.formatted(deps) + rows);
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                // locked for, host, the gap or none
                "linux-amd64 darwin-arm64 | darwin-arm64 |",
                "linux-amd64 darwin-arm64 | linux-amd64 |",
                "linux-amd64 | darwin-arm64 | it holds no darwin-arm64 artifact of g:fx, which g:fx 1.0 depends on per"
                        + " platform (it holds linux-amd64's; [java.resolve] lock-platforms names the platforms a"
                        + " lock covers)",
                "linux-amd64 linux-arm64 | windows-arm64 | it holds no windows-arm64 artifact of g:fx, which g:fx 1.0"
                        + " depends on per platform (it holds linux-amd64, linux-arm64's; [java.resolve]"
                        + " lock-platforms names the platforms a lock covers)",
            })
    void a_frozen_build_needs_its_platforms_row(String locked, String host, String gap) {
        Lockfile lock = platformLock(locked.split(" "));
        assertThat(FrozenCoverage.missingPlatform(lock, Platform.parse(host))).isEqualTo(gap);
    }

    @Test
    void a_lock_without_platform_rows_covers_every_host() {
        Lockfile lock = LockfileReader.parse(HEAD + APP + LIB);
        assertThat(FrozenCoverage.missingPlatform(lock, Platform.parse("windows-arm64")))
                .isNull();
        assertThat(FrozenCoverage.missingPlatform(lock, null)).isNull();
    }

    @Test
    void a_host_no_lock_covers_is_refused_once_a_row_is_per_platform() {
        assertThat(FrozenCoverage.missingPlatform(platformLock("linux-amd64"), null))
                .startsWith("this host is no platform a lock covers (linux-amd64, linux-arm64, darwin-amd64,");
    }

    /** A workspace member serves its own coordinate: the lock holds no row for it. */
    @Test
    void a_dep_a_sibling_serves_needs_no_row() {
        assertThat(FrozenCoverage.missingRow(LockfileReader.parse(HEAD + APP), Set.of("g:lib")))
                .isNull();
    }

    @Test
    void a_plugin_closure_without_its_row_is_named(@TempDir Path dir) {
        var quarkus = JkBuildParser.parse("""
                name = "n"
                version = "1"

                [java]
                group = "g"

                [java.quarkus]
                version = "3.40.1"
                """);
        List<PluginContributions.LockClosureDep> closures = PluginContributions.lockClosures(quarkus, dir);
        assertThat(FrozenCoverage.missingClosure(LockfileReader.parse(HEAD + APP + LIB), closures))
                .isEqualTo("it has no quarkus/deployment entries (the closure the quarkus plugin resolves for the"
                        + " lock)");
        assertThat(FrozenCoverage.missingClosure(LockfileReader.parse(HEAD + APP + LIB), List.of()))
                .isNull();
    }
}
