// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class BspTargetsTest {

    @Test
    void a_build_with_no_module_list_is_one_target_displayed_by_its_coordinate(@TempDir Path dir) {
        String rootUri = BspJson.pathUri(dir);

        String json = BspTargets.json(null, dir, "g:demo");

        assertThat(json)
                .startsWith("{\"targets\":[")
                .contains("\"id\":{\"uri\":\"" + rootUri + "#root\"}")
                .contains("\"displayName\":\"g:demo\"")
                .contains("\"tags\":[\"library\"]");
    }

    @Test
    void a_root_without_a_coordinate_is_displayed_as_root(@TempDir Path dir) {
        assertThat(BspTargets.json(null, dir, " ")).contains("\"displayName\":\"root\"");
        assertThat(BspTargets.json(null, dir, null)).contains("\"displayName\":\"root\"");
    }

    @Test
    void a_suite_target_id_names_its_suite_and_a_module_target_none() {
        assertThat(BspTargets.suiteOf("file:///p#app" + BspTargets.SUITE_SEPARATOR + "it"))
                .isEqualTo("it");
        assertThat(BspTargets.suiteOf("file:///p#app")).isNull();
    }

    /**
     * A workspace's answer: one target per module, named, rooted and tagged by that module, its
     * dependencies the sibling targets it depends on, and a test target per suite beside the
     * module's default one; no target for the root itself.
     */
    @Test
    void a_workspace_is_one_target_per_module_named_and_rooted_by_it(@TempDir Path ws) throws Exception {
        Path lib = Files.createDirectories(ws.resolve("lib"));
        Path app = Files.createDirectories(ws.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), """
                name = "app"
                version = "1"

                [java]
                group = "g"

                [test.suites.integration]
                tags = ["integration"]
                """);
        String rootUri = BspJson.pathUri(ws);
        IdeWireModel model =
                model(List.of(lib.toString(), app.toString()), List.of("lib", "app"), List.of("", "demo.Main"));

        List<Map<String, Object>> targets = targets(BspTargets.json(model, ws, "g:root"));

        assertThat(targets)
                .extracting(t -> uri(t.get("id")))
                .containsExactly(rootUri + "#lib", rootUri + "#app", rootUri + "#app::integration");
        Map<String, Object> libTarget = targets.get(0);
        assertThat(libTarget)
                .containsEntry("displayName", "lib")
                .containsEntry("baseDirectory", BspJson.pathUri(lib))
                .containsEntry("tags", List.of("library"))
                .containsEntry("dependencies", List.of());
        Map<String, Object> appTarget = targets.get(1);
        assertThat(appTarget)
                .containsEntry("displayName", "app")
                .containsEntry("baseDirectory", BspJson.pathUri(app))
                .containsEntry("tags", List.of("application"))
                .containsEntry("dependencies", List.of(Map.of("uri", rootUri + "#lib")));
        assertThat(targets.get(2)).containsEntry("displayName", "app · integration");
    }

    /** A module the model lists without a name is displayed and identified by its directory's name. */
    @Test
    void a_module_without_a_name_takes_its_directorys(@TempDir Path ws) throws Exception {
        Path core = Files.createDirectories(ws.resolve("core"));
        IdeWireModel model = model(List.of(core.toString()), List.of(), List.of());

        List<Map<String, Object>> targets = targets(BspTargets.json(model, ws, "g:root"));

        assertThat(targets).singleElement().satisfies(t -> {
            assertThat(uri(t.get("id"))).isEqualTo(BspJson.pathUri(ws) + "#core");
            assertThat(t).containsEntry("displayName", "core").containsEntry("tags", List.of("library"));
        });
    }

    @SuppressWarnings("unchecked")
    private static List<Map<String, Object>> targets(String json) {
        Map<String, Object> answer = (Map<String, Object>) requireNonNull(MiniJson.parse(json));
        return (List<Map<String, Object>>) answer.get("targets");
    }

    @SuppressWarnings("unchecked")
    private static Object uri(Object id) {
        return ((Map<String, Object>) id).get("uri");
    }

    /** A workspace model of {@code dirs}; module 1, when there is one, depends on module 0. */
    private static IdeWireModel model(List<String> dirs, List<String> names, List<String> mains) {
        List<String> each = dirs.stream().map(d -> "").toList();
        return new IdeWireModel(
                null,
                "/ws",
                "demo",
                true,
                dirs,
                names,
                dirs.stream().map(d -> "25").toList(),
                mains,
                each,
                each,
                each,
                each,
                each,
                each,
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                dirs.size() > 1 && names.size() > 1
                        ? List.of("1|" + names.get(0) + "|" + IdeWireModel.SCOPE_COMPILE)
                        : List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                "",
                "",
                25,
                "",
                "",
                List.of(),
                dirs.stream().map(d -> "java").toList(),
                each,
                List.of(),
                List.of(),
                List.of(),
                List.of());
    }
}
