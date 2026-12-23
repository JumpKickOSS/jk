// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class FormatPlansCollectTest {

    @Test
    void single_walk_finds_jvm_sources_and_skips_build_trees(@TempDir Path tmp) throws Exception {
        Path src = tmp.resolve("src/main/java");
        Path kt = tmp.resolve("src/main/kotlin");
        Path groovy = tmp.resolve("src/main/groovy");
        Path scala = tmp.resolve("src/main/scala");
        Path target = tmp.resolve("target/classes");
        Path build = tmp.resolve("build/generated");
        Files.createDirectories(src);
        Files.createDirectories(kt);
        Files.createDirectories(groovy);
        Files.createDirectories(scala);
        Files.createDirectories(target);
        Files.createDirectories(build);
        Path keepJava = src.resolve("Keep.java");
        Path keepKt = kt.resolve("Keep.kt");
        Path keepGroovy = groovy.resolve("Keep.groovy");
        Path keepScala = scala.resolve("Keep.scala");
        Files.writeString(keepJava, "class Keep {}");
        Files.writeString(keepKt, "class Keep");
        Files.writeString(keepGroovy, "class Keep {}");
        Files.writeString(keepScala, "class Keep");
        // Would be expensive to descend in a real repo — must not be collected.
        Files.writeString(target.resolve("Gen.java"), "class Gen {}");
        Files.writeString(build.resolve("Gen.kt"), "class Gen");
        Files.writeString(tmp.resolve("build.gradle"), "plugins { id 'java' }");

        FormatSources.CollectedSources found = FormatSources.collectSources(tmp);
        assertThat(found.javaFiles()).containsExactly(keepJava);
        assertThat(found.kotlinFiles()).containsExactly(keepKt);
        assertThat(found.groovyFiles()).containsExactly(keepGroovy);
        assertThat(found.scalaFiles()).containsExactly(keepScala);
        assertThat(found.total()).isEqualTo(4);
    }

    /**
     * A module's {@code [java.build] generated-src} roots and the root's {@code [format] exclude} globs
     * are never collected: the files there compile but are not jk's to format.
     */
    @Test
    void generated_roots_and_excluded_globs_are_not_collected(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                [workspace]
                members = ["app"]
                [format]
                exclude = ["vendor/**"]
                """);
        Path app = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), """
                name = "app"
                [java.build]
                generated-src = ["src/generated/java"]
                """);
        Path keep = app.resolve("src/main/java/Keep.java");
        Path generated = app.resolve("src/generated/java/Gen.java");
        Path vendored = tmp.resolve("vendor/lib/src/main/java/Vendored.java");
        for (Path f : List.of(keep, generated, vendored)) {
            Files.createDirectories(f.getParent());
            Files.writeString(f, "class X {}");
        }

        FormatSources.CollectedSources found = FormatSources.collectSources(tmp);

        assertThat(found.javaFiles()).containsExactly(keep);
    }

    /**
     * A git worktree carries a {@code .git} pointer file, a nested clone a {@code .git} directory;
     * either holds another branch's sources, and neither is this root's to format or to report.
     */
    @Test
    void a_nested_checkout_is_not_collected_whatever_its_directory_is_called(@TempDir Path tmp) throws Exception {
        Path own = tmp.resolve("src/main/java");
        Files.createDirectories(own);
        Path keep = own.resolve("Keep.java");
        Files.writeString(keep, "class Keep {}");

        Path worktree = tmp.resolve(".worktrees/agent-a/src/main/java");
        Files.createDirectories(worktree);
        Files.writeString(tmp.resolve(".worktrees/agent-a/.git"), "gitdir: /elsewhere/.git/worktrees/agent-a\n");
        Files.writeString(worktree.resolve("Theirs.java"), "class Theirs {}");

        Path clone = tmp.resolve("vendor/other/src/main/java");
        Files.createDirectories(clone);
        Files.createDirectories(tmp.resolve("vendor/other/.git"));
        Files.writeString(clone.resolve("Cloned.java"), "class Cloned {}");

        assertThat(FormatSources.collectSources(tmp).javaFiles()).containsExactly(keep);
    }

    /** Each glob is relative to the directory given with it; the walk reads no manifest for them. */
    @Test
    void exclusions_the_caller_read_are_not_collected(@TempDir Path tmp) throws Exception {
        Path app = tmp.resolve("app");
        Path keep = app.resolve("src/main/java/Keep.java");
        Path byMember = app.resolve("src/generated/java/Gen.java");
        Path byRoot = app.resolve("legacy/Old.java");
        Path generated = app.resolve("gen/Made.java");
        for (Path f : List.of(keep, byMember, byRoot, generated)) {
            Files.createDirectories(f.getParent());
            Files.writeString(f, "class X {}");
        }
        FormatExclusions exclusions = new FormatExclusions()
                .globs(tmp, List.of("**/legacy/**", "src/main/**"))
                .globs(app, List.of("src/generated/**"))
                .generated(app.resolve("gen"));

        assertThat(FormatSources.collectSources(app, exclusions).javaFiles()).containsExactly(keep);
        assertThat(FormatPlans.formattable(app, exclusions)).isEqualTo(1);
    }

    @Test
    void a_package_named_build_is_collected_while_gradles_build_dir_is_not(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("build.gradle.kts"), "plugins { java }");
        Path gradleOut = Files.createDirectories(tmp.resolve("build/generated"));
        Files.writeString(gradleOut.resolve("Gen.java"), "class Gen {}");
        Path pkg = Files.createDirectories(tmp.resolve("src/main/java/cc/jumpkick/plugin/build"));
        Path keep = pkg.resolve("Keep.java");
        Files.writeString(keep, "class Keep {}");
        assertThat(FormatSources.collectSources(tmp).javaFiles()).containsExactly(keep);
    }

    @Test
    void ancestor_named_build_does_not_hide_sources(@TempDir Path tmp) throws Exception {
        Path project = tmp.resolve("build/tmp/proj");
        Path src = project.resolve("src/main/java");
        Files.createDirectories(src);
        Path keep = src.resolve("Keep.java");
        Files.writeString(keep, "class Keep {}");
        assertThat(FormatSources.collectSources(project).javaFiles()).containsExactly(keep);
    }

    /**
     * The mtime/size freshness index is the outer filter — a recorded path is not sent to the
     * worker at all next run — so errors must not be recorded.
     */
    @Test
    void an_error_is_never_recorded_fresh() {
        assertThat(FormatWorker.recordsFreshness("error", false)).isFalse();
        assertThat(FormatWorker.recordsFreshness("error", true)).isFalse();
    }

    /**
     * A file the worker is <em>still</em> formatting has no verdict yet, so recording it would claim
     * a file was finished on the strength of a progress notice.
     */
    @Test
    void a_file_still_in_flight_is_never_recorded_fresh() {
        assertThat(FormatWorker.recordsFreshness(FormatWorker.SLOW, false)).isFalse();
        assertThat(FormatWorker.recordsFreshness(FormatWorker.SLOW, true)).isFalse();
    }

    /** …and the statuses that were recorded before still are. */
    @Test
    void settled_files_are_still_recorded_fresh() {
        assertThat(FormatWorker.recordsFreshness("clean", true)).isTrue();
        assertThat(FormatWorker.recordsFreshness("clean", false)).isTrue();
        assertThat(FormatWorker.recordsFreshness("skipped", false)).isTrue();
        assertThat(FormatWorker.recordsFreshness("changed", false))
                .as("apply mode wrote the formatted bytes, so the file on disk is now clean")
                .isTrue();
        assertThat(FormatWorker.recordsFreshness("changed", true))
                .as("--check wrote nothing, so those bytes are still the unformatted ones")
                .isFalse();
    }
}
