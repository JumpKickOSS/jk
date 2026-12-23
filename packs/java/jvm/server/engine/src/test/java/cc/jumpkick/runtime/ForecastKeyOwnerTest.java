// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.CompileRequest;
import cc.jumpkick.compile.JavacDefaults;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.DebugInfo;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.runtime.base.CompileSupport;
import cc.jumpkick.task.ActionCache;
import cc.jumpkick.task.ActionKey;
import cc.jumpkick.task.ClasspathFingerprint;
import cc.jumpkick.task.KeyContract;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The derived values `jk explain` and the build have to agree on, asserted at the one body that
 * derives each: a value can drift behind a token both sides agree on, and only the body sees it.
 *
 * <p>What is NOT asserted here: that the forecast calls these owners. A test cannot show that
 * without re-deriving the answer itself, which is the very duplication being removed. The {@code
 * forecast-key-*} guard tests in {@code server/engine/src/guard} read the call sites instead: each
 * owner is a {@code @KeyOwner}, and one the build or the forecast stops calling is red.
 */
class ForecastKeyOwnerTest {

    /**
     * Resources are copied before compile-main and a processor reads them back, so a compile that
     * runs processors keys on them — the stamp and the action key through the options digest — and
     * one that runs none does not, so a resource edit recompiles only what can read it.
     */
    @Test
    void compile_main_request_keys_the_resources_its_processors_read(@TempDir Path tmp) throws Exception {
        Path module = Files.createDirectories(tmp.resolve("m"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(module, project);
        Path src = Files.writeString(module.resolve("A.java"), "class A {}");
        Path resource = Files.createDirectories(module.resolve("src/main/resources/META-INF"))
                .resolve("manifest");
        Files.writeString(resource, "static\n");
        Path processor = Files.writeString(tmp.resolve("proc.jar"), "processor");
        ProcessorResources resources = new ProcessorResources(module, project, false);

        CompileRequest withProcessors = mainWithResources(src, layout, List.of(processor), resources);
        CompileRequest without = mainWithResources(src, layout, List.of(), resources);
        assertThat(withProcessors.resourcesDigest()).isNotNull();
        assertThat(without.resourcesDigest()).isNull();

        String before = ActionKey.javacOptionsDigest(withProcessors);
        Files.writeString(resource, "edited\n");
        CompileRequest edited = mainWithResources(src, layout, List.of(processor), resources);
        assertThat(ActionKey.javacOptionsDigest(edited))
                .as("a resource edit is a different compile when processors can read it")
                .isNotEqualTo(before);
        assertThat(ActionKey.javacOptionsDigest(mainWithResources(src, layout, List.of(), resources)))
                .isEqualTo(ActionKey.javacOptionsDigest(without));
    }

    private static CompileRequest mainWithResources(
            Path src, BuildLayout layout, List<Path> processorPath, ProcessorResources resources) {
        return PlannerCompile.mainCompileRequest(new CompileInputs.MainCompile(
                List.of(src),
                List.of(),
                processorPath,
                List.of(),
                layout,
                layout.classesDir(),
                25,
                List.of(),
                JavacConfig.EMPTY,
                Path.of(System.getProperty("java.home")),
                false,
                false,
                null,
                null,
                resources,
                false,
                List.of()));
    }

    @Test
    void compile_main_request_carries_every_field_forJavac_hashes(@TempDir Path tmp) throws Exception {
        // : the forecast built its CompileRequest independently and set none of the Scala
        // fields, none of the sibling-language classpath entries, and not the Groovy stubs
        // --source-path — all of which forJavac hashes. One body now derives all of it, so the
        // question is whether that body actually puts them in.
        Path module = Files.createDirectories(tmp.resolve("m"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(module, project);
        Files.createDirectories(layout.groovyStubsDir());
        Path src = Files.writeString(module.resolve("A.java"), "class A {}");
        Path stdlib = Files.writeString(tmp.resolve("scala-library.jar"), "stdlib");
        Path compiler = Files.writeString(tmp.resolve("scala3-compiler.jar"), "compiler");
        Path groovyJar = Files.writeString(tmp.resolve("groovy.jar"), "groovy");
        Path jdk = Files.createDirectories(tmp.resolve("jdk21"));
        Files.writeString(jdk.resolve("release"), "JAVA_VERSION=\"21.0.5+11\"\n");
        var scala = new ScalaCompile.Setup("3.8.4", List.of(compiler), List.of(stdlib), compiler, compiler);

        CompileRequest full = PlannerCompile.mainCompileRequest(new CompileInputs.MainCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                layout,
                layout.classesDir(),
                25,
                List.of("-Xlint:all"),
                JavacConfig.EMPTY,
                jdk,
                true,
                true,
                groovyJar,
                scala,
                null,
                false,
                List.of()));

        assertThat(full.javaHome()).isEqualTo(jdk);
        assertThat(full.scalaVersion()).isEqualTo("3.8.4");
        assertThat(full.compilerClasspath()).containsExactly(compiler);
        assertThat(full.mixedScala()).isTrue();
        assertThat(full.extraOptions())
                .containsSequence(
                        "--source-path",
                        layout.groovyStubsDir().toAbsolutePath().toString());
        assertThat(full.classpath()).contains(layout.kotlinClassesDir(), layout.groovyClassesDir(), groovyJar, stdlib);

        // Load-bearing, not decorative: drop the toolchain and the sibling languages and forJavac
        // computes a different key. That is exactly the drift the forecast used to ship.
        CompileRequest bare = PlannerCompile.mainCompileRequest(new CompileInputs.MainCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                layout,
                layout.classesDir(),
                25,
                List.of("-Xlint:all"),
                JavacConfig.EMPTY,
                jdk,
                false,
                false,
                null,
                null,
                null,
                false,
                List.of()));
        assertThat(ActionKey.forJavac("compile-main", full, "0.1.0"))
                .isNotEqualTo(ActionKey.forJavac("compile-main", bare, "0.1.0"));
    }

    @Test
    void compile_test_request_carries_every_field_forJavac_hashes(@TempDir Path tmp) throws Exception {
        // The same shape for compile-test: the toolchain and the Scala fields are part of the
        // derivation, so a request built without them keys differently — and both the build and
        // the forecast get theirs from this one body.
        Path src = Files.writeString(tmp.resolve("ATest.java"), "class ATest {}");
        Path stdlib = Files.writeString(tmp.resolve("scala-library.jar"), "stdlib");
        Path compiler = Files.writeString(tmp.resolve("scala3-compiler.jar"), "compiler");
        Path jdk = Files.createDirectories(tmp.resolve("jdk21"));
        Files.writeString(jdk.resolve("release"), "JAVA_VERSION=\"21.0.5+11\"\n");
        Path out = tmp.resolve("classes/test");
        var scala = new ScalaCompile.Setup("3.8.4", List.of(compiler), List.of(stdlib), compiler, compiler);

        CompileRequest full = PlannerCompile.testCompileRequest(new PlannerCompile.TestCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                out,
                25,
                List.of("-Xlint:all"),
                JavacConfig.EMPTY,
                jdk,
                scala,
                null));

        assertThat(full.javaHome()).isEqualTo(jdk);
        assertThat(full.scalaVersion()).isEqualTo("3.8.4");
        assertThat(full.compilerClasspath()).containsExactly(compiler);
        assertThat(full.classpath())
                .as("the Scala stdlib joins the classpath here, not at a caller")
                .contains(stdlib);

        CompileRequest bare = PlannerCompile.testCompileRequest(new PlannerCompile.TestCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                out,
                25,
                List.of("-Xlint:all"),
                JavacConfig.EMPTY,
                jdk,
                null,
                null));
        assertThat(ActionKey.forJavac("compile-test", full, "0.1.0"))
                .isNotEqualTo(ActionKey.forJavac("compile-test", bare, "0.1.0"));
    }

