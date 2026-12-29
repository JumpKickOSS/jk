// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The class paths a plan has for a member, members and libraries together ({@link Resolutions}, as
 * the pack asks it): what main compiles with, what the program runs with, and what a war of it holds.
 * {@code member-class-paths.txt} holds small workspaces picked from a random run of some hundreds, each
 * with the answers of Maven and Gradle beside the rule's.
 */
class MemberClassPathsTest {

    @TempDir
    Path dir;

    /** The class paths of the table's columns, in their order. */
    record ClassPaths(Set<String> compile, Set<String> runs, Set<String> war, Set<String> tests) {}

    @Test
    void every_class_path_is_what_its_paths_make_it() throws Exception {
        List<String> lines;
        try (var in = MemberClassPathsTest.class.getResourceAsStream("/member-class-paths.txt")) {
            lines = new String(Objects.requireNonNull(in).readAllBytes(), StandardCharsets.UTF_8)
                    .lines()
                    .filter(line -> !line.startsWith("#"))
                    .toList();
        }
        List<String> wrong = new ArrayList<>();
        Map<String, List<String>> workspaces = workspaces(lines);
        for (Map.Entry<String, List<String>> w : workspaces.entrySet()) {
            Map<String, ClassPaths> found = classPaths(dir.resolve(w.getKey()), w.getValue());
            for (String line : w.getValue()) {
                if (line.startsWith("lib ")) continue;
                String[] c = cells(line);
                ClassPaths of = Objects.requireNonNull(found.get(c[0]));
                String at = w.getKey() + " " + c[0] + " ";
                differ(wrong, at + "compile", c[2], of.compile());
                differ(wrong, at + "run", c[3], of.runs());
                differ(wrong, at + "war", c[4], of.war());
            }
        }
        assertThat(workspaces).hasSizeGreaterThan(20);
        assertThat(wrong).isEmpty();
    }

    private static void differ(List<String> wrong, String what, String expected, Set<String> found) {
        Set<String> rule = new TreeSet<>(expected.isEmpty() ? List.of() : List.of(expected.split(" ")));
        if (!rule.equals(found)) wrong.add(what + ": expected " + rule + ", jk has " + found);
    }

    static Map<String, List<String>> workspaces(List<String> lines) {
        Map<String, List<String>> out = new LinkedHashMap<>();
        List<String> at = List.of();
        for (String line : lines) {
            if (line.startsWith("workspace ")) out.put(line.substring("workspace ".length()), at = new ArrayList<>());
            else at.add(line);
        }
        return out;
    }

    private static String[] cells(String line) {
        return Arrays.stream(line.split("\\|", -1)).map(String::strip).toArray(String[]::new);
    }

