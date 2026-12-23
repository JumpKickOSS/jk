// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.JkThreads;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A forecast's lanes on the cpu pool read through the same projection, entry memo and plan-worker
 * limit as the forecast, and report to its progress listener.
 */
class ForecastCarryTest {

    @Test
    void a_lane_answers_from_the_forecasts_projection(@TempDir Path dir) throws Exception {
        Path root = dir.resolve("classes");
        ProjectedFiles projection = new ProjectedFiles(sha -> dir.resolve("cas").resolve(sha));
        projection.project(root, Map.of("p/C.class", "abc"));

        Map<String, String> onLane = ProjectedFiles.with(
                projection,
                () -> JkThreads.cpu().submit(() -> ProjectedFiles.at(root)).get());

        assertThat(onLane).containsExactly(Map.entry("p/C.class", "abc"));
        assertThat(JkThreads.cpu().submit(() -> ProjectedFiles.at(root)).get()).isNull();
    }
}
