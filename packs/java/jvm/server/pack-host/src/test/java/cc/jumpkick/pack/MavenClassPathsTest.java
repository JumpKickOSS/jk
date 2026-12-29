// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The class paths of an imported Maven module, against what Maven itself gave for the same projects:
 * {@code maven-class-paths.txt} holds the libraries, the projects and Maven's answers. Exclusions on
 * one path or all, main against the tests, members, a BOM, managed versions.
 */
class MavenClassPathsTest {

    @TempDir
    Path dir;

    /** A module of a project of the table, and the class paths jk is to give it. */
    private record Row(
            String project, String name, String boms, String managed, String deps, String runtime, String tests) {}

    @Test
    void every_module_has_mavens_class_paths_or_the_difference_the_table_names() throws Exception {
        List<Row> rows = new ArrayList<>();
        for (String line : table()) {
            if (line.startsWith("#")) continue;
            if (line.startsWith("lib ") || line.startsWith("bom ")) {
                publish(line);
                continue;
            }
            String[] c = Arrays.stream(line.split("\\|", -1)).map(String::strip).toArray(String[]::new);
            boolean differs = c.length > 7;
            rows.add(new Row(c[0], c[1], c[2], c[3], c[4], c[differs ? 7 : 5], c[differs ? 8 : 6]));
        }
        for (String[] junit : new String[][] {
            {"org.junit.jupiter", "junit-jupiter"}, {"org.junit.platform", "junit-platform-launcher"}
        }) ResolutionsTest.put(dir.resolve("repo"), junit[0], junit[1], "6.1.0", List.of(), List.of(), "jar", null);
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "fx",
                dir.resolve("repo").toUri(),
                new Http(),
                new Cas(dir.resolve("cas")),
                RepoCredential.ANONYMOUS,
                false));

        List<String> wrong = new ArrayList<>();
        Map<String, List<Row>> projects =
                rows.stream().collect(Collectors.groupingBy(Row::project, LinkedHashMap::new, Collectors.toList()));
        for (List<Row> project : projects.values()) {
            RepoGroup.clearProcessFetchCache();
            Path root = write(project);
            Map<String, List<String>> declared = new LinkedHashMap<>();
            for (Row r : project) declared.put(r.name(), declared(r));
            Map<String, Lockfile> locks = new HashMap<>();
            ImportPinsTest.over(repos, locks::put).raise(root, List.of(), declared, ImportProgress.NONE);
            for (Row r : project) {
                Lockfile lock = Objects.requireNonNull(locks.get(r.name()));
                Path at = root.resolve(r.name());
                JkBuild build = JkBuildParser.parse(at.resolve("jk.toml"));
                check(wrong, r, "runtime", r.runtime(), lock, ClasspathResolver.RUNTIME, build, at);
                check(wrong, r, "tests", r.tests(), lock, ClasspathResolver.TEST, build, at);
            }
        }

        assertThat(projects).hasSizeGreaterThan(40);
        assertThat(wrong).isEmpty();
    }

    private static List<String> table() throws Exception {
        try (var in = MavenClassPathsTest.class.getResourceAsStream("/maven-class-paths.txt")) {
            return new String(Objects.requireNonNull(in).readAllBytes(), StandardCharsets.UTF_8)
                    .lines()
                    .toList();
        }
    }

    /** A library or BOM of the table: {@code lib base:1 log:1!slf}. */
    private void publish(String line) throws Exception {
        String[] words = line.split(" ");
        String[] at = words[1].split(":");
        boolean bom = words[0].equals("bom");
        ResolutionsTest.put(dir.resolve("repo"), "s", at[0], at[1], List.of(), List.of(), bom ? "pom" : "jar", null);
        String deps = Arrays.stream(words)
                .skip(2)
                .map(MavenClassPathsTest::pomDependency)
                .collect(Collectors.joining("", "<dependencies>", "</dependencies>"));
        Path pom = dir.resolve("repo/s/" + at[0] + "/" + at[1] + "/" + at[0] + "-" + at[1] + ".pom");
        Files.writeString(
                pom,
                "<project><modelVersion>4.0.0</modelVersion><groupId>s</groupId><artifactId>" + at[0]
                        + "</artifactId><version>" + at[1] + "</version><packaging>" + (bom ? "pom" : "jar")
                        + "</packaging>"
                        + (bom ? "<dependencyManagement>" + deps + "</dependencyManagement>" : deps) + "</project>");
        Files.delete(pom.resolveSibling(pom.getFileName() + ".sha1"));
    }

    private static String pomDependency(String word) {
        String[] parts = word.split("!");
        String[] at = parts[0].split(":");
        String excluded = parts.length < 2
                ? ""
                : "<exclusions><exclusion><groupId>s</groupId><artifactId>" + parts[1]
                        + "</artifactId></exclusion></exclusions>";
        return "<dependency><groupId>s</groupId><artifactId>" + at[0] + "</artifactId><version>" + at[1] + "</version>"
                + excluded + "</dependency>";
    }

    /** The project as {@code jk import} writes it, before its pins are checked. */
    private Path write(List<Row> project) throws Exception {
        Path root = Files.createDirectories(
                dir.resolve("p").resolve(project.getFirst().project()));
        Files.writeString(
                root.resolve("jk.toml"),
                head("root") + "[workspace]\nmembers = "
                        + project.stream().map(r -> "\"" + r.name() + "\"").toList() + "\n");
        for (Row r : project) {
            Map<Scope, StringBuilder> tables = new LinkedHashMap<>();
            for (String bom : words(r.boms(), " ")) add(tables, Scope.PLATFORM, bom);
            for (String managed : words(r.managed(), " ")) add(tables, Scope.MANAGED, managed);
            for (String d : words(r.deps(), ", ")) {
                String[] of = d.split(" ");
                add(
                        tables,
                        switch (of[0]) {
                            case "compile" -> Scope.MAIN;
                            case "runtime" -> Scope.RUNTIME;
                            case "provided" -> Scope.PROVIDED;
                            default -> Scope.TEST;
                        },
                        of[1]);
            }
            StringBuilder toml = new StringBuilder(head(r.name()));
            tables.forEach((scope, entries) ->
                    toml.append("[").append(scope.tomlTable()).append("]\n").append(entries));
            Files.writeString(Files.createDirectories(root.resolve(r.name())).resolve("jk.toml"), toml);
        }
        return root;
    }

    private static String head(String name) {
        return "name = \"" + name + "\"\nversion = \"1\"\n\n[java]\nversion = 25\ngroup = \"x\"\n\n";
    }

    private static void add(Map<Scope, StringBuilder> tables, Scope scope, String word) {
        String[] parts = word.split("!");
        String[] at = parts[0].split(":");
        String name = at[0].replace("@", "");
        List<String> keys = new ArrayList<>();
        if (at[0].startsWith("@")) {
            keys.add("workspace = true");
        } else {
            keys.add("group = \"s\"");
            if (at.length > 1) keys.add("version = \"" + at[1] + "\"");
        }
        if (parts.length > 1) keys.add("exclude = [\"s:" + parts[1] + "\"]");
        tables.computeIfAbsent(scope, s -> new StringBuilder())
                .append(name)
                .append(" = { ")
                .append(String.join(", ", keys))
                .append(" }\n");
    }

    private static List<String> declared(Row r) {
        return words(r.deps(), ", ").stream()
                .map(d -> d.split(" ")[1].split("[:!]")[0])
                .map(name -> name.startsWith("@") ? "x:" + name.substring(1) : "s:" + name)
                .toList();
    }

    private static List<String> words(String cell, String by) {
        return cell.isEmpty() ? List.of() : List.of(cell.split(by));
    }

    private static void check(
            List<String> wrong,
            Row r,
            String what,
            String expected,
            Lockfile lock,
            Set<Scope> scopes,
            JkBuild build,
            Path at) {
        Set<String> has = new TreeSet<>();
        for (Lockfile.Artifact row : ClasspathResolver.moduleRows(lock, scopes, build, at)) {
            if (row.moduleGroup().equals("s")) has.add(row.moduleArtifact() + ":" + row.version());
        }
        Set<String> maven = new TreeSet<>(words(expected, " "));
        maven.removeIf(word -> word.startsWith("@"));
        if (!has.equals(maven))
            wrong.add(r.project() + " " + r.name() + " " + what + ": expected " + maven + ", jk has " + has);
    }
}
