// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.run.BuildPlanKey;
import cc.jumpkick.run.TaskContext;
import cc.jumpkick.task.ModuleIdentity;
import cc.jumpkick.task.ParsedBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Classpaths are published after {@code resolve-deps} sync. Resolving them in parse-build on a
 * cold store soft-skipped missing jars and left compile with an empty CP.
 */
class ClasspathAfterSyncTest {

    @Test
    void publishClasspaths_requires_jars_on_disk(@TempDir Path tmp) throws Exception {
        Path store = tmp.resolve("store");
        centralIsTheLocalRepository(store);
        Files.createDirectories(store);
        Fixture f = fixture(tmp, store, /* materializeLib */ false);

        assertThatThrownBy(() -> SetupSteps.publishClasspaths(
                        f.ctx, f.in, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools()))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("com.foo:lib")
                .hasMessageContaining("not on disk after sync");
    }

    @Test
    void publishClasspaths_puts_compile_cp_when_jar_present(@TempDir Path tmp) throws Exception {
        Path store = tmp.resolve("store");
        centralIsTheLocalRepository(store);
        Fixture f = fixture(tmp, store, /* materializeLib */ true);

        SetupSteps.publishClasspaths(f.ctx, f.in, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());

        List<Path> cp = f.ctx.require(BuildPlanner.CLASSPATHS).main();
        assertThat(cp).contains(f.libJar.toAbsolutePath().normalize());
        assertThat(new ClasspathResolver(store).classpathFor(f.lock, ClasspathResolver.COMPILE_MAIN, true))
                .contains(f.libJar.toAbsolutePath().normalize());
    }

    /**
     * The runtime closure a plugin step or packager ships is held to the same bar as the compile
     * classpaths: a lock row whose file has left the store fails by name, in the same words, rather
     * than leaving the closure quietly.
     */
    @Test
    void production_entries_fail_naming_every_lock_row_that_is_not_on_disk(@TempDir Path tmp) throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Path module = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                kept = { group = "com.foo", version = "1.0" }
                gone = { group = "com.foo", version = "2.0" }
                lost = { group = "com.foo", version = "3.0" }
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        Path lockFile = module.resolve("jk-lock.toml");
        List<Lockfile.Artifact> rows = List.of(
                materialized(tmp, store, "com.foo:kept", "1.0"),
                materialized(tmp, store, "com.foo:gone", "2.0"),
                materialized(tmp, store, "com.foo:lost", "3.0"));
        LockfileWriter.write(
                new Lockfile(Lockfile.CURRENT_VERSION, "jk test", Lockfile.RESOLUTION_ALGORITHM, rows), lockFile);
        Cas cas = new Cas(store);

        List<PluginBuild.ProdEntry> whole = PluginBuild.productionEntries(module, cas, lockFile, project);
        assertThat(whole).extracting(PluginBuild.ProdEntry::artifact).containsExactlyInAnyOrder("kept", "gone", "lost");

        Files.delete(store.resolve("repos/central/com/foo/gone/2.0/gone-2.0.jar"));
        Files.delete(store.resolve("repos/central/com/foo/lost/3.0/lost-3.0.jar"));

