// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ModuleLayoutPluginsTest {

    @Test
    void declared_roots_resolve_extra_src_test_extra_src_and_fixtures(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "0.1.0"

                [java]
                group = "t"
                version = 25

                [java.build]
                extra-src = ["grails-app/services", "missing"]

                [java.test]
                extra-src = ["shared-tests/java", "one/Parser.java"]
                fixtures = "fixtures/java"
                """);
        Files.createDirectories(tmp.resolve("grails-app/services"));
        Files.createDirectories(tmp.resolve("shared-tests/java"));
        Files.createDirectories(tmp.resolve("fixtures/java"));
        Files.writeString(Files.createDirectories(tmp.resolve("one")).resolve("Parser.java"), "class Parser {}");
        JkBuild build = JkBuildParser.parse(tmp.resolve("jk.toml"));

        assertThat(ModuleLayoutPlugins.declaredRoots(tmp, build, false))
                .containsExactly(
                        tmp.resolve("grails-app/services"),
                        tmp.resolve("shared-tests/java"),
                        tmp.resolve("one/Parser.java"),
                        tmp.resolve("fixtures/java"));
        assertThat(ModuleLayoutPlugins.declaredRoots(tmp, build, true))
                .as("test-tier roots are left out of a skip-tests fingerprint")
                .containsExactly(tmp.resolve("grails-app/services"));
    }

    /** A build-logic task keys on each input once: the layout's trees, then the declared roots outside them. */
    @Test
    void fingerprint_roots_are_the_layouts_trees_and_the_declared_roots_outside_them(@TempDir Path tmp)
            throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "0.1.0"

                [java]
                group = "t"
                version = 25

                [java.build]
                extra-src = ["grails-app/services", "src/main/java/demo"]
                """);
        Files.createDirectories(tmp.resolve("grails-app/services"));
        Files.createDirectories(tmp.resolve("src/main/java/demo"));

        List<Path> roots = ModuleLayoutPlugins.fingerprintRoots(tmp, false);
        assertThat(roots).contains(tmp.resolve("grails-app/services"));
        assertThat(roots.stream().filter(tmp.resolve("src/main/java/demo")::startsWith))
                .as("already under a layout tree, walked once")
                .hasSize(1);
        assertThat(roots).doesNotContain(tmp.resolve("src/main/java/demo"));
    }
}
