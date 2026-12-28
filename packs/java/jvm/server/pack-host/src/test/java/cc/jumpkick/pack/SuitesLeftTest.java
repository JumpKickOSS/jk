// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The suites a run left out are a line each among its results, so a run answered from the cache says them too. */
class SuitesLeftTest {

    @Test
    void each_suite_is_one_line_with_the_most_any_part_of_the_run_counted(@TempDir Path dir) throws Exception {
        SuitesLeft left = new SuitesLeft();
        left.event(J.obj("suite", "integration", "tests", 102, "classes", 0));
        left.event(J.obj("suite", "integration", "tests", 40, "classes", 0));
        left.event(J.obj("suite", "e2e", "tests", 0, "classes", 0));
        Path report = Files.writeString(dir.resolve("results.jsonl"), "{}\n");

        left.writeTo(report);

        List<String> lines = Files.readAllLines(report);
        assertThat(lines).hasSize(3);
        assertThat(lines.get(1))
                .contains("\"core:suite-left\"")
                .contains("\"e2e\"")
                .doesNotContain("\"tests\"");
        assertThat(lines.get(2)).contains("\"integration\"").contains("\"tests\":102");
    }

    @Test
    void a_run_that_skips_classes_that_passed_recalls_what_the_run_before_counted(@TempDir Path dir) throws Exception {
        Path walls = dir.resolve("walls");
        SuitesLeft before = new SuitesLeft();
        before.event(J.obj("suite", "integration", "tests", 7, "classes", 1));
        before.remember(walls);
        SuitesLeft after = new SuitesLeft();
        after.recall(walls);
        Path report = Files.writeString(dir.resolve("results.jsonl"), "");
        after.writeTo(report);
        assertThat(Files.readString(report)).contains("\"tests\":7").contains("\"containers\":1");

        SuitesLeft none = new SuitesLeft();
        none.remember(walls);
        assertThat(walls.resolveSibling("walls.left")).doesNotExist();
    }
}
