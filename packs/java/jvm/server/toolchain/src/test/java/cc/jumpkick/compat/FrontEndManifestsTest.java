// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.mvn.FrontendFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Which pack builds an imported front end: the shapes of jk-examples' 03-fullstack, a resource
 * module that is only a node build (vite-react's web) and a front end beside a JVM module's
 * sources (vite-sidecar), split off as a member of its own.
 */
class FrontEndManifestsTest {

    private static void put(Path dir, Map<String, String> files) throws IOException {
        for (Map.Entry<String, String> e : files.entrySet()) {
            Path p = dir.resolve(e.getKey());
            Files.createDirectories(p.getParent());
            Files.writeString(p, e.getValue());
        }
    }

    private static JkBuild build(Path dir) throws IOException {
        return JkBuildParser.parse(Files.readString(dir.resolve("jk.toml")));
    }

    private record Case(String name, Map<String, String> files, boolean want) {}

    private static List<Case> modules() {
        return List.of(
                new Case(
                        "package.json, node, no JVM sources",
                        Map.of(
                                "jk.toml",
                                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nnode = \"24\"\n",
                                "package.json",
                                "{}",
                                "src/main.ts",
                                ""),
                        true),
                new Case(
                        "JVM sources",
                        Map.of(
                                "jk.toml",
                                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nnode = \"24\"\n",
                                "package.json",
                                "{}",
                                "src/main/java/A.java",
                                ""),
                        false),
                new Case(
                        "a Kotlin file below src",
                        Map.of(
                                "jk.toml",
                                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nnode = \"24\"\n",
                                "package.json",
                                "{}",
                                "src/x/A.kt",
                                ""),
                        false),
                new Case(
                        "no node build",
                        Map.of(
                                "jk.toml",
                                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\n",
                                "package.json",
                                "{}"),
                        false),
                new Case(
                        "no package.json",
                        Map.of(
                                "jk.toml",
                                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nnode = \"24\"\n"),
                        false),
                new Case(
                        "a workspace root",
                        Map.of(
                                "jk.toml",
                                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nnode = \"24\"\n\n[workspace]\nmembers = [\"a\"]\n",
                                "package.json",
                                "{}"),
                        false));
    }

    @Test
    void a_front_end_is_a_node_build_and_nothing_else(@TempDir Path top) throws IOException {
        int i = 0;
        for (Case c : modules()) {
            Path dir = top.resolve("m" + i++);
            put(dir, c.files());
            assertThat(FrontEndManifests.isFrontEnd(build(dir), dir, List.of()))
                    .as(c.name())
                    .isEqualTo(c.want());
        }
    }

    @Test
    void a_package_json_the_import_moves_in_counts(@TempDir Path dir) throws IOException {
        put(
                dir,
                Map.of(
                        "jk.toml",
                        "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nnode = \"24\"\n",
                        "frontend/package.json",
                        "{}"));
        Path web = dir.resolve("web");
        Files.createDirectories(web);
        List<FrontendFiles.Move> moves = List.of(new FrontendFiles.Move(dir.resolve("frontend"), web));
        assertThat(FrontEndManifests.isFrontEnd(build(dir), web, moves)).isTrue();
        assertThat(FrontEndManifests.isFrontEnd(build(dir), dir.resolve("frontend"), moves))
                .isFalse();
    }

    @Test
    void a_front_end_beside_jvm_sources_becomes_a_member(@TempDir Path dir) throws IOException {
        put(
                dir,
                Map.of(
                        "jk.toml",
                                "name = \"vs\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n\n[java.node]\nversion = \"24\"\ndir = \"web/\"\n",
                        "src/main/java/demo/A.java", "",
                        "web/package.json", "{}"));
        FrontEndManifests.Split split =
                Objects.requireNonNull(FrontEndManifests.split(build(dir), dir, List.of(), Set.of()));
        assertThat(split.manifest()).isEqualTo(dir.resolve("web/jk.toml"));
        assertThat(split.text()).endsWith("name = \"web\"\npack = \"node\"\n\n[node]\nversion = \"24\"\n");
        assertThat(split.rootMembers()).endsWith("[workspace]\nmembers = [\".\", \"web\"]\n");
    }

    private static List<Case> noSplit() {
        return List.of(
                new Case(
                        "no JVM sources",
                        Map.of(
                                "jk.toml",
                                        "name = \"vs\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n\n[java.node]\nversion = \"24\"\ndir = \"web\"\n",
                                "web/package.json", "{}"),
                        false),
                new Case(
                        "no package.json there",
                        Map.of(
                                "jk.toml",
                                        "name = \"vs\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n\n[java.node]\nversion = \"24\"\ndir = \"web\"\n",
                                "src/main/java/A.java", ""),
                        false),
                new Case(
                        "a manifest there already",
                        Map.of(
                                "jk.toml",
                                "name = \"vs\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n\n[java.node]\nversion = \"24\"\ndir = \"web\"\n",
                                "src/main/java/A.java",
                                "",
                                "web/package.json",
                                "{}",
                                "web/jk.toml",
                                "name = \"web\"\n"),
                        false),
                new Case(
                        "outside the module",
                        Map.of(
                                "jk.toml",
                                        "name = \"vs\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n\n[java.node]\nversion = \"24\"\ndir = \"../web\"\n",
                                "src/main/java/A.java", ""),
                        false),
                new Case(
                        "a workspace root",
                        Map.of(
                                "jk.toml",
                                "name = \"vs\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n\n[java.node]\nversion = \"24\"\ndir = \"web\"\n\n"
                                        + "[workspace]\nmembers = [\"a\"]\n",
                                "src/main/java/A.java",
                                "",
                                "web/package.json",
                                "{}"),
                        false));
    }

    @Test
    void nothing_to_split(@TempDir Path top) throws IOException {
        int i = 0;
        for (Case c : noSplit()) {
            Path dir = top.resolve("m" + i++);
            put(dir, c.files());
            assertThat(FrontEndManifests.split(build(dir), dir, List.of(), Set.of()))
                    .as(c.name())
                    .isNull();
        }
    }

    /** With a [java] table too the member is a JVM module, and what depends on it asks for its classes. */
    @Test
    void a_front_ends_manifest_is_the_node_packs_alone() {
        JkBuild build = JkBuildParser.parse(
                "name = \"web\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\nnode = \"24\"\n\n"
                        + "[java.dependencies]\nlib = \"g:lib:1\"\n");
        assertThat(JkBuildRenderer.renderFrontEnd(build))
                .isEqualTo("name     = \"web\"\nversion  = \"1.0\"\npack     = \"node\"\n\n[node]\nversion = \"24\"\n");
        ImportReport.Builder rows = ImportReport.builder();
        WrittenManifests.frontEndLibraries(build, "web/jk.toml", rows);
        assertThat(rows.build().issues())
                .extracting(ImportReport.Issue::message)
                .containsExactly("web/jk.toml: a front end, which jk builds with npm: its dependencies g:lib are not"
                        + " written; declare them in the module that needs them");
    }
}
