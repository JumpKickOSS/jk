// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class CaseSpoolTest {

    private static Map<String, Object> c(String cls, String name, String outcome, long ms) {
        return J.obj(
                "test",
                J.obj("container", new ArrayList<Object>(List.of(cls)), "case", name),
                "outcome",
                outcome,
                "durationMs",
                ms);
    }

    /**
     * A suite in one JVM that ran out of heap keeps the classes it finished green: the others'
     * cases go, and the classes with a failed case are named (they run again).
     */
    @Test
    void keepsOnlyTheClassesNamedAndNamesTheFailedOnes(@TempDir Path tmp) throws IOException {
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".results.cases"))) {
            spool.add(c("a.GreenTest", "adds", "passed", 3));
            spool.add(c("a.BigTest", "holds", "failed", 4));
            spool.add(c("a.HalfTest", "first", "passed", 1));
            assertThat(spool.failedClasses()).containsExactly("a.BigTest");
            spool.dropClassesExcept(Set.of("a.GreenTest"));
            assertThat(spool.failed()).isZero();
            assertThat(spool.failedClasses()).isEmpty();
            assertThat(spool.isEmpty()).isFalse();
            spool.dropClassesExcept(Set.of());
            assertThat(spool.isEmpty()).isTrue();
        }
    }

    @Test
    void writesTheCasesThenTheirContainersCounted(@TempDir Path tmp) throws IOException {
        Path spoolFile = tmp.resolve(".results.cases");
        Path report = tmp.resolve("cases.jsonl");
        try (CaseSpool spool = new CaseSpool(spoolFile)) {
            spool.add(c("a.FooTest", "adds", "passed", 3));
            spool.add(c("a.FooTest", "fails", "failed", 4));
            spool.add(c("a.BarTest", "skips", "skipped", 0));
            assertThat(spool.failed()).isEqualTo(1);
            spool.writeTo(report);
        }
        assertThat(spoolFile).doesNotExist();
        List<String> lines = Files.readAllLines(report, StandardCharsets.UTF_8);
        assertThat(lines).hasSize(5);
        assertThat(lines.get(0))
                .startsWith("{\"type\":\"test-case\",\"result\":")
                .contains("\"adds\"");
        assertThat(lines.get(3))
                .startsWith("{\"type\":\"test-container\",\"result\":")
                .contains("\"container\":[\"a.FooTest\"]", "\"tests\":2", "\"failed\":1", "\"skipped\":0")
                .contains("\"durationMs\":7");
        assertThat(lines.get(4)).contains("\"container\":[\"a.BarTest\"]", "\"tests\":1", "\"skipped\":1");
    }

    @Test
    void aClassThatRunsAgainIsReplacedByItsNewCases(@TempDir Path tmp) throws IOException {
        Path report = tmp.resolve("cases.jsonl");
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            spool.add(c("a.FooTest", "adds", "passed", 1));
            spool.add(c("a.BigTest", "big", "failed", 1));
            spool.dropClasses(Set.of("a.BigTest"));
            assertThat(spool.failed()).isZero();
            spool.add(c("a.BigTest", "big", "passed", 2));
            spool.writeTo(report);
            String text = Files.readString(report, StandardCharsets.UTF_8);
            assertThat(text).doesNotContain("\"outcome\":\"failed\"").contains("\"failed\":0");
            spool.clear();
            assertThat(spool.isEmpty()).isTrue();
            spool.writeTo(report);
            assertThat(Files.readString(report, StandardCharsets.UTF_8)).isEmpty();
        }
    }
}