        assertThatThrownBy(() -> PluginBuild.productionEntries(module, cas, lockFile, project))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("com.foo:gone:2.0")
                .hasMessageContaining("com.foo:lost:3.0")
                .hasMessageContaining("not on disk after sync")
                .satisfies(e -> assertThat(e.getMessage()).doesNotContain("com.foo:kept"));
        assertThatThrownBy(() -> PluginBuild.productionClasspath(module, cas, lockFile, project))
                .as("the plain runtime classpath a step sees is judged the same way")
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("com.foo:gone:2.0")
                .hasMessageContaining("not on disk after sync");
    }

    /**
     * {@code [java.test] exclude-dependencies} takes the coordinate off the classpath the test JVM and a
     * plugin step's test entries see; compile-test still compiles against it.
     */
    @Test
    void test_exclude_dependencies_leave_the_test_runtime_classpath_only(@TempDir Path tmp) throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Path module = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                kept = { group = "com.foo", version = "1.0" }
                simple = { group = "com.foo", version = "2.0" }

                [java.test]
                exclude-dependencies = ["com.foo:simple"]
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk test",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(
                        materialized(tmp, store, "com.foo:kept", "1.0"),
                        materialized(tmp, store, "com.foo:simple", "2.0")));
        Path lockFile = module.resolve("jk-lock.toml");
        LockfileWriter.write(lock, lockFile);
        StashContext ctx = new StashContext();
        ctx.put(BuildPlanner.PARSED_BUILD, parsed(lock));
        ctx.put(BuildPlanner.MODULE, new ModuleIdentity(project, BuildLayout.of(module, project)));
        BuildPlanner.Inputs in = TestInputs.of(module, store).withLockFile(lockFile);

        SetupSteps.publishClasspaths(ctx, in, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());

        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testCompile())
                .extracting(p -> p.getFileName().toString())
                .contains("kept-1.0.jar", "simple-2.0.jar");
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testRuntime())
                .extracting(p -> p.getFileName().toString())
                .contains("kept-1.0.jar")
                .doesNotContain("simple-2.0.jar");
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testTags())
                .as("suite routing reads a test's tags from what JUnit loads, not from a jar it never sees")
                .extracting(p -> p.getFileName().toString())
                .contains("kept-1.0.jar")
                .doesNotContain("simple-2.0.jar");
        assertThat(PluginBuild.testRuntimeEntries(module, new Cas(store), lockFile, project))
                .extracting(PluginBuild.ProdEntry::artifact)
                .contains("kept")
                .doesNotContain("simple");
        assertThat(PluginBuild.productionClasspath(module, new Cas(store), lockFile, project))
                .as("the production runtime classpath keeps it")
                .anyMatch(p -> p.getFileName().toString().equals("simple-2.0.jar"));
    }

    /**
     * A plugin's compile-only jar is compiled against and never run with, so a composed tag
     * annotation it carries is one JUnit does not see: suite routing does not read it either.
     */
    @Test
    void a_compile_only_provided_jar_carries_no_tag_the_test_jvm_lacks(@TempDir Path tmp) throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Path module = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(module.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        Lockfile lock = new Lockfile(Lockfile.CURRENT_VERSION, "jk test", Lockfile.RESOLUTION_ALGORITHM, List.of());
        Path platform = Files.writeString(tmp.resolve("platform.jar"), "platform");
        Path shared = Files.writeString(tmp.resolve("shared.jar"), "shared");
        var provided = new ProvidedClasspath.Provided(List.of(
                new ProvidedClasspath.Provided.Jar("platform", platform, false, true, false),
                new ProvidedClasspath.Provided.Jar("shared", shared, false, false, false)));

        ModuleClasspaths cps = ModuleClasspaths.derive(
                module,
                project,
                ModuleShape.UNREAD,
                lock,
                new ClasspathResolver(store),
                new ModuleClasspaths.Contributions(provided, ContributedProcessors.Paths.NONE),
                ModuleClasspaths.Mode.BUILD);

        assertThat(cps.testCompile()).contains(platform, shared);
        assertThat(cps.testRuntime()).contains(shared).doesNotContain(platform);
        assertThat(cps.testTags()).contains(shared).doesNotContain(platform);
    }

    /** One checksummed MAIN row whose jar is in {@code store} under the central repo layout. */
    private static Lockfile.Artifact materialized(Path tmp, Path store, String module, String version)
            throws Exception {
        String artifact = module.substring(module.indexOf(':') + 1);
        Path src = Files.writeString(tmp.resolve(artifact + ".bin"), artifact + "-bytes");
        String hex = Hashing.sha256Hex(src);
        String relative = "com/foo/" + artifact + "/" + version + "/" + artifact + "-" + version + ".jar";
        RepoArtifactStore.forStoreId(store, "central").materialize(relative, src, hex);
        return new Lockfile.Artifact(
                module + ":jar:",
                version,
                "central+https://repo.maven.apache.org/maven2/",
                "sha256:" + hex,
                null,
                List.of(Scope.MAIN),
                List.of());
    }

    /**
     * A sibling that has compiled but not yet packaged is whole for this module's compile: its
     * classes tree is the compile classpath entry, and the jar it has not written yet is not
     * required until a package or test step reads it.
     */
    @Test
    void publishClasspaths_compiles_against_a_siblings_classes_tree_before_its_jar_exists(@TempDir Path tmp)
            throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, "");
        Files.createDirectories(ws.libLayout.classesDir());

        StashContext ctx = ws.context();
        SetupSteps.publishClasspaths(
                ctx, ws.inputs(store, false), ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());

        assertThat(ctx.errors).isEmpty();
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).main())
                .contains(ws.libLayout.classesDir())
                .doesNotContain(ws.libLayout.mainJar());
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testCompile())
                .as("the test compile reads the same tree")
                .contains(ws.libLayout.classesDir())
                .doesNotContain(ws.libLayout.mainJar());
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testRuntime())
                .as("the tests run against the jar, named whether or not it exists yet")
                .contains(ws.libLayout.mainJar())
                .doesNotContain(ws.libLayout.classesDir());
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testTags())
                .as("tags are read from the tree before the jar that carries it exists")
                .contains(ws.libLayout.classesDir());
    }

    /**
     * The classpath step publishes the derivation the forecast prices against: with every jar and
     * sibling tree on disk, the build's classpaths and the forecast's are one value, a sibling only
     * the tests and the processors name included.
     */
    @Test
    void the_classpath_step_publishes_what_the_forecast_derives(@TempDir Path tmp) throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, "");
        Files.writeString(ws.app.resolve("jk.toml"), """
                name    = "app"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [java.dependencies]
                lib.workspace = true
                kept = { group = "com.foo", version = "1.0" }

                [java.processor-dependencies]
                lib.workspace = true

                [java.test-processor-dependencies]
                inherit = false
                lib.workspace = true

                [java.test-dependencies]
                lib = { workspace = true, kind = "tests" }
                """);
        Files.createDirectories(ws.libLayout.classesDir());
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk test",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(materialized(tmp, store, "com.foo:kept", "1.0")));
        LockfileWriter.write(lock, ws.root.resolve("jk-lock.toml"));
        JkBuild app = JkBuildParser.parse(ws.app.resolve("jk.toml"));
        ModuleShape shape = ModuleShape.of(app, ws.app, null);

        StashContext ctx = ws.context(lock);
        SetupSteps.publishClasspaths(ctx, ws.inputs(store, false), shape, new Cas(store), new PluginBuild.StepTools());

        ModuleClasspaths built = ctx.require(BuildPlanner.CLASSPATHS);
        assertThat(built.main()).anyMatch(p -> p.getFileName().toString().equals("kept-1.0.jar"));
        assertThat(built.processor()).contains(ws.libLayout.classesDir());
        assertThat(built.testRuntime()).contains(ws.libLayout.mainJar());
        assertThat(ModuleClasspaths.derive(
                        ws.app,
                        app,
                        shape,
                        lock,
                        new ClasspathResolver(new Cas(store)),
                        ModuleClasspaths.Contributions.NONE,
                        ModuleClasspaths.Mode.FORECAST))
                .as("the forecast's derivation")
                .isEqualTo(built);
    }

    /** A jar with no tree beside it is a sibling that has not compiled this build; the compile cannot start on it. */
    @Test
    void publishClasspaths_requires_a_siblings_classes_tree_even_when_its_jar_exists(@TempDir Path tmp)
            throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, "");
        Files.createDirectories(ws.libLayout.mainJar().getParent());
        Files.writeString(ws.libLayout.mainJar(), "jar-bytes");

        StashContext ctx = ws.context();
        assertThatThrownBy(() -> SetupSteps.publishClasspaths(
                        ctx, ws.inputs(store, false), ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools()))
                .hasMessageContaining("missing workspace siblings");
        assertThat(ctx.errors)
                .anyMatch(e -> e.contains("dependency module not compiled") && e.contains("expected classes at"));
    }

    /**
     * A tests-kind sibling whose test classes are not on disk is named at the test compile's sibling
     * wait, with the written cause — not by the compiler's {@code cannot find symbol} at the wrong
     * file.
     */
    @Test
    void tests_kind_sibling_without_test_output_fails_at_the_test_compile_wait_not_the_compiler(@TempDir Path tmp)
            throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, """

                [java.test-dependencies]
                lib = { workspace = true, kind = "tests" }
                """);
        // lib has compiled and packaged; its test classes do not exist — the --skip-tests shape.
        Files.createDirectories(ws.libLayout.classesDir());
        Files.createDirectories(ws.libLayout.mainJar().getParent());
        Files.writeString(ws.libLayout.mainJar(), "jar-bytes");

        StashContext ctx = ws.context();
        BuildPlanner.Inputs in = ws.inputs(store, false);
        SetupSteps.publishClasspaths(ctx, in, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());
        assertThat(ctx.errors).as("the compile classpaths need only the trees").isEmpty();

        SiblingWaits.awaitSiblingArtifacts(ctx, in);
        assertThat(ctx.errors).as("packaging reads lib's jar alone").isEmpty();

        assertThatThrownBy(() -> SiblingWaits.awaitSiblingTestCompile(ctx, in))
                .hasMessageContaining("missing workspace siblings");
        assertThat(ctx.errors)
                .as("the written diagnostic reaches the failure report")
                .anyMatch(e -> e.contains("test dependency module not built")
                        && e.contains("tests kind")
                        && e.contains("expected test classes at"));
    }

    /**
     * A sibling only the test scopes name is no admission edge, so the classpath step runs before it
     * has compiled; the test compile is where its absence fails.
     */
    @Test
    void a_test_only_sibling_is_required_by_the_test_compile_not_the_classpath_step(@TempDir Path tmp)
            throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, "");
        Files.writeString(ws.app().resolve("jk.toml"), """
                name    = "app"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [java.test-dependencies]
                lib.workspace = true
                """);

        StashContext ctx = ws.context();
        BuildPlanner.Inputs in = ws.inputs(store, false);
        SetupSteps.publishClasspaths(ctx, in, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());
        assertThat(ctx.errors)
                .as("lib has not compiled and app's main does not read it")
                .isEmpty();
        assertThat(ctx.require(BuildPlanner.CLASSPATHS).testCompile())
                .as("the test classpath names lib's tree, built or not")
                .contains(ws.libLayout().classesDir());

        assertThatThrownBy(() -> SiblingWaits.awaitSiblingTestCompile(ctx, in))
                .hasMessageContaining("missing workspace siblings");
        assertThat(ctx.errors).anyMatch(e -> e.contains("test dependency module not compiled") && e.contains("lib"));
    }

    @Test
    void skip_tests_tolerates_unbuilt_test_scope_siblings(@TempDir Path tmp) throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, """

                [java.test-dependencies]
                lib = { workspace = true, fixtures = true }
                """);
        Files.writeString(ws.root.resolve("lib/jk.toml"), """
                name    = "lib"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [java.test]
                fixtures = true
                """);
        // The production build produced lib's tree and jar; a --skip-tests plan never compiles its
        // fixtures, and nothing in that plan consumes the test classpath.
        Files.createDirectories(ws.libLayout.classesDir());
        Files.createDirectories(ws.libLayout.mainJar().getParent());
        Files.writeString(ws.libLayout.mainJar(), "jar-bytes");

        StashContext ctx = ws.context();
        BuildPlanner.Inputs skipping = ws.inputs(store, true);
        SetupSteps.publishClasspaths(ctx, skipping, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());
        SiblingWaits.awaitSiblingTestCompile(ctx, skipping);
        SiblingWaits.awaitSiblingTestRuntime(ctx, skipping);
        assertThat(ctx.errors).isEmpty();
        assertThat(ctx.values).containsKey(BuildPlanner.CLASSPATHS);

        // The same tree with tests planned is still a failure that names the sibling's fixtures.
        BuildPlanner.Inputs withTests = ws.inputs(store, false);
        SetupSteps.publishClasspaths(ctx, withTests, ModuleShape.UNREAD, new Cas(store), new PluginBuild.StepTools());
        assertThatThrownBy(() -> SiblingWaits.awaitSiblingTestRuntime(ctx, withTests))
                .hasMessageContaining("missing workspace siblings");
        assertThat(ctx.errors).anyMatch(e -> e.contains("test dependency module not built") && e.contains("fixtures"));
    }

    /**
     * A row a sibling passes on is judged like the module's own: one whose file has left the store
     * fails the classpaths by name, in the same words, instead of the compile or the packaged closure
     * running short of a jar.
     */
    @Test
    void a_sibling_lock_row_that_is_not_on_disk_fails_by_name(@TempDir Path tmp) throws Exception {
        Path store = Files.createDirectories(tmp.resolve("store"));
        centralIsTheLocalRepository(store);
        Workspace ws = twoModules(tmp, "");
        Files.writeString(ws.root.resolve("lib/jk.toml"), """
                name    = "lib"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [java.dependencies]
                gone = { group = "com.foo", version = "2.0" }
                """);
        Files.createDirectories(ws.libLayout.classesDir());
        Cas cas = new Cas(store);
        Path workspaceLock = ws.root.resolve("jk-lock.toml");
        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk test",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(materialized(tmp, store, "com.foo:gone", "2.0")));
        LockfileWriter.write(lock, workspaceLock);
        JkBuild app = JkBuildParser.parse(ws.app.resolve("jk.toml"));

        StashContext whole = ws.context(lock);
        SetupSteps.publishClasspaths(
                whole, ws.inputs(store, false), ModuleShape.UNREAD, cas, new PluginBuild.StepTools());
        assertThat(whole.require(BuildPlanner.CLASSPATHS).main())
                .as("the sibling lock's row rides the compile classpath while its jar is on disk")
                .anyMatch(p -> p.getFileName().toString().equals("gone-2.0.jar"));
        assertThat(PluginBuild.productionClasspath(ws.app, cas, workspaceLock, app))
                .anyMatch(p -> p.getFileName().toString().equals("gone-2.0.jar"));

        Files.delete(store.resolve("repos/central/com/foo/gone/2.0/gone-2.0.jar"));

        StashContext ctx = ws.context(lock);
        assertThatThrownBy(() -> SetupSteps.publishClasspaths(
                        ctx, ws.inputs(store, false), ModuleShape.UNREAD, cas, new PluginBuild.StepTools()))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("com.foo:gone:2.0")
                .hasMessageContaining("not on disk after sync");
        assertThatThrownBy(() -> PluginBuild.productionClasspath(ws.app, cas, workspaceLock, app))
                .as("the runtime classpath a step or packager ships is judged the same way")
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("com.foo:gone:2.0")
                .hasMessageContaining("not on disk after sync");
    }

    /** {@code lib} with one Java source and {@code app} depending on it, plus {@code appExtra} manifest text. */
    private static Workspace twoModules(Path tmp, String appExtra) throws Exception {
        Path ws = Files.createDirectories(tmp.resolve("ws"));
        Files.writeString(ws.resolve("jk.toml"), """
                name    = "ws"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [workspace]
                members = ["lib", "app"]
                """);
        Path lib = Files.createDirectories(ws.resolve("lib"));
        Files.writeString(lib.resolve("jk.toml"), """
                name    = "lib"
                version = "1.0.0"

                [java]
                group   = "com.example"
                """);
        Files.createDirectories(lib.resolve("src/com/example"));
        Files.writeString(lib.resolve("src/com/example/Lib.java"), "package com.example; public final class Lib {}");
        Path app = Files.createDirectories(ws.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), """
                name    = "app"
                version = "1.0.0"

                [java]
                group   = "com.example"

                [java.dependencies]
                lib.workspace = true
                """ + appExtra);
        JkBuild libManifest = JkBuildParser.parse(lib.resolve("jk.toml"));
        return new Workspace(ws, app, BuildLayout.of(lib, libManifest));
    }

    private record Workspace(Path root, Path app, BuildLayout libLayout) {
        StashContext context() throws Exception {
            return context(emptyLock());
        }

        StashContext context(Lockfile lock) throws Exception {
            StashContext ctx = new StashContext();
            ctx.put(BuildPlanner.PARSED_BUILD, parsed(lock));
            JkBuild project = JkBuildParser.parse(app.resolve("jk.toml"));
            ctx.put(BuildPlanner.MODULE, new ModuleIdentity(project, BuildLayout.of(app, project)));
            return ctx;
        }

        BuildPlanner.Inputs inputs(Path store, boolean skipTests) {
            return TestInputs.of(app, store).withSkipTests(skipTests);
        }
    }

    private static Lockfile emptyLock() {
        return new Lockfile(Lockfile.CURRENT_VERSION, "jk test", Lockfile.RESOLUTION_ALGORITHM, List.of());
    }

    private static Fixture fixture(Path tmp, Path store, boolean materializeLib) throws Exception {
        Path module = tmp.resolve("app");
        Files.createDirectories(module);
        Files.writeString(module.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                lib = { group = "com.foo", version = "1.0" }
                """);

        Path jarSrc = tmp.resolve("lib.bin");
        Files.writeString(jarSrc, "lib-bytes");
        String hex = Hashing.sha256Hex(jarSrc);
        Path libJar = store.resolve("repos/central/com/foo/lib/1.0/lib-1.0.jar");
        if (materializeLib) {
            RepoArtifactStore.forStoreId(store, "central").materialize("com/foo/lib/1.0/lib-1.0.jar", jarSrc, hex);
        }

        Lockfile lock = new Lockfile(
                Lockfile.CURRENT_VERSION,
                "jk test",
                Lockfile.RESOLUTION_ALGORITHM,
                List.of(new Lockfile.Artifact(
                        "com.foo:lib:jar:",
                        "1.0",
                        "central+https://repo.maven.apache.org/maven2/",
                        "sha256:" + hex,
                        null,
                        List.of(Scope.MAIN),
                        List.of())));

        JkBuild project = JkBuildParser.parse(module.resolve("jk.toml"));
        StashContext ctx = new StashContext();
        ctx.put(BuildPlanner.PARSED_BUILD, parsed(lock));
        ctx.put(BuildPlanner.MODULE, new ModuleIdentity(project, BuildLayout.of(module, project)));

        BuildPlanner.Inputs in = TestInputs.of(module, store);

        return new Fixture(ctx, in, lock, libJar);
    }

    private record Fixture(StashContext ctx, BuildPlanner.Inputs in, Lockfile lock, Path libJar) {}

    private static final class StashContext implements TaskContext {
        private final Map<BuildPlanKey<?>, Object> values = new HashMap<>();
        final List<String> errors = new ArrayList<>();

        @Override
        public <T> void put(BuildPlanKey<T> key, T value) {
            values.put(key, value);
        }

        @Override
        @SuppressWarnings("unchecked")
        public <T> Optional<T> get(BuildPlanKey<T> key) {
            return Optional.ofNullable((T) values.get(key));
        }

        @Override
        public <T> T require(BuildPlanKey<T> key) {
            return get(key).orElseThrow(() -> new IllegalStateException("no " + key));
        }

        @Override
        public void progress(int delta) {}

        @Override
        public void updateTicks(int additional) {}

        @Override
        public void label(@Nullable String description) {}

        @Override
        public void output(@Nullable String line) {}

        @Override
        public void warn(String code, String message) {}

        @Override
        public void error(String code, String message) {
            errors.add(message);
        }

        @Override
        public boolean cancelled() {
            return false;
        }
    }

    /** Central's artifacts live in the Maven local repository; these fixtures keep it beside the memos, in the store's central tree. */
    private static void centralIsTheLocalRepository(Path store) {
        System.setProperty(
                "jk.m2.local", store.resolve("repos").resolve("central").toString());
    }

    /** What parse-build publishes, with {@code lock} and nothing else the classpath steps read. */
    private static ParsedBuild parsed(Lockfile lock) {
        return new ParsedBuild(
                lock, List.of(), 25, Path.of("classes"), Path.of("test-classes"), List.of(), List.of(), List.of());
    }
}
