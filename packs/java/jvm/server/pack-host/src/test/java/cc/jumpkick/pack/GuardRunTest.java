// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.eval.TreeCorpus;
import cc.jumpkick.guard.explain.RuleSummaries;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class GuardRunTest {

    @Test
    void aJudgementReportsTheCorpusTheListingsTheBaselineAndTheEvidence(@TempDir Path dir) throws Exception {
        Path root = dir.toAbsolutePath().normalize();
        Files.createDirectories(root.resolve("app/src/main/java/demo"));
        Files.createDirectories(root.resolve("app/target"));
        Files.writeString(root.resolve("jk-guards.toml"), "[guards]\n");
        Path a = Files.writeString(root.resolve("app/src/main/java/demo/A.java"), "class A {}\n");

        Map<String, Object> reads = GuardRun.reads(root, TreeCorpus.scan(root));
        @SuppressWarnings("unchecked")
        List<Object> files = (List<Object>) reads.get("files");
        assertThat(files)
                .contains(a.toString(), root.resolve("jk-guards.toml").toString())
                // absent, and keyed as absent: a baseline written later judges again
                .contains(root.resolve("jk-guards-baseline.toml").toString())
                .doesNotHaveDuplicates();
        @SuppressWarnings("unchecked")
        List<Map<String, Object>> dirs = (List<Map<String, Object>>) reads.get("dirs");
        assertThat(dirs)
                .contains(Map.of("path", root.resolve("app").toString(), "except", List.of("target")))
                .contains(Map.of(
                        "path",
                        RuleSummaries.dir(root).toAbsolutePath().normalize().toString()));
    }

    @Test
    void aCorpusFileWrittenAddedOrRemovedDuringTheRunIsAnotherTree(@TempDir Path dir) throws Exception {
        Path root = dir.toAbsolutePath().normalize();
        Path a = Files.writeString(root.resolve("A.java"), "class A {}\n");
        TreeCorpus.Scan before = TreeCorpus.scan(root);
        assertThat(GuardRun.sameTree(before, TreeCorpus.scan(root))).isTrue();

        Files.setLastModifiedTime(
                a, FileTime.fromMillis(Files.getLastModifiedTime(a).toMillis() + 5_000));
        assertThat(GuardRun.sameTree(before, TreeCorpus.scan(root))).isFalse();

        TreeCorpus.Scan now = TreeCorpus.scan(root);
        Files.writeString(root.resolve("B.java"), "class B {}\n");
        assertThat(GuardRun.sameTree(now, TreeCorpus.scan(root))).isFalse();

        now = TreeCorpus.scan(root);
        Files.createDirectories(root.resolve("src"));
        assertThat(GuardRun.sameTree(now, TreeCorpus.scan(root))).isFalse();

        // Output the walk skips (the run makes the root's target) is no part of the tree the rules read.
        now = TreeCorpus.scan(root);
        Files.createDirectories(root.resolve("target/jk-guards"));
        assertThat(GuardRun.sameTree(now, TreeCorpus.scan(root))).isTrue();
    }

    /** The guard is given the sources the compile was: a plugin step's, and the Kotlin a KSP round wrote. */
    @Test
    void theGeneratedSourcesOfACompileAreTheGuardsInputs() {
        Map<String, Object> compile = J.obj(
                "id",
                "compile",
                "inputs",
                J.list(
                        J.obj("role", "source", "path", "src/main/java/A.java"),
                        J.obj(
                                "role",
                                Plugins.ROLE_GENERATED_SOURCES,
                                "name",
                                "avro",
                                "action",
                                "step",
                                "output",
                                "java"),
                        J.obj("role", Langs.ROLE_CLASSES, "action", "kotlin", "output", "classes")));
        List<Object> actions = J.list(
                J.obj(
                        "id",
                        "kotlin",
                        "inputs",
                        J.list(J.obj("role", Langs.ROLE_KSP_KOTLIN, "action", "ksp", "output", "kotlin"))),
                J.obj(
                        "id",
                        "another",
                        "inputs",
                        J.list(J.obj("role", Langs.ROLE_KSP_KOTLIN, "action", "other", "output", "kotlin"))));

        assertThat(Quality.generated(compile, actions, "app"))
                .containsExactly(
                        J.obj("role", "generated:app", "action", "compile", "output", MemberActions.PROCESSED),
                        J.obj("role", "generated:app", "action", "step", "output", "java"),
                        J.obj("role", "generated:app", "action", "ksp", "output", "kotlin"));
    }
}
