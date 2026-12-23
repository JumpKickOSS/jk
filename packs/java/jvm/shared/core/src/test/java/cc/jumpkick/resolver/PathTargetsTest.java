// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.PathTargets;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A path dependency goes by the coordinate its target publishes, the name its lock row carries. */
class PathTargetsTest {

    @Test
    void a_path_dependency_is_the_coordinate_its_target_publishes(@TempDir Path tmp) throws Exception {
        Path app = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), """
                name = "app"
                version = "1.0"

                [java]
                group = "com.acme"

                [java.dependencies]
                outside = { path = "../outside" }
                foreign = { path = "../foreign" }
                """);
        Path outside = Files.createDirectories(tmp.resolve("outside"));
        Files.writeString(outside.resolve("jk.toml"), """
                name = "published"
                version = "1.0"

                [java]
                group = "com.out"
                """);
        Files.createDirectories(tmp.resolve("foreign"));
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        List<Dependency> declared = build.dependencies().of(Scope.MAIN);

        List<Dependency> named = PathTargets.named(build, app).dependencies().of(Scope.MAIN);

        assertThat(named).hasSize(2);
        assertThat(named).extracting(Dependency::module).contains("com.out:published");
        assertThat(named)
                .filteredOn(d -> !d.module().equals("com.out:published"))
                .as("a target that is no jk project keeps its own name")
                .singleElement()
                .isIn(declared);
    }
}
