// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Which members of a workspace {@code jk image} builds an image of, and what it says when there is none. */
class ImagesTest {

    private static final String MAIN = "[java.application]\nmain = \"demo.Main\"\n";

    @TempDir
    Path dir;

    private Members members = new Members(() -> "s");

    @BeforeEach
    void workspace() throws Exception {
        members = new Members(() -> "s");
        read("core", "");
        read("service", "[java.dependencies]\ncore.workspace = true\n");
        read("rest", MAIN + "[java.dependencies]\nservice.workspace = true\n");
        read("worker", MAIN);
        read("broken", "[image]\nname = \"broken\"\n");
    }

    @Test
    void theProgramsShipAndTheLibrariesBesideThemAreLeftOut() {
        Programs.Choice c = choose(null, "core", "rest", "service", "worker");
        assertThat(c.members()).containsExactly("rest", "worker");
        assertThat(c.refusal()).isNull();
    }

    @Test
    void aWorkspaceWithNothingRunnableIsRefusedOnceNamingItsMembers() {
        Programs.Choice c = choose(null, "core", "service");
        assertThat(c.members()).isEmpty();
        assertThat(c.refusal()).isNotNull();
        assertThat(String.valueOf(c.refusal().get("message")))
                .startsWith("no image to build: none of core, service has a main class");
    }

    @Test
    void aSingleLibraryIsChosenForItsOwnRefusal() {
        assertThat(choose(null, "core").members()).containsExactly("core");
    }

    @Test
    void aMainOnTheCommandLineMakesAProgramOfALibrary() {
        assertThat(choose("demo.Main", "core", "service").members()).containsExactly("core", "service");
    }

    @Test
    void aMemberThatAsksForAnImageWithoutAMainIsNeverPassedOver() {
        assertThat(choose(null, "broken", "core", "rest").members()).containsExactly("broken", "rest");
    }

    private Programs.Choice choose(@Nullable String main, String... ids) {
        List<Object> asked = new ArrayList<>();
        for (String id : ids)
            asked.add(J.obj("member", id, "dir", dir.resolve(id).toString()));
        return Images.choose(J.obj("members", asked, "request", J.obj("image", J.obj("main", main))), members);
    }

    private void read(String name, String body) throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(d.resolve("jk.toml"), "name = \"" + name + "\"\n[java]\nversion = 25\n" + body);
        List<Object> workspace = new ArrayList<>();
        for (String s : List.of("core", "service", "rest", "worker", "broken"))
            workspace.add(J.obj("member", s, "name", s, "packs", List.of("java")));
        Map<String, Object> r = members.read(J.obj(
                "member",
                name,
                "dir",
                d.toString(),
                "version",
                "1.0.0",
                "workspace",
                workspace,
                // The member's own tables, as jkd sends them beside the file.
                "tables",
                body.startsWith("[image]")
                        ? J.obj("java", J.obj(), "image", J.obj("name", name))
                        : J.obj("java", J.obj()),
                "rootTables",
                J.obj("java", J.obj("group", "demo"))));
        assertThat(J.maps(r, "diagnostics")).as("%s", r.get("diagnostics")).isEmpty();
    }
}
