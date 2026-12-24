// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.base.FormatExclusions;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@code jk format}'s plan carries what jkd's manifests exclude. The worker once read them itself,
 * through a parser that refuses the {@code [java]} table, and so excluded nothing.
 */
class FormatExclusionsPlanTest {

    @Test
    void aMembersPlanExcludesItsOwnGlobsTheRootsAndItsGeneratedRoots(@TempDir Path tmp) throws Exception {
        Path root = tmp.toRealPath();
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                [java]
                group = "g"
                version = 25
                [workspace]
                members = ["libs/app"]
                [format]
                exclude = ["libs/*/legacy/**"]
                """);
        Path app = Files.createDirectories(root.resolve("libs/app"));
        Files.writeString(app.resolve("jk.toml"), """
                name = "app"
                [java]
                group = "g"
                [java.build]
                generated-src = ["gen"]
                [format]
                exclude = ["src/generated/**"]
                """);
        Members members = new Members(() -> "s");
        assertThat(J.maps(
                        members.read(J.obj("member", "libs/app", "dir", app.toString(), "root", root.toString())),
                        "diagnostics"))
                .isEmpty();

        Map<String, Object> plan = CheckVerbs.format(
                J.obj("members", J.list(J.obj("member", "libs/app", "dir", app.toString()))),
                members,
                new Resolutions(members),
                "code");

        List<Map<String, Object>> actions = J.maps(plan, "actions");
        assertThat(actions).hasSize(1);
        Map<String, Object> spec = J.map(J.map(J.map(actions.getFirst(), "run"), "worker"), "spec");
        FormatExclusions read = CheckVerbs.exclusions(J.maps(spec, "exclusions"));
        assertThat(read.excludes(app.resolve("src/generated/java/Gen.java"))).isTrue();
        assertThat(read.excludes(app.resolve("legacy/Old.java"))).isTrue();
        assertThat(read.excludes(app.resolve("gen/Made.java"))).isTrue();
        assertThat(read.excludes(app.resolve("src/main/java/Keep.java"))).isFalse();
    }
}
