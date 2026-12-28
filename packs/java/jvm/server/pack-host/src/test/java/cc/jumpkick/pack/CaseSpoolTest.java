// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.lang.ref.WeakReference;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;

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

    /** How the spool is driven while the cases arrive, as a test run drives it. */
    enum Drive {
        /** No live report: every case waits for the results file. */
        SPOOLED,
        /** A live report: the classes that pass are published as they end, a failed one is held. */
        PUBLISHED,
        /** A rerun of a failed class: its cases that pass now are reported at attempt 2. */
        RERUN
    }

    /**
     * The spool holds no reported case: neither its map, nor the maps inside it, nor its name stay
     * reachable once {@code add} returns, whatever happens to them after (a suite of 85,000 cases
     * held as maps ran the driver out of heap). The driver's heap in a real run is sized from what
     * jkd offers and holds 100,000 maps easily, so no run of the driver shows it: what the spool
     * still reaches is counted here, through weak references a collection clears.
     */
    @ParameterizedTest
    @EnumSource(Drive.class)
    void holdsNoReportedCase(Drive drive, @TempDir Path tmp) throws Exception {
        int n = 2_000;
        List<WeakReference<Object>> reported = new ArrayList<>();
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".results.cases"))) {
            if (drive == Drive.PUBLISHED) spool.liveTo(tmp.resolve("results.live.jsonl"), true);
            if (drive == Drive.RERUN) {
                spool.add(c("a.Class0Test", "case 0 of a long name", "failed", 1));
                spool.retryFrom();
            }
            for (int i = 0; i < n; i++) {
                String cls = "a.Class" + (i % 10) + "Test";
                Map<String, Object> c = c(cls, "case " + i + " of a long name", i == 7 ? "failed" : "passed", 1);
                Object test = c.get("test");
                reported.add(new WeakReference<>(c));
                reported.add(new WeakReference<>(test));
                reported.add(new WeakReference<>(J.map(c, "test").get("case")));
                spool.add(c);
                if (drive == Drive.PUBLISHED && i % 500 == 499) spool.published(cls);
            }
            long held = stillReachable(reported);
            assertThat(held)
                    .as("objects of %d reported cases the spool still reaches", n)
                    .isZero();
            spool.writeTo(tmp.resolve("cases.jsonl"), List.of());
            assertThat(stillReachable(reported))
                    .as("after the results are written")
                    .isZero();
        }
    }

    /** How many of {@code refs} a collection leaves set: asked for again a few times while any are. */
    private static long stillReachable(List<WeakReference<Object>> refs) throws InterruptedException {
        long held = refs.size();
        for (int attempt = 0; attempt < 20 && held > 0; attempt++) {
            System.gc();
            Thread.sleep(attempt * 5L);
            held = refs.stream().filter(r -> r.get() != null).count();
        }
        return held;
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

    /**
     * A class that ends with no case failed goes to the live report at once, its cases and then its
     * containers, and is left out of the results file; a class with a failure, one still running
     * and one reported during a rerun wait for the results file. Together the two hold every case
     * once.
     */
    @Test
    void aClassThatPassedIsPublishedAsItEndsAndLeftOutOfTheResults(@TempDir Path tmp) throws IOException {
        Path live = tmp.resolve("results.live.jsonl");
        Path report = tmp.resolve("cases.jsonl");
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".results.cases"))) {
            spool.liveTo(live, true);
            spool.add(c("a.GreenTest", "adds", "passed", 3));
            spool.add(c("a.RedTest", "fails", "failed", 4));
            spool.add(c("a.GreenTest", "skips", "skipped", 0));
            spool.add(c("a.RedTest", "passes", "passed", 1));
            spool.add(c("a.RunningTest", "first", "passed", 1));
            assertThat(Files.readString(live)).as("nothing ended yet").isEmpty();
            spool.published("a.GreenTest");
            spool.published("a.RedTest");
            assertThat(Files.readAllLines(live, StandardCharsets.UTF_8))
                    .containsExactly(
                            "{\"type\":\"test-case\",\"result\":{\"test\":{\"container\":[\"a.GreenTest\"],\"case\":\"adds\"},"
                                    + "\"outcome\":\"passed\",\"durationMs\":3}}",
                            "{\"type\":\"test-case\",\"result\":{\"test\":{\"container\":[\"a.GreenTest\"],\"case\":\"skips\"},"
                                    + "\"outcome\":\"skipped\",\"durationMs\":0}}",
                            "{\"type\":\"test-container\",\"result\":{\"container\":[\"a.GreenTest\"],\"tests\":2,"
                                    + "\"failed\":0,\"skipped\":1,\"durationMs\":3}}");
            int mark = spool.retryFrom();
            spool.add(c("a.AgainTest", "late", "passed", 1));
            spool.published("a.AgainTest");
            spool.settleRetry(mark, Set.of(), Set.of());
            assertThat(spool.failed()).isEqualTo(1);
            spool.writeTo(report, List.of(Map.of("code", "java:tag-excluded")));
        }
        List<String> rest = Files.readAllLines(report, StandardCharsets.UTF_8);
        assertThat(rest).noneMatch(l -> l.contains("a.GreenTest"));
        assertThat(rest).endsWith("{\"type\":\"diagnostic\",\"diagnostic\":{\"code\":\"java:tag-excluded\"}}");
        assertThat(rest).filteredOn(l -> l.contains("test-case")).hasSize(4);
        assertThat(rest).anyMatch(l -> l.contains("test-container") && l.contains("a.RunningTest"));
        assertThat(Files.readAllLines(live, StandardCharsets.UTF_8)).hasSize(3);
    }

    /** A selection of methods runs a class whole again after a heap retry: nothing is final early. */
    @Test
    void aSelectionOfMethodsPublishesNothing(@TempDir Path tmp) throws IOException {
        Path live = tmp.resolve("results.live.jsonl");
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".results.cases"))) {
            spool.liveTo(live, false);
            spool.add(c("a.GreenTest", "adds", "passed", 3));
            spool.published("a.GreenTest");
            spool.writeTo(tmp.resolve("cases.jsonl"), List.of());
        }
        assertThat(live).isEmptyFile();
        assertThat(Files.readString(tmp.resolve("cases.jsonl"))).contains("a.GreenTest");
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
            spool.writeTo(report, List.of());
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
            spool.writeTo(report, List.of());
            String text = Files.readString(report, StandardCharsets.UTF_8);
            assertThat(text).doesNotContain("\"outcome\":\"failed\"").contains("\"failed\":0");
            spool.clear();
            assertThat(spool.isEmpty()).isTrue();
            spool.writeTo(report, List.of());
            assertThat(Files.readString(report, StandardCharsets.UTF_8)).isEmpty();
        }
    }

    /**
     * A rerun apart: the class that passes keeps the rerun's cases, the one that passed after
     * failing at attempt 2 and its container marked passedOnRerun; the class that fails again keeps
     * its first cases alone, so its failure is reported once.
     */
    @Test
    void aRerunApartKeepsWhatPassedAndTheFirstFailureOfWhatDidNot(@TempDir Path tmp) throws IOException {
        Path report = tmp.resolve("cases.jsonl");
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            spool.add(c("a.GreenTest", "adds", "passed", 1));
            spool.add(c("a.RaceTest", "reads", "failed", 3));
            spool.add(c("a.RaceTest", "other", "passed", 1));
            spool.add(c("a.BrokenTest", "breaks", "failed", 2));
            int mark = spool.retryFrom();
            spool.add(c("a.RaceTest", "reads", "passed", 3));
            spool.add(c("a.RaceTest", "other", "passed", 1));
            spool.add(c("a.BrokenTest", "breaks", "failed", 5));
            assertThat(spool.classesFrom(mark)).containsExactlyInAnyOrder("a.RaceTest", "a.BrokenTest");
            assertThat(spool.failedClassesFrom(mark)).containsExactly("a.BrokenTest");
            spool.settleRetry(mark, Set.of("a.RaceTest"), Set.of("a.BrokenTest"));
            assertThat(spool.failed()).isEqualTo(1);
            spool.writeTo(report, List.of());
        }
        List<String> lines = Files.readAllLines(report, StandardCharsets.UTF_8);
        List<String> cases = lines.stream().filter(l -> l.contains("test-case")).toList();
        assertThat(cases).hasSize(4);
        assertThat(cases.stream().filter(l -> l.contains("\"attempt\":2")))
                .singleElement()
                .asString()
                .contains("\"reads\"", "\"passed\"");
        assertThat(cases.stream().filter(l -> l.contains("a.BrokenTest")))
                .singleElement()
                .asString()
                .contains("\"durationMs\":2");
        assertThat(lines.stream().filter(l -> l.contains("passedOnRerun")))
                .singleElement()
                .asString()
                .contains("\"container\":[\"a.RaceTest\"]");
    }

    /** A case whose result was lost keeps its class red, and passing later is no pass on a rerun. */
    @Test
    void aLostResultIsRedAndNeverPassesOnARerun(@TempDir Path tmp) throws Exception {
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".results.cases"))) {
            spool.add(c("a.LostTest", "m()", "aborted", 1));
            assertThat(spool.failed()).isEqualTo(1);
            assertThat(spool.failedClasses()).containsExactly("a.LostTest");
            spool.retryFrom();
            spool.add(c("a.LostTest", "m()", "passed", 1));
            spool.writeTo(tmp.resolve("cases.jsonl"), List.of());
            assertThat(Files.readString(tmp.resolve("cases.jsonl")))
                    .contains("\"outcome\":\"aborted\"", "\"failed\":1")
                    .doesNotContain("attempt");
        }
    }
}
