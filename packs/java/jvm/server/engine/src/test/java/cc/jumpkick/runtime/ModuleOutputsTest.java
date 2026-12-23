// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.host.BuildStamps;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.task.ActionCache;
import cc.jumpkick.task.FreshnessStamp;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The outputs-missing probes. Presence must see class files at ANY package depth: a depth-capped
 * walk missed everything under three segments, so all {@code cc.jumpkick.*} modules read as
 * "outputs missing" and every fully-cached workspace was re-run on every build. Wholeness is
 * judged against the compile record: a tree that lost an output the record owns is missing an
 * output, whatever else it holds.
 */
class ModuleOutputsTest {

    @Test
    void deep_packages_count_as_content(@TempDir Path dir) throws Exception {
        Path classes = dir.resolve("classes/main");
        Path deep = Files.createDirectories(classes.resolve("cc/jumpkick/jsonl/inner"));
        Files.writeString(deep.resolve("Deep.class"), "x");
        assertThat(ModuleOutputs.holdsClassFiles(classes))
                .as("cc/jumpkick/jsonl/inner/Deep.class is content, whatever its depth")
                .isTrue();
    }

    @Test
    void a_main_tree_with_no_output_is_present_only_when_its_compiles_recorded_none(@TempDir Path dir)
            throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        ActionCache ac = new ActionCache(cas, dir.resolve("actions"));
        String sha = cas.hashFromPath(cas.put("bytes".getBytes(StandardCharsets.UTF_8)))
                .orElseThrow();
        ac.storeVerdict("compile-main@x", "classless", Map.of());
        ac.storeWithOutputs("compile-main@y", "classes", Map.of(), Map.of("p/A.class", sha));
        Path classes = Files.createDirectories(dir.resolve("classes/main"));

