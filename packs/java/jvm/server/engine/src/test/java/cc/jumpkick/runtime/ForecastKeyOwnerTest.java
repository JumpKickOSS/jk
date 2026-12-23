// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.CompileSupport;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The derived values `jk explain` and the build have to agree on, asserted at the one body that
 * derives each: a value can drift behind a token both sides agree on, and only the body sees it.
 */
class ForecastKeyOwnerTest {

    @Test
    void compile_main_sources_are_the_union_the_build_compiles(@TempDir Path tmp) throws Exception {
        // The other half of the same key: the forecast walked src/main/java only, so a Scala module
        // (whose .scala files ride javac's request through Zinc) and any module with a [java.build]
        // extra-src overlay keyed a source set the build never compiles.
        Path module = Files.createDirectories(tmp.resolve("m"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                [java.build]
                extra-src = ["src/overlay"]
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        Path main = Files.createDirectories(module.resolve("src/main/java"));
        Path overlay = Files.createDirectories(module.resolve("src/overlay"));
        Path scalaRoot = Files.createDirectories(module.resolve("src/main/scala"));
        Path a = Files.writeString(main.resolve("A.java"), "class A {}");
        Path b = Files.writeString(overlay.resolve("B.java"), "class B {}");
        Path c = Files.writeString(scalaRoot.resolve("C.scala"), "class C");

        assertThat(PlannerCompile.javaAndScalaSources(project, module, false, CompileSupport.collectJavaSources(main)))
                .containsExactlyInAnyOrder(a, b, c);
    }
}
