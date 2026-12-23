// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.workspace;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.runtime.BuildGraph;
import cc.jumpkick.runtime.ModuleInputProvenance;
import cc.jumpkick.runtime.PreflightMemo;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A clean preflight verdict means "the artifacts here are the ones these inputs produce", never
 * merely "some artifacts are here". Existence alone cannot carry that: a jar built from other
 * sources exists too, and a module skipped on that basis leaves a stale artifact behind a green
 * build. The provenance record is what separates the two, so these pin both directions of it.
 */
class ModuleInputProvenanceTest {

    @AfterEach
    void tidy() {
        SessionContext.reset();
    }

    private static BuildGraph.Result project(Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
        Path src = tmp.resolve("src/main/java");
        Files.createDirectories(src);
        Files.writeString(src.resolve("App.java"), "class App {}\n");
        Files.createDirectories(BuildLayout.moduleTargetDir(tmp));
        return BuildGraph.resolve(tmp, JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml"))));
    }

    /**
     * A classes transform's output is what the module runs from, and the compile goal rewrites it
     * (a cheaper recompile path): bytes there that are not the recorded ones schedule the module,
     * whose step restores its own output. A record taken before the tree was covered schedules it
     * once too.
     */
    @Test
    void a_rewritten_classes_transform_output_schedules_the_module(@TempDir Path tmp) throws Exception {
        BuildGraph.Result graph = project(tmp);
        BuildGraph.BuildUnit unit = graph.topoOrder().getFirst();
        Path module = tmp.toAbsolutePath().normalize();
        Path transformed = BuildLayout.of(tmp, unit.manifest())
                .pluginStepScratch("binding")
                .resolve("classes");
        Path binding = Files.createDirectories(transformed).resolve("Binding.class");
        Files.write(binding, new byte[] {1, 2, 3});
        ModuleInputProvenance.RunTrees runTrees = (build, layout) -> List.of(transformed);
        var fps = PreflightMemo.snapshotFingerprints(graph, false);
        String fp = fps.fingerprints().get(module);

        ModuleInputProvenance.record(tmp, graph, fps.fingerprints());
        assertThat(ModuleInputProvenance.outputsFromOtherInputs(tmp, module, unit.manifest(), fp, runTrees))
                .as("a record that never covered the tree vouches for none of it")
                .isTrue();

        ModuleInputProvenance.record(tmp, graph, fps.fingerprints(), runTrees);
        assertThat(ModuleInputProvenance.outputsFromOtherInputs(tmp, module, unit.manifest(), fp, runTrees))
                .isFalse();

        Thread.sleep(20);
        Files.write(binding, new byte[] {7});
        assertThat(ModuleInputProvenance.outputsFromOtherInputs(tmp, module, unit.manifest(), fp, runTrees))
                .as("the recompile's output in place of the build's")
                .isTrue();
    }
}