        assertThat(ModuleOutputs.classesTreePresent(ac, classes, Arrays.asList("classless", null)))
                .as("a compile that wrote no class file leaves its whole tree empty")
                .isTrue();
        assertThat(ModuleOutputs.classesTreePresent(ac, classes, List.of("classes")))
                .as("an empty tree whose record owns a class")
                .isFalse();
        assertThat(ModuleOutputs.classesTreePresent(ac, classes, List.of("no-such-key")))
                .isFalse();
        assertThat(ModuleOutputs.classesTreePresent(ac, classes, Arrays.asList(null, null)))
                .as("no record vouches for an empty tree")
                .isFalse();
        assertThat(ModuleOutputs.classesTreePresent(ac, dir.resolve("absent"), List.of("classless")))
                .as("a wiped tree")
                .isFalse();
        Files.writeString(classes.resolve("manifest.toml"), "copied");
        assertThat(ModuleOutputs.classesTreePresent(null, classes, List.of()))
                .as("a copied resource is an output")
                .isTrue();
    }

    @Test
    void a_tree_is_whole_only_while_every_output_its_record_owns_is_present(@TempDir Path dir) throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        ActionCache ac = new ActionCache(cas, dir.resolve("actions"));
        String sha = cas.hashFromPath(cas.put("bytes".getBytes(StandardCharsets.UTF_8)))
                .orElseThrow();
        ac.storeWithOutputs("compile-main@x", "key-a", Map.of(), Map.of("p/A.class", sha, "p/q/B.class", sha));
        Path classes = Files.createDirectories(dir.resolve("classes/main"));
        Files.createDirectories(classes.resolve("p/q"));
        Files.writeString(classes.resolve("p/A.class"), "bytes");
        Files.writeString(classes.resolve("p/q/B.class"), "bytes");

        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes)).isTrue();
        Files.writeString(classes.resolve("p/Extra.class"), "unowned");
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes))
                .as("extra files are the restore's prune, not this probe's concern")
                .isTrue();

        Files.writeString(classes.resolve("p/q/B.class"), "BYTES");
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes))
                .as("an output with other bytes than the record's")
                .isFalse();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, List.of("key-a"), classes))
                .as("a whole-tree check holds every class to a record")
                .isFalse();
        Files.delete(classes.resolve("p/q/B.class"));
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes))
                .as("a strict subset of the record's outputs")
                .isFalse();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "no-such-key", classes))
                .as("no record: nothing vouches for the tree")
                .isFalse();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, (String) null, classes))
                .isTrue();

        // Through the stamp: the tree's own .jstamp names the key it was compiled under.
        FreshnessStamp.write(
                classes,
                BuildStamps.JAVA,
                "compile-main",
                "key-a",
                List.of(),
                FreshnessStamp.ClasspathTokens.of(List.of()),
                25,
                "");
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes)).isFalse();
        Files.writeString(classes.resolve("p/q/B.class"), "bytes");
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes))
                .as("the whole tree: a class no record owns")
                .isFalse();
        Files.delete(classes.resolve("p/Extra.class"));
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes)).isTrue();
    }

    @Test
    void a_merged_tree_is_held_against_the_records_its_kotlin_and_groovy_stamps_name(@TempDir Path dir)
            throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        ActionCache ac = new ActionCache(cas, dir.resolve("actions"));
        String sha = cas.hashFromPath(cas.put("bytes".getBytes(StandardCharsets.UTF_8)))
                .orElseThrow();
        ac.storeWithOutputs("compile-kotlin@x", "key-k", Map.of(), Map.of("p/K.class", sha));
        ac.storeWithOutputs("compile-groovy@x", "key-g", Map.of(), Map.of("p/G.class", sha));
        Path classes = Files.createDirectories(dir.resolve("classes/main"));
        Files.createDirectories(classes.resolve("p"));
        Files.writeString(classes.resolve("p/K.class"), "bytes");
        Files.writeString(classes.resolve("p/G.class"), "bytes");
        FreshnessStamp.write(
                classes,
                BuildStamps.KOTLIN,
                "compile-kotlin",
                "key-k",
                List.of(),
                FreshnessStamp.ClasspathTokens.of(List.of()),
                25,
                "");
        FreshnessStamp.write(
                classes,
                BuildStamps.GROOVY,
                "compile-groovy",
                "key-g",
                List.of(),
                FreshnessStamp.ClasspathTokens.of(List.of()),
                25,
                "");

        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes)).isTrue();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes, BuildStamps.KOTLIN))
                .isTrue();

        Files.delete(classes.resolve("p/K.class"));
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes, BuildStamps.KOTLIN))
                .as("the Kotlin stamp's record owns K.class")
                .isFalse();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes, BuildStamps.GROOVY))
                .isTrue();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes))
                .as("a tree missing any merged compile's output is not whole")
                .isFalse();

        Files.writeString(classes.resolve("p/K.class"), "bytes");
        Files.delete(classes.resolve("p/G.class"));
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes)).isFalse();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes, BuildStamps.JAVA))
                .as("no Java stamp: nothing to hold the tree against on javac's account")
                .isTrue();
    }

    /**
     * A Kotlin module with a KSP processor (Micronaut's) has the round's bytecode copied
     * into its classes tree beside kotlinc's. The round's record owns it, so the tree is whole, and
     * the second build of a fresh kotlin/micronaut/hello scaffold is not a restore of a tree it
     * called incomplete.
     */
    @Test
    void the_ksp_rounds_bytecode_in_the_tree_is_owned_by_its_record(@TempDir Path dir) throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        ActionCache ac = new ActionCache(cas, dir.resolve("actions"));
        String sha = cas.hashFromPath(cas.put("bytes".getBytes(StandardCharsets.UTF_8)))
                .orElseThrow();
        ac.storeWithOutputs("compile-kotlin@x", "key-k", Map.of(), Map.of("p/Hello.class", sha));
        ac.storeWithOutputs(
                "ksp@x", "key-ksp", Map.of(), Map.of("classes/p/$Hello$Definition.class", sha, "kotlin/p/Gen.kt", sha));
        Path target = dir.resolve("target");
        Path classes = target.resolve("classes");
        Files.createDirectories(classes.resolve("p"));
        Files.writeString(classes.resolve("p/Hello.class"), "bytes");
        Files.writeString(classes.resolve("p/$Hello$Definition.class"), "bytes");
        FreshnessStamp.write(
                classes,
                BuildStamps.KOTLIN,
                "compile-kotlin",
                "key-k",
                List.of(),
                FreshnessStamp.ClasspathTokens.of(List.of()),
                25,
                "");
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes))
                .as("no round stamped: the generated class is no compile's")
                .isFalse();

        Path ksp = Files.createDirectories(target.resolve("ksp"));
        FreshnessStamp.write(
                ksp,
                BuildStamps.KSP,
                "ksp",
                "key-ksp",
                List.of(),
                FreshnessStamp.ClasspathTokens.of(List.of()),
                25,
                "");

        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes))
                .as("the round's record owns its bytecode in the tree")
                .isTrue();
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, Arrays.asList(null, "key-k", null), classes))
                .as("the forecast's question, by the compile keys")
                .isTrue();
        Files.writeString(classes.resolve("p/Stray.class"), "bytes");
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, classes))
                .as("a class neither a compile nor the round wrote is still foreign")
                .isFalse();
    }

    @Test
    void a_whole_verdict_holds_for_the_request_and_a_missing_one_never_does(@TempDir Path dir) throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        ActionCache ac = new ActionCache(cas, dir.resolve("actions"));
        String sha = cas.hashFromPath(cas.put("bytes".getBytes(StandardCharsets.UTF_8)))
                .orElseThrow();
        ac.storeWithOutputs("compile-main@x", "key-a", Map.of(), Map.of("p/A.class", sha, "p/q/B.class", sha));
        Path classes = Files.createDirectories(dir.resolve("classes/main"));
        Files.createDirectories(classes.resolve("p/q"));
        Files.writeString(classes.resolve("p/A.class"), "bytes");
        Files.writeString(classes.resolve("p/q/B.class"), "bytes");

        // Inside one request the first yes is the request's answer: the five arms that ask about
        // the same (key, tree) pair share it, so the record is read and the tree walked once.
        inRequest(() -> {
            assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes)).isTrue();
            Files.delete(classes.resolve("p/q/B.class"));
            assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes))
                    .as("a later arm of the same request gets the remembered yes, not a re-walk")
                    .isTrue();
        });

        // The next request probes afresh, and a no is never remembered: once the module's plan
        // restores the tree its later arms see the restored tree.
        inRequest(() -> {
            assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes))
                    .as("a new request re-reads the tree")
                    .isFalse();
            Files.writeString(classes.resolve("p/q/B.class"), "bytes");
            assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes))
                    .as("the restored tree is whole again within the same request")
                    .isTrue();
        });

        // Off a request every probe is live.
        Files.delete(classes.resolve("p/q/B.class"));
        assertThat(ModuleOutputs.compileOutputsOnDisk(ac, "key-a", classes)).isFalse();
    }

    private interface Body {
        void run() throws Exception;
    }

    /** Run {@code body} the way a real request runs: with an {@link IoLedger} opened around it. */
    private static void inRequest(Body body) throws Exception {
        Request.of(1, new IoLedger()).run(() -> {
            try {
                body.run();
            } finally {
                RequestScope.release();
            }
        });
    }

    @Test
    void empty_or_classless_trees_are_not_content(@TempDir Path dir) throws Exception {
        Path classes = Files.createDirectories(dir.resolve("classes/main"));
        assertThat(ModuleOutputs.holdsClassFiles(classes)).isFalse();
        Files.createDirectories(classes.resolve("cc/jumpkick/only/dirs"));
        Files.writeString(classes.resolve("cc/jumpkick/only/dirs/notes.txt"), "not a class");
        assertThat(ModuleOutputs.holdsClassFiles(classes)).isFalse();
        assertThat(ModuleOutputs.holdsClassFiles(dir.resolve("absent"))).isFalse();
    }

    /**
     * A module with resources and no sources still has outputs a sibling reads: the classes tree
     * its resources are copied into is on every dependent's compile classpath, and its jar is what
     * their package steps read. Both gone while the resources stand is a missing output; a module
     * with neither sources nor resources asks for nothing.
     */
    @Test
    void a_resources_only_modules_tree_and_jar_are_outputs_too(@TempDir Path root) throws Exception {
        Path res = Files.createDirectories(root.resolve("res"));
        Files.writeString(res.resolve("jk.toml"), """
                name    = "res"
                version = "1.0.0"

                [java]
                group   = "com.example"
                version = 25
                """);
        JkBuild build = JkBuildParser.parse(res.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(root, res, build);

        assertThat(ModuleOutputs.packageOutputsMissing(root, res, build))
                .as("no sources, no resources: nothing is produced, so nothing is missing")
                .isFalse();

        Files.createDirectories(res.resolve("src/main/resources"));
        Files.writeString(res.resolve("src/main/resources/hello.txt"), "hello");
        assertThat(ModuleOutputs.packageOutputsMissing(root, res, build))
                .as("resources with no classes tree and no jar")
                .isTrue();

        Files.createDirectories(layout.classesDir());
        Files.writeString(layout.classesDir().resolve("hello.txt"), "hello");
        assertThat(ModuleOutputs.packageOutputsMissing(root, res, build))
                .as("the copied tree without the jar")
                .isTrue();

        Files.createDirectories(layout.mainJar().getParent());
        Files.writeString(layout.mainJar(), "jar");
        assertThat(ModuleOutputs.packageOutputsMissing(root, res, build))
                .as("tree and jar present")
                .isFalse();

        Files.delete(layout.classesDir().resolve("hello.txt"));
        assertThat(ModuleOutputs.packageOutputsMissing(root, res, build))
                .as("an empty tree is a missing tree")
                .isTrue();
    }

    /**
     * An Android module's package step writes its APK and no jar: with the classes tree and the
     * APK in place nothing is missing, so the build's preflight (and the forecast, which asks the
     * same) never reads a second build as a restore. Without the APK it is missing.
     */
    @Test
    void an_android_modules_main_artifact_is_its_apk_not_a_jar(@TempDir Path root) throws Exception {
        Path app = Files.createDirectories(root.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), """
                name    = "demo"
                version = "0.1.0"

                [java]
                group   = "com.example"
                version = 21
                kotlin  = "2.4.21"

                [java.android]
                namespace   = "com.example"
                compile-sdk = 36
                min-sdk     = 24
                """);
        Path src = Files.createDirectories(app.resolve("src/main/kotlin/com/example"));
        Files.writeString(src.resolve("MainActivity.kt"), "package com.example\nclass MainActivity\n");
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(root, app, build);
        Path classes = Files.createDirectories(layout.classesDir().resolve("com/example"));
        Files.write(classes.resolve("MainActivity.class"), new byte[] {(byte) 0xCA, (byte) 0xFE});
        Path apk = layout.mainJar()
                .resolveSibling(layout.mainJar().getFileName().toString().replace(".jar", ".apk"));

        Files.writeString(apk, "apk");
        assertThat(ModuleOutputs.packageOutputsMissing(root, app, build))
                .as("classes and the APK present, no jar: the package step wrote everything it writes")
                .isFalse();
        assertThat(layout.mainJar()).doesNotExist();

        Files.delete(apk);
        assertThat(ModuleOutputs.packageOutputsMissing(root, app, build))
                .as("the APK gone")
                .isTrue();
    }

    /**
     * The test view a tests-enabled build leaves: absent test classes for a module with tests, or
     * an absent fixtures tree for a module whose fixtures root holds sources, each read as a
     * missing output; a module with neither asks for nothing.
     */
    @Test
    void the_test_view_is_missing_when_its_trees_are_empty_and_something_would_fill_them(@TempDir Path root)
            throws Exception {
        Path lib = Files.createDirectories(root.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), """
                name    = "lib"
                version = "1.0.0"

                [java]
                group   = "com.example"
                version = 25

                [java.test]
                fixtures = true
                """);
        JkBuild build = JkBuildParser.parse(lib.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(root, lib, build);

        assertThat(ModuleOutputs.testViewMissing(layout, build, lib, () -> true))
                .as("a module with tests and no test classes on disk")
                .isTrue();
        assertThat(ModuleOutputs.testViewMissing(layout, build, lib, () -> false))
                .as("fixtures declared but the root holds no sources: nothing to restore")
                .isFalse();

        Files.createDirectories(lib.resolve("src/fixtures/java/com/example"));
        Files.writeString(lib.resolve("src/fixtures/java/com/example/Fx.java"), "package com.example; class Fx {}");
        assertThat(ModuleOutputs.testViewMissing(layout, build, lib, () -> false))
                .as("fixture sources with no fixtures tree")
                .isTrue();

        Path fixtures = Files.createDirectories(layout.testFixturesClassesDir().resolve("com/example"));
        Files.writeString(fixtures.resolve("Fx.class"), "x");
        Path tests = Files.createDirectories(layout.testClassesDir().resolve("com/example"));
        Files.writeString(tests.resolve("LibTest.class"), "x");
        assertThat(ModuleOutputs.testViewMissing(layout, build, lib, () -> {
                    throw new AssertionError("a present test classes tree is not held against the sources");
                }))
                .isFalse();
    }
}