    @Test
    void a_javac_plugin_is_one_argv_element_in_both_requests_and_its_options_move_the_key(@TempDir Path tmp)
            throws Exception {
        // [java.javac] is lowered by the two request owners, so the build and the forecast see the same
        // argv: the plugin and its options as javac's single -Xplugin: argument, then [java.javac] args
        // last. An option change is a key change, or a NullAway severity bump restores stale classes.
        Path module = Files.createDirectories(tmp.resolve("m"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "t"
                version = 25

                [java.javac]
                plugins = { ErrorProne = { options = ["-Xep:NullAway:ERROR", "-XepOpt:NullAway:AnnotatedPackages=t"] } }
                args    = ["-XDcompilePolicy=simple", "--should-stop=ifError=FLOW"]
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(module, project);
        Path src = Files.writeString(module.resolve("A.java"), "class A {}");
        Path jdk = Files.createDirectories(tmp.resolve("jdk25"));
        Files.writeString(jdk.resolve("release"), "JAVA_VERSION=\"25.0.1+9\"\n");
        String plugin = "-Xplugin:ErrorProne -Xep:NullAway:ERROR -XepOpt:NullAway:AnnotatedPackages=t";

        CompileRequest main = PlannerCompile.mainCompileRequest(new CompileInputs.MainCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                layout,
                layout.classesDir(),
                25,
                List.of("-Xlint:all"),
                project.build().javac(),
                jdk,
                false,
                false,
                null,
                null,
                null,
                false,
                List.of()));
        assertThat(main.extraOptions())
                .containsExactly("-Xlint:all", plugin, "-XDcompilePolicy=simple", "--should-stop=ifError=FLOW");
        assertThat(PlannerCompile.pluginNames(main)).containsExactly("ErrorProne");

        CompileRequest test = PlannerCompile.testCompileRequest(new PlannerCompile.TestCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                layout.testClassesDir(),
                25,
                List.of("-Xlint:all"),
                project.build().javac(),
                jdk,
                null,
                null));
        assertThat(test.extraOptions()).as("compile-test runs the same plugins").isEqualTo(main.extraOptions());

        JavacConfig warn = new JavacConfig(
                Map.of("ErrorProne", List.of("-Xep:NullAway:WARN", "-XepOpt:NullAway:AnnotatedPackages=t")),
                project.build().javac().args());
        CompileRequest relaxed = PlannerCompile.mainCompileRequest(new CompileInputs.MainCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                layout,
                layout.classesDir(),
                25,
                List.of("-Xlint:all"),
                warn,
                jdk,
                false,
                false,
                null,
                null,
                null,
                false,
                List.of()));
        assertThat(ActionKey.forJavac("compile-main", main, "0.1.0"))
                .isNotEqualTo(ActionKey.forJavac("compile-main", relaxed, "0.1.0"));
    }

    /** The debug-info level rides the javac argv, so changing it is a compile-main key move. */
    @Test
    void the_debug_info_level_is_a_compile_input(@TempDir Path tmp) throws Exception {
        Path module = Files.createDirectories(tmp.resolve("m"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "t"
                version = 25
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        BuildLayout layout = BuildLayout.of(module, project);
        Path src = Files.writeString(module.resolve("A.java"), "class A {}");
        Path jdk = Files.createDirectories(tmp.resolve("jdk25"));
        Files.writeString(jdk.resolve("release"), "JAVA_VERSION=\"25.0.1+9\"\n");

        CompileRequest full =
                debugRequest(project, layout, src, jdk, project.build().debug());
        CompileRequest none = debugRequest(project, layout, src, jdk, DebugInfo.NONE);
        assertThat(full.extraOptions())
                .as("the default is full debug info, as Gradle and Maven compile")
                .startsWith("-g");
        assertThat(none.extraOptions()).startsWith("-g:none");
        assertThat(ActionKey.forJavac("compile-main", full, "0.1.0"))
                .isNotEqualTo(ActionKey.forJavac("compile-main", none, "0.1.0"));
    }

    private static CompileRequest debugRequest(
            JkBuild project, BuildLayout layout, Path src, Path jdk, DebugInfo debug) {
        return PlannerCompile.mainCompileRequest(new CompileInputs.MainCompile(
                List.of(src),
                List.of(),
                List.of(),
                List.of(),
                layout,
                layout.classesDir(),
                25,
                JavacDefaults.effectiveArgs(project.build().lint(), debug, List.of(), List.of()),
                project.build().javac(),
                jdk,
                false,
                false,
                null,
                null,
                null,
                false,
                List.of()));
    }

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

    @Test
    void assembly_key_is_one_body_the_build_and_the_forecast_share(@TempDir Path tmp) throws Exception {
        // : both package-assembly sites emitted `main:`, the build from project.mainClass
        // and the forecast from PluginModule.mainClass(dir, project). One body now derives the whole
        // bag; the expectation below is spelled out by hand rather than taken from either side, so
        // it pins the values and not merely the agreement.
        Path module = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "app"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                [java.application]
                main = "t.Main"
                assembly = true
                """);
        Files.writeString(module.resolve("jk-lock.toml"), """
                version = 1
                generated-by = "test"
                resolution-algorithm = "pubgrub-v1"
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        assertThat(project.assembly()).isTrue();
        BuildLayout layout = BuildLayout.of(module, project);
        Path classes = Files.createDirectories(layout.classesDir());
        Files.write(classes.resolve("Main.class"), new byte[] {1, 2, 3});

        byte[] sbom = PackagingKeys.assemblySbom(project, module, module.resolve("jk-lock.toml"));
        List<String> expectedTokens = List.of(
                "classes:" + ClasspathFingerprint.entry(classes),
                "contrib:" + PackagedClasses.contributionsToken(List.of()),
                "deps:" + ClasspathFingerprint.ordered(List.of()),
                "main:t.Main",
                "sbom:" + Hashing.sha256Hex(Objects.requireNonNull(sbom)),
                "manifest:" + project.manifest(),
                "relocate:" + PackagingKeys.relocate(project),
                "packaging:fat");
        String expectedTask = ActionKey.qualifiedTaskId(TaskNames.PACKAGE_ASSEMBLY, layout.assemblyJar());
        String expectedKey = ActionKey.forArtifact(expectedTask, KeyContract.ARTIFACT.keyVersion(), expectedTokens);

        // Build side — PlannerTails.assemblyStep calls exactly this.
        PackagingKeys.Keyed keyed = PackagingKeys.assembly(
                layout.assemblyJar(),
                module,
                project,
                ClasspathFingerprint.entry(classes),
                PackagedClasses.contributionsToken(List.of()),
                ClasspathFingerprint.ordered(List.of()),
                sbom);
        assertThat(keyed.tokens()).isEqualTo(expectedTokens);
        assertThat(keyed.key()).isEqualTo(expectedKey);

        // Forecast side: with that record in the action cache, explain reports up-to-date.
        Path cache = tmp.resolve("cache");
        ActionCache actionCache = new ActionCache(JkStores.cacheCas(cache), CacheTree.ACTIONS.under(cache));
        byte[] jarBytes = "assembly".getBytes(StandardCharsets.UTF_8);
        String sha = Hashing.sha256Hex(jarBytes);
        actionCache.cas().put(jarBytes, sha);
        actionCache.storeWithOutputs(
                expectedTask,
                expectedKey,
                Map.of(),
                Map.of(layout.assemblyJar().getFileName().toString(), sha));

        assertThat(PackagingKeys.assemblyActionCached(
                        module,
                        project,
                        layout,
                        module.resolve("jk-lock.toml"),
                        actionCache,
                        cache,
                        null,
                        Map.of(),
                        false,
                        null,
                        ClasspathFingerprint.ON_DISK))
                .as("the forecast recomputes the key the build stored")
                .isTrue();
    }

    @Test
    void the_packaged_main_class_is_the_worker_entry_for_a_plugin_worker(@TempDir Path tmp) throws Exception {
        // The value the two assembly sites must agree on. It is worth pinning even though
        // the disagreement is currently unreachable: JkBuildParser refuses an [java.application] table on
        // a plugin worker ("already implies main cc.jumpkick.plugin.process.PluginMain"), and
        // `assembly` only exists inside [java.application] — so no worker module can be assembly = true
        // today, and's reported symptom (a permanent package-assembly [run]) cannot occur.
        // What was real is the second derivation; this is the one that remains.
        Path worker = Files.createDirectories(tmp.resolve("w"));
        Files.writeString(worker.resolve("jk.toml"), """
                name = "w"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                """);
        Path services = Files.createDirectories(worker.resolve("src/main/resources/META-INF/services"));
        Files.writeString(services.resolve("cc.jumpkick.plugin.Plugin"), "t.Worker\n");
        JkBuild project = JkBuildParser.parse(worker.resolve("jk.toml"));

        assertThat(project.mainClass()).isNull();
        assertThat(PackagingKeys.mainClass(worker, project)).isEqualTo(PluginModule.WORKER_MAIN);
        // …and for an ordinary module it is the authored main, so one owner serves both.
        Path app = Files.createDirectories(tmp.resolve("a"));
        Files.writeString(app.resolve("jk.toml"), """
                name = "a"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                [java.application]
                main = "t.Main"
                """);
        JkBuild appBuild = JkBuildParser.parse(app.resolve("jk.toml"));
        assertThat(PackagingKeys.mainClass(app, appBuild)).isEqualTo("t.Main");
    }

    /**
     * The javac args the build and the forecast key their compile steps with come from one body,
     * and the request's {@code --profile} is one of its inputs: a profile whose args differ from
     * the default's yields different args, so a profile build after a default build keys a
     * different compile instead of forecasting the default record as a hit.
     */
    @Test
    void javac_args_owner_appends_the_selected_profiles_args(@TempDir Path tmp) throws Exception {
        Path module = Files.createDirectories(tmp.resolve("m"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "m"
                version = "0.1.0"

                [java]
                group = "t"
                version = 25

                [profiles.strict.java]
                javac = ["-Werror"]
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION, "test", Lockfile.RESOLUTION_ALGORITHM, null, null, List.of(), List.of());

        List<String> defaults = SetupSteps.effectiveJavacArgs(project, module, lock, null);
        List<String> strict = SetupSteps.effectiveJavacArgs(project, module, lock, "strict");

        assertThat(defaults).doesNotContain("-Werror");
        assertThat(strict).endsWith("-Werror").containsAll(defaults);
    }
}
