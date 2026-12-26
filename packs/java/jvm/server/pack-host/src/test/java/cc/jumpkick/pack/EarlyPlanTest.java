// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What an early plan (PlanParams.early) plans at all. */
class EarlyPlanTest {

    /**
     * A Scala or Groovy member's compiles wait for the real plan, so an early plan does not plan the
     * member: it has no early resolution here, which planning it would refuse as an error.
     */
    @Test
    void aMemberWhoseCompilesWaitIsNotPlanned(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        for (String lang : List.of("scala", "groovy", "java")) {
            Path m = dir.resolve(lang);
            Path src = m.resolve("src/main/" + lang + "/app/A." + lang);
            Files.createDirectories(src.getParent());
            Files.writeString(src, "package app\n");
            Files.writeString(
                    m.resolve("jk.toml"), "name = \"" + lang + "\"\nversion = \"0.1.0\"\n\n[java]\nversion = 25\n");
            members.read(J.obj("member", lang, "dir", m.toString(), "name", lang));
        }
        Planner planner = new Planner(members, new Resolutions(members));
        assertThat(early(planner, dir, "scala", "groovy")).isEmpty();
        assertThatThrownBy(() -> early(planner, dir, "scala", "java"))
                .as("a Java member is planned, and refused without its early resolution")
                .hasMessage("no early resolution of java");
    }

    private static List<Map<String, Object>> early(Planner planner, Path dir, String... names) throws Exception {
        List<Object> in = List.of(names).stream()
                .<Object>map(n -> J.obj("member", n, "dir", dir.resolve(n).toString()))
                .toList();
        Map<String, Object> plan =
                planner.plan(J.obj("verb", "build", "early", true, "members", in), (type, fields) -> {});
        return J.maps(plan, "diagnostics");
    }
}
