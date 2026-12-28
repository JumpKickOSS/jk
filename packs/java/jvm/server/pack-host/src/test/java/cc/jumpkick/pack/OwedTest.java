// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** What a run says of the engines and classes that did not finish ({@link Owed}). */
class OwedTest {

    private static Map<String, Object> engine(String status, String why) {
        return J.obj(
                "event", "finished",
                "uniqueId", "[engine:plain]",
                "display", "Plain Engine",
                "type", "CONTAINER",
                "status", status,
                "throwable", J.obj("class", "java.lang.IllegalStateException", "message", why, "stack", "at a.B"));
    }

    private static Map<String, Object> unrun(String type, String engine, boolean test) {
        return J.obj("event", "unrun", "class", type, "engine", engine, "test", test);
    }

    private static List<String> said(Owed owed) {
        return owed.cases().stream()
                .map(c -> J.map(c, "test").get("container") + " " + c.get("outcome") + " " + c.get("message"))
                .toList();
    }

    @ParameterizedTest
    @CsvSource({
        "[engine:junit-jupiter], true",
        "[engine:junit-platform-suite]/[suite:a.S]/[engine:junit-jupiter], true",
        "[engine:junit-jupiter]/[class:a.B], false",
        "[engine:junit-jupiter]/[class:a.B]/[method:engine()], false",
    })
    void anEnginesOwnNodeIsToldFromWhatItRuns(String id, boolean engine) {
        assertThat(Owed.isEngine(id)).isEqualTo(engine);
    }

    @Test
    void anEngineThatFailedOnceAClassIsOneCaseWithItsReasonAndTheClassesItLeft() {
        Owed owed = new Owed();
        for (String c : List.of("a.A", "a.B", "a.C", "a.D", "a.E", "a.F", "a.G")) {
            assertThat(owed.took(engine("FAILED", "no licence"), c)).isTrue();
            assertThat(owed.took(unrun(c, "Plain Engine", false), c)).isTrue();
        }
        assertThat(owed.any()).isTrue();
        assertThat(said(owed))
                .containsExactly("[Plain Engine] aborted the test engine Plain Engine failed: no licence; not run: a.A,"
                        + " a.B, a.C, a.D, a.E and 2 more");
        assertThat(owed.cases().getFirst())
                .containsEntry("exception", "java.lang.IllegalStateException")
                .containsEntry("stack", "at a.B")
                .containsEntry("selector", Map.of());
    }

    @Test
    void whatRunsAgainIsNoLongerOwed() {
        Owed owed = new Owed();
        owed.took(engine("FAILED", "no licence"), "a.A");
        owed.took(unrun("a.A", "Plain Engine", false), "a.A");
        owed.took(unrun("a.B", null, false), "a.B");
        owed.again(Set.of("a.A"));
        assertThat(said(owed)).singleElement().asString().startsWith("[a.B] aborted listed as a test class");
        owed.took(engine("ABORTED", "no licence"), null);
        owed.again(null);
        assertThat(owed.any()).isFalse();
    }

    @Test
    void anEngineThatPassedAndTheTestsOfARunOweNothing() {
        Owed owed = new Owed();
        assertThat(owed.took(engine("SUCCESSFUL", ""), null)).isTrue();
        assertThat(owed.took(J.obj("event", "finished", "uniqueId", "[engine:plain]/[class:a.B]"), null))
                .isFalse();
        assertThat(owed.took(J.obj("event", "started", "uniqueId", "[engine:plain]"), null))
                .isFalse();
        assertThat(owed.any()).isFalse();
    }

    /** A class listed for its shape may hold no test; a run in which none did says so. */
    @Test
    void aRunOfGuessedClassesThatHeldNoTestSaysSo() {
        for (boolean declares : new boolean[] {true, false}) {
            Owed owed = new Owed();
            owed.guessed(Set.of("a.Base"));
            owed.took(unrun("a.Base", null, declares), "a.Base");
            assertThat(owed.any()).isFalse();
            List<Object> codes = new ArrayList<>();
            owed.emptyRun(w -> codes.add(w.get("code")));
            assertThat(codes).containsExactly(declares ? RunnerWarnings.NO_TESTS : RunnerWarnings.NO_TEST_CLASSES);
            owed.took(J.obj("event", "finished", "uniqueId", "[engine:v]/[runner:a.T]"), "a.T");
            codes.clear();
            owed.emptyRun(w -> codes.add(w.get("code")));
            assertThat(codes).isEmpty();
        }
    }
}
