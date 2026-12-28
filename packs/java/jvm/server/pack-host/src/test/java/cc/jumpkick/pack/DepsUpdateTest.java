// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LockGraph;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** An update finds and rewrites a version where it is written: a member's table, the workspace's or a plugin's. */
class DepsUpdateTest {

    @TempDir
    Path dir;

    private Lockfile lock = Lockfile.EMPTY;
    private final Members members = new Members(() -> "s");

    private Members.Member member(String name, String tables) throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(
                d.resolve("jk.toml"),
                "name = \"" + name + "\"\nversion = \"0.1.0\"\n\n[java]\nversion = 25\ngroup = \"com.example\"\n\n"
                        + tables);
        List<Object> workspace = new ArrayList<>();
        for (String n : List.of("app", "lib")) workspace.add(J.obj("member", n, "name", n, "packs", List.of("java")));
        Map<String, Object> r =
                members.read(J.obj("member", name, "dir", d.toString(), "version", "0.1.0", "workspace", workspace));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        return members.get(name);
    }

    private List<Map<String, Object>> updates(Members.Member m, String... only) throws Exception {
        RepoGroup.clearProcessFetchCache();
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "fx",
                dir.resolve("repo").toUri(),
                new Http(),
                new Cas(dir.resolve("cas")),
                RepoCredential.ANONYMOUS,
                false));
        List<LockGraph> paths = LockGraph.classPaths(m.build(), lock, m.dir(), FeatureSelection.DEFAULTS);
        List<Object> rows =
                Deps.updates(m, paths, repos, List.of(only), new LinkedHashMap<>(), new Deps.Unasked(false));
        return J.maps(J.obj("rows", rows), "rows");
    }

    private void publish(String group, String artifact, String... versions) throws Exception {
        for (String v : versions)
            ResolutionsTest.put(dir.resolve("repo"), group, artifact, v, List.of(), List.of(), "pom", null);
    }

    private Map<String, Object> move(String member, String pkg, String version) throws Exception {
        Map<String, Object> r = new Deps(members, new Resolutions(members))
                .edit(J.obj(
                        "member", member, "update", true, "add", List.of(J.obj("package", pkg, "version", version))));
        for (Map<String, Object> e : J.maps(r, "edits"))
            Files.writeString(Path.of(J.str(e, "file", "")), J.str(e, "text", ""));
        return r;
    }

    private String manifest(String name) throws Exception {
        return Files.readString(dir.resolve(name).resolve("jk.toml"));
    }

    @Test
    void a_plugins_platform_moves_in_its_own_table() throws Exception {
        for (String[] c : new String[][] {
            {"grails", "org.apache.grails", "grails-bom", ""},
            {"quarkus", "io.quarkus.platform", "quarkus-bom", ""},
            {"micronaut", "io.micronaut.platform", "micronaut-platform", ""},
            {"spring-boot", "org.springframework.boot", "spring-boot-dependencies", "platform = true\n"},
        }) {
            publish(c[1], c[2], "8.0.0", "8.0.1", "9.0.0");
            String pkg = "maven:" + c[1] + ":" + c[2];
            Members.Member m = member("app", "[java." + c[0] + "]\nversion = \"8.0.0\"\n" + c[3]);
            List<Map<String, Object>> rows = updates(m);
            assertThat(rows).as(c[0]).hasSize(1);
            assertThat(rows.getFirst())
                    .containsEntry("package", pkg)
                    .containsEntry("current", "8.0.0")
                    .containsEntry("selector", "8.0.0")
                    .containsEntry("compatible", "8.0.1")
                    .containsEntry("latest", "9.0.0")
                    .containsEntry("table", c[0]);
            assertThat(updates(m, c[0])).hasSize(1);
            assertThat(updates(m, "other")).isEmpty();

            Map<String, Object> r = move("app", pkg, "8.0.1");
            assertThat(J.strs(r, "changed")).containsExactly(pkg);
            assertThat(manifest("app")).contains("[java." + c[0] + "]\nversion = \"8.0.1\"\n" + c[3]);

            Members.Member range = member("app", "[java." + c[0] + "]\nversion = \"^8\"\n" + c[3]);
            assertThat(updates(range)).as(c[0]).isEmpty();
            assertThat(J.maps(move("app", pkg, "8.0.1"), "edits")).isEmpty();
        }
    }

    @Test
    void a_shared_version_moves_once_in_the_workspaces_manifest() throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                [workspace]
                members = ["app", "lib"]

                [workspace.java.dependencies]
                y = "org.demo:y:1.0"
                """);
        member("app", "[java.dependencies]\ny.workspace = true\n");
        member("lib", "[java.dependencies]\ny.workspace = true\n");
        String before = manifest("app");

        Map<String, Object> r = move("app", "maven:org.demo:y", "1.1");
        assertThat(J.strs(r, "changed")).containsExactly("maven:org.demo:y");
        assertThat(J.strs(r, "declared")).singleElement().asString().contains("for every member that uses it");
        assertThat(manifest(".")).contains("y = \"org.demo:y:1.1\"");
        assertThat(manifest("app")).isEqualTo(before);

        // The other member's edit finds it moved.
        Map<String, Object> again = move("lib", "maven:org.demo:y", "1.1");
        assertThat(J.maps(again, "edits")).isEmpty();
        assertThat(J.strs(again, "changed")).isEmpty();

        // jk add in one member does not write a version over a shared one.
        assertThatThrownBy(() -> new Deps(members, new Resolutions(members))
                        .edit(J.obj("member", "app", "add", List.of(J.obj("package", "org.demo:y", "version", "1.2")))))
                .hasMessageContaining("writes no version of its own");
    }

    @Test
    void a_members_own_version_moves_under_the_name_it_has_there() throws Exception {
        member("app", "[java.test-dependencies]\nmine = \"org.demo:y:1.0\"\n");
        Map<String, Object> r = move("app", "maven:org.demo:y", "1.1");
        assertThat(J.strs(r, "changed")).containsExactly("maven:org.demo:y");
        assertThat(manifest("app")).contains("mine = \"org.demo:y:1.1\"").doesNotContain("[java.dependencies]");
        assertThat(J.strs(move("app", "maven:org.demo:y", "1.1"), "changed")).isEmpty();
    }

    @Test
    void adding_a_member_of_the_workspace_says_how_one_is_declared() throws Exception {
        member("lib", "");
        member("app", "");
        for (String spelled : List.of("lib", "com.example:lib", "lib@1.0")) {
            assertThatThrownBy(() -> new Deps(members, new Resolutions(members))
                            .edit(J.obj("member", "app", "add", List.of(J.obj("package", spelled)))))
                    .as(spelled)
                    .isInstanceOf(Rpc.Failure.class)
                    .hasMessageContaining("lib is a member of this workspace: write lib.workspace = true under"
                            + " [java.dependencies]");
        }
        assertThat(manifest("app")).doesNotContain("lib");
    }

    /** What jk update is asked to move by a name that nothing of the member's answers to is unknown. */
    @Test
    void a_name_is_known_by_what_the_member_declares_or_locks() throws Exception {
        Members.Member m = member("app", """
                [java.quarkus]
                version = "8.0.0"
                [java.dependencies]
                z = "org.demo:zed:1.0"
                lib.workspace = true
                """);
        Lockfile lock = LockRows.lock(LockRows.jar("org.demo:deep", "1.0", "a".repeat(64), Scope.MAIN));
        List<DeclaredPlaces.Place> places = new DeclaredPlaces(m).all();
        for (String q : List.of("zed", "org.demo:zed", "maven:org.demo:zed", "deep", "quarkus", "lib"))
            assertThat(Deps.known(q, m.build(), lock, places)).as(q).isTrue();
        for (String q : List.of("nosuch", "org.demo:nosuch", "z"))
            assertThat(Deps.known(q, m.build(), lock, places)).as(q).isFalse();
    }

    private static Lockfile.Artifact row(String ga, String version, String dep, Scope... scopes) {
        return LockRows.jar(ga, version, "a".repeat(64), scopes[0])
                .withScopes(List.of(scopes))
                .withDeps(dep.isEmpty() ? List.of() : List.of(dep));
    }

    /** {@code guava} at 32 for main, at 30 for the processor that asks for it, each order of the rows. */
    private static List<Lockfile> locksWithAProcessorsOwn() {
        List<Lockfile.Artifact> rows = List.of(
                row("org.demo:guava", "32.0", "", Scope.MAIN),
                row("org.demo:guava", "30.0", "", Scope.PROCESSOR),
                row("org.demo:proc", "1.0", "org.demo:guava:jar:@30.0", Scope.PROCESSOR));
        return List.of(
                LockRows.lock(rows.toArray(Lockfile.Artifact[]::new)),
                LockRows.lock(rows.reversed().toArray(Lockfile.Artifact[]::new)));
    }

    /** outdated judges the version main has, and tells of the processors' own where they declare it. */
    @Test
    void a_processors_version_is_judged_apart_from_mains() throws Exception {
        publish("org.demo", "guava", "30.0", "30.1", "32.0", "32.1");
        publish("org.demo", "proc", "1.0");
        String main = "[java.dependencies]\nguava = \"org.demo:guava:32.0\"\n";
        String proc = "[java.processor-dependencies]\nproc = \"org.demo:proc:1.0\"\n";
        for (Lockfile locked : locksWithAProcessorsOwn()) {
            lock = locked;
            assertThat(updates(member("app", main + proc)))
                    .extracting(
                            u -> u.get("current"),
                            u -> u.get("compatible"),
                            u -> u.get("scope"),
                            u -> u.get("selector"))
                    .containsExactly(tuple("32.0", "32.1", "main", "32.0"));
            assertThat(updates(member("lib", main + proc + "guava = \"org.demo:guava:30.0\"\n")))
                    .extracting(
                            u -> u.get("current"),
                            u -> u.get("compatible"),
                            u -> u.get("scope"),
                            u -> u.get("selector"))
                    .containsExactly(tuple("32.0", "32.1", "main", "32.0"), tuple("30.0", "30.1", "processor", "30.0"));
        }
    }

    /** Each side's version is written where that side declares it. */
    @Test
    void an_update_moves_the_declarations_of_its_own_scopes() throws Exception {
        String tables = "[java.dependencies]\nguava = \"org.demo:guava:32.0\"\n\n"
                + "[java.processor-dependencies]\nguava = \"org.demo:guava:30.0\"\n";
        member("app", tables);
        Map<String, Object> r = new Deps(members, new Resolutions(members))
                .edit(J.obj(
                        "member",
                        "app",
                        "update",
                        true,
                        "add",
                        List.of(
                                J.obj("package", "maven:org.demo:guava", "version", "32.1", "scope", "main,test"),
                                J.obj("package", "maven:org.demo:guava", "version", "30.1", "scope", "processor"))));
        assertThat(J.maps(r, "edits"))
                .singleElement()
                .satisfies(e -> assertThat(J.str(e, "text", ""))
                        .contains("[java.dependencies]\nguava = \"org.demo:guava:32.1\"")
                        .contains("[java.processor-dependencies]\nguava = \"org.demo:guava:30.1\""));
    }

    /** The tree shows what each declared package brings on its own class path, and why each version is there. */
    @Test
    void the_tree_and_why_follow_each_class_paths_own_rows() throws Exception {
        Members.Member m = member("app", """
                [java.dependencies]
                guava = "org.demo:guava:32.0"
                [java.processor-dependencies]
                proc = "org.demo:proc:1.0"
                """);
        for (Lockfile locked : locksWithAProcessorsOwn()) {
            List<LockGraph> paths = LockGraph.classPaths(m.build(), locked, m.dir(), FeatureSelection.DEFAULTS);
            List<Map<String, Object>> tree = J.maps(J.obj("tree", Deps.tree(paths)), "tree");
            assertThat(tree)
                    .extracting(n -> n.get("package"), n -> n.get("version"), n -> n.get("scope"))
                    .containsExactly(
                            tuple("maven:org.demo:guava", "32.0", "main"),
                            tuple("maven:org.demo:proc", "1.0", "processor"));
            assertThat(J.maps(tree.get(1), "deps"))
                    .singleElement()
                    .satisfies(guava ->
                            assertThat(guava).containsEntry("version", "30.0").doesNotContainKey("note"));

            assertThat(Deps.reached(paths, "guava"))
                    .extracting(Deps.Reached::chain)
                    .containsExactly(
                            List.of("maven:org.demo:guava@32.0"),
                            List.of("maven:org.demo:proc@1.0", "maven:org.demo:guava@30.0"));
        }
    }

    /** The tests have main's version where their own dependencies alone would have another, and why says so. */
    @Test
    void why_says_whose_version_the_tests_have() throws Exception {
        Members.Member m = member("app", """
                [java.dependencies]
                curator = "org.demo:curator:5.9"
                [java.test-dependencies]
                nop = "org.demo:nop:2.0.20"
                """);
        Lockfile locked = LockRows.lock(
                row("org.demo:curator", "5.9", "org.demo:api:jar:@2.0.13", Scope.MAIN),
                row("org.demo:api", "2.0.13", "", Scope.MAIN),
                row("org.demo:api", "2.0.20", "", Scope.TEST),
                row("org.demo:nop", "2.0.20", "org.demo:api:jar:@2.0.20", Scope.TEST));
        List<LockGraph> paths = LockGraph.classPaths(m.build(), locked, m.dir(), FeatureSelection.DEFAULTS);

        assertThat(Deps.reached(paths, "api"))
                .extracting(Deps.Reached::chain, r -> Deps.pickedAs(r, locked))
                .containsExactly(
                        tuple(
                                List.of("maven:org.demo:curator@5.9", "maven:org.demo:api@2.0.13"),
                                "the version the whole graph agrees on"),
                        tuple(
                                List.of("maven:org.demo:nop@2.0.20", "maven:org.demo:api@2.0.13"),
                                "the version main has; the tests' own dependencies alone come to 2.0.20"));
    }
}
