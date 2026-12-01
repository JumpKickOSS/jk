// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class SplitRerunTest {

    @Test
    void reRunsTheFailedClassesOnlyWhenJvmsOverlapped() {
        Set<String> failed = Set.of("a.TwoTest", "a.OneTest");
        assertThat(SplitRerun.again(failed, Set.of(), 2, false, true)).containsExactly("a.OneTest", "a.TwoTest");
        // One JVM at a time never raced: a rerun would only retry.
        assertThat(SplitRerun.again(failed, Set.of(), 1, false, true)).isEmpty();
        // Off, or a run a rerun does not answer (a hang, classes never run).
        assertThat(SplitRerun.again(failed, Set.of(), 2, false, false)).isEmpty();
        assertThat(SplitRerun.again(failed, Set.of(), 2, true, true)).isEmpty();
        // A class already kept apart failed alone: its failure stands.
        assertThat(SplitRerun.again(failed, Set.of("a.OneTest"), 4, false, true))
                .containsExactly("a.TwoTest");
        assertThat(SplitRerun.again(Set.of(), Set.of(), 4, false, true)).isEmpty();
    }

    @Test
    void moreFailedClassesThanTheCapAreNoRace() {
        List<String> many = new ArrayList<>();
        for (int i = 0; i <= SplitRerun.MAX_CLASSES; i++) many.add("a.T" + i);
        assertThat(SplitRerun.again(Set.copyOf(many), Set.of(), 4, false, true)).isEmpty();
        assertThat(SplitRerun.again(Set.copyOf(many.subList(0, SplitRerun.MAX_CLASSES)), Set.of(), 4, false, true))
                .hasSize(SplitRerun.MAX_CLASSES);
    }

    @Test
    void passedApartIsReportedAndFailedNothing() {
        List<String> again = List.of("a.OneTest", "a.TwoTest", "a.GoneTest");
        assertThat(SplitRerun.passedApart(again, Set.of("a.OneTest", "a.TwoTest"), Set.of("a.TwoTest")))
                .containsExactly("a.OneTest");
    }

    private static Path classFile(Path classes, String rel, String body) throws IOException {
        Path p = classes.resolve(rel);
        Files.createDirectories(p.getParent());
        Files.writeString(p, body);
        return p;
    }

    @Test
    void theMemoKeepsItsClassesUntilOneChanges(@TempDir Path tmp) throws IOException {
        Path classes = tmp.resolve("classes");
        classFile(classes, "a/OneTest.class", "one");
        classFile(classes, "a/OneTest$Inner.class", "inner");
        classFile(classes, "a/TwoTest.class", "two");
        Path memo = SplitRerun.memoFile(tmp.resolve("state/reads.json"));
        SplitRerun.write(memo, classes, Set.of("a.OneTest", "a.TwoTest"));
        List<String> discovered = List.of("a.OneTest", "a.TwoTest", "a.OtherTest");
        assertThat(SplitRerun.read(memo, classes, discovered)).containsExactly("a.OneTest", "a.TwoTest");
        // A selection that leaves a class out runs the rest apart and keeps the memo.
        assertThat(SplitRerun.read(memo, classes, List.of("a.TwoTest"))).containsExactly("a.TwoTest");
        // A nested class of one changed: the memo is dropped, the classes split again.
        classFile(classes, "a/OneTest$Inner.class", "inner, edited");
        assertThat(SplitRerun.read(memo, classes, discovered)).isEmpty();
        assertThat(memo).doesNotExist();
    }

    @Test
    void aClassGoneDropsTheMemo(@TempDir Path tmp) throws IOException {
        Path classes = tmp.resolve("classes");
        Path one = classFile(classes, "a/OneTest.class", "one");
        Path memo = SplitRerun.memoFile(tmp.resolve("reads.json"));
        SplitRerun.write(memo, classes, Set.of("a.OneTest"));
        Files.delete(one);
        assertThat(SplitRerun.read(memo, classes, List.of("a.OneTest"))).isEmpty();
        assertThat(SplitRerun.read(tmp.resolve("none"), classes, List.of("a.OneTest")))
                .isEmpty();
    }

    /**
     * The whole decision over a spool: a split over two JVMs with one class failing runs it again
     * apart, quietly; it passes, so the run is green, the class is named and remembered, and the
     * next split keeps it apart, after the others, in one JVM.
     */
    @Test
    void aClassThatPassesApartIsGreenSaidAndKeptApart(@TempDir Path tmp) throws Exception {
        Path classes = tmp.resolve("classes");
        classFile(classes, "a/RaceTest.class", "race");
        classFile(classes, "a/GreenTest.class", "green");
        Map<String, Object> spec =
                J.obj("readsFile", tmp.resolve("state/reads.json").toString());
        List<String> said = new ArrayList<>();
        AtomicBoolean quiet = new AtomicBoolean();
        List<String> runs = new ArrayList<>();
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun first = new SplitRerun(spec, spool, classes, said::add, quiet);
            List<String> queue = List.of("a.GreenTest", "a.RaceTest");
            assertThat(first.split(queue)).isEqualTo(queue);
            int exit = first.run(queue, 2, (cs, n) -> {
                runs.add(cs + "x" + n);
                spool.add(J.obj("test", J.obj("container", List.of("a.GreenTest"), "case", "g"), "outcome", "passed"));
                spool.add(J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "failed"));
                return 1;
            });
            exit = first.rerun(exit, 2, false, (cs, n) -> {
                runs.add(cs + "x" + n + (quiet.get() ? " quiet" : ""));
                spool.add(J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "passed"));
                return 0;
            });
            assertThat(exit).isZero();
            assertThat(spool.failed()).isZero();
            assertThat(runs).containsExactly("[a.GreenTest, a.RaceTest]x2", "[a.RaceTest]x1 quiet");
            assertThat(said).singleElement().asString().contains("1 test class passed when run apart", "a.RaceTest");
            assertThat(quiet).isFalse();

            runs.clear();
            said.clear();
            SplitRerun next = new SplitRerun(spec, spool, classes, said::add, quiet);
            List<String> rest = next.split(queue);
            assertThat(rest).containsExactly("a.GreenTest");
            next.run(rest, 2, (cs, n) -> {
                runs.add(cs + "x" + n);
                return 0;
            });
            assertThat(runs).containsExactly("[a.GreenTest]x2", "[a.RaceTest]x1");
            assertThat(said).singleElement().asString().contains("kept apart", "a.RaceTest");
        }
    }

    /** A class that fails apart too: the run stays red, nothing is said or remembered. */
    @Test
    void aClassThatFailsApartStaysRed(@TempDir Path tmp) throws Exception {
        Path classes = tmp.resolve("classes");
        classFile(classes, "a/BrokenTest.class", "broken");
        Map<String, Object> spec = J.obj("readsFile", tmp.resolve("reads.json").toString());
        List<String> said = new ArrayList<>();
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun r = new SplitRerun(spec, spool, classes, said::add, new AtomicBoolean());
            r.split(List.of("a.BrokenTest"));
            spool.add(J.obj("test", J.obj("container", List.of("a.BrokenTest"), "case", "b"), "outcome", "failed"));
            int exit = r.rerun(1, 3, false, (cs, n) -> {
                spool.add(J.obj("test", J.obj("container", List.of("a.BrokenTest"), "case", "b"), "outcome", "failed"));
                return 1;
            });
            assertThat(exit).isEqualTo(1);
            assertThat(spool.failed()).isEqualTo(1);
            assertThat(said).isEmpty();
            assertThat(SplitRerun.memoFile(tmp.resolve("reads.json"))).doesNotExist();
        }
    }

    /** {@code [java.test] rerun-apart = false}: the plan says so and nothing runs again. */
    @Test
    void offRunsNothingAgain(@TempDir Path tmp) throws Exception {
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun r = new SplitRerun(J.obj("rerunApart", false), spool, tmp, s -> {}, new AtomicBoolean());
            spool.add(J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "failed"));
            assertThat(r.rerun(1, 2, false, (cs, n) -> {
                        throw new AssertionError("ran again");
                    }))
                    .isEqualTo(1);
        }
    }
}
