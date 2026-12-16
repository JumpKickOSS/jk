// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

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

    /** A workspace member serves its own coordinate: the lock holds no row for it. */
    @Test
    void a_dep_a_sibling_serves_needs_no_row() {
        assertThat(FrozenCoverage.missingRow(LockfileReader.parse(HEAD + APP), Set.of("g:lib")))
                .isNull();
    }

    @Test
    void a_plugin_closure_without_its_row_is_named(@TempDir Path dir) {
        var quarkus = JkBuildParser.parse("""
                group = "g"
                name = "n"
                version = "1"

                [quarkus]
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