    /** The class paths of each member of the workspace {@code lines} describe, made in {@code dir}. */
    static Map<String, ClassPaths> classPaths(Path dir, List<String> lines) throws Exception {
        Path repo = Files.createDirectories(dir.resolve("repo"));
        for (String[] junit : new String[][] {
            {"org.junit.jupiter", "junit-jupiter"}, {"org.junit.platform", "junit-platform-launcher"}
        }) ResolutionsTest.put(repo, junit[0], junit[1], "6.1.0", List.of(), List.of(), "jar", null);
        Map<String, String> members = new LinkedHashMap<>();
        for (String line : lines) {
            if (line.startsWith("lib ")) publish(repo, line.split(" "));
            else members.put(cells(line)[0], tables(cells(line)[1]));
        }
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                head("ws") + "[workspace]\nmembers = ["
                        + members.keySet().stream().map(m -> "\"" + m + "\"").collect(Collectors.joining(", "))
                        + "]\n");
        for (Map.Entry<String, String> m : members.entrySet()) {
            Files.writeString(
                    Files.createDirectories(root.resolve(m.getKey())).resolve("jk.toml"),
                    head(m.getKey()) + "[java.war]\n" + m.getValue());
        }
        List<Object> listed = new ArrayList<>();
        for (String n : members.keySet()) listed.add(J.obj("member", n, "name", n, "packs", List.of("java")));
        Members read = new Members(() -> "s");
        for (String n : members.keySet()) {
            Map<String, Object> answer = read.read(
                    J.obj("member", n, "dir", root.resolve(n).toString(), "version", "1", "workspace", listed));
            assertThat(J.maps(answer, "diagnostics")).isEmpty();
        }
        RepoGroup.clearProcessFetchCache();
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "fx", repo.toUri(), new Http(), new Cas(dir.resolve("cas")), RepoCredential.ANONYMOUS, false));
        Resolutions resolutions = new Resolutions(read);
        Map<String, ClassPaths> out = new LinkedHashMap<>();
        for (String n : members.keySet()) {
            Members.Member m = Objects.requireNonNull(read.get(n));
            Lockfile lock = ResolutionsTest.solveApplied(repos, resolutions, m);
            Resolutions.Resolved r = resolutions.selected(m, ResolutionsTest.locked(lock));
            Unshipped ships = Unshipped.of(m.build(), m.dir(), lock);
            out.put(
                    n,
                    new ClassPaths(
                            names(r.compileMain(), read.closure(n, ClasspathResolver.COMPILE_MAIN)),
                            names(r.runtime(), read.closure(n, ships.ships())),
                            names(r.warLib(), read.closure(n, ships.warLib())),
                            names(r.testRuntime(), read.closure(n, ClasspathResolver.TEST))));
        }
        return out;
    }

    private static Set<String> names(List<Resolutions.Pkg> packages, List<Members.Member> members) {
        return Stream.concat(
                        packages.stream()
                                .map(Resolutions.Pkg::id)
                                .filter(id -> id.startsWith("maven:s:"))
                                .map(id -> id.split(":")[2]),
                        members.stream().map(m -> "@" + m.id()))
                .collect(Collectors.toCollection(TreeSet::new));
    }

    /** {@code lib web base!log}: a library, and what its POM depends on. */
    private static void publish(Path repo, String[] words) throws Exception {
        ResolutionsTest.put(repo, "s", words[1], "1", List.of(), List.of(), "jar", null);
        Path pom = repo.resolve("s/" + words[1] + "/1/" + words[1] + "-1.pom");
        String deps = Arrays.stream(words)
                .skip(2)
                .map(word -> word.split("!"))
                .map(word -> "<dependency><groupId>s</groupId><artifactId>" + word[0]
                        + "</artifactId><version>1</version><exclusions>"
                        + Arrays.stream(word)
                                .skip(1)
                                .map(x -> excluded(x).split(":"))
                                .map(x -> "<exclusion><groupId>" + x[0] + "</groupId><artifactId>" + x[1]
                                        + "</artifactId></exclusion>")
                                .collect(Collectors.joining())
                        + "</exclusions></dependency>")
                .collect(Collectors.joining());
        Files.writeString(
                pom,
                "<project><modelVersion>4.0.0</modelVersion><groupId>s</groupId><artifactId>" + words[1]
                        + "</artifactId><version>1</version><dependencies>" + deps + "</dependencies></project>");
        Files.delete(pom.resolveSibling(pom.getFileName() + ".sha1"));
    }

    /** What {@code !log}, {@code !@api}, {@code !s*} (every library), {@code !@*}, {@code !*log} and {@code !**} exclude. */
    private static String excluded(String word) {
        if (word.startsWith("*")) return "*:" + word.substring(1);
        return word.startsWith("@") ? "x:" + word.substring(1) : "s:" + (word.equals("s*") ? "*" : word);
    }

    /** {@code main web!log, provided @api?}: a member's entries, {@code @} for a member and {@code ?} for optional. */
    private static String tables(String entries) {
        Map<Scope, StringBuilder> out = new TreeMap<>();
        for (String entry : entries.isEmpty() ? new String[0] : entries.split(", ")) {
            String[] of = entry.split(" ");
            String[] parts = of[1].split("!");
            String name = parts[0].replaceAll("[@?]", "");
            List<String> keys = new ArrayList<>();
            keys.add(parts[0].startsWith("@") ? "workspace = true" : "group = \"s\", version = \"1\"");
            if (parts[0].endsWith("?")) keys.add("optional = true");
            if (parts.length > 1) {
                keys.add("exclude = ["
                        + Arrays.stream(parts)
                                .skip(1)
                                .map(x -> "\"" + excluded(x) + "\"")
                                .collect(Collectors.joining(", "))
                        + "]");
            }
            out.computeIfAbsent(Scope.valueOf(of[0].toUpperCase(Locale.ROOT)), s -> new StringBuilder())
                    .append(name + " = { " + String.join(", ", keys) + " }\n");
        }
        StringBuilder toml = new StringBuilder();
        out.forEach((scope, rows) ->
                toml.append("[").append(scope.tomlTable()).append("]\n").append(rows));
        return toml.toString();
    }

    private static String head(String name) {
        return "name = \"" + name + "\"\nversion = \"1\"\n\n[java]\nversion = 25\ngroup = \"x\"\n\n";
    }
}
