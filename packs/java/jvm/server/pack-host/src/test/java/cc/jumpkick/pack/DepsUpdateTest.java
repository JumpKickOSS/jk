// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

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
        LockGraph g = LockGraph.of(m.build(), Lockfile.EMPTY, m.dir(), FeatureSelection.DEFAULTS);
        List<Object> rows = Deps.updates(m, g, repos, List.of(only), new LinkedHashMap<>(), new Deps.Unasked(false));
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
}
