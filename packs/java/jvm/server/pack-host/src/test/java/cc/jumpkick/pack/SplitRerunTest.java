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
import java.util.TreeMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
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
        // A class already kept apart failed alone: its failure stands (one kept together ran beside
        // the others, and is run again).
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
        SplitRerun.write(memo, classes, Map.of("a.OneTest", false, "a.TwoTest", true));
        assertThat(SplitRerun.read(memo, classes))
                .containsExactlyEntriesOf(new TreeMap<>(Map.of("a.OneTest", false, "a.TwoTest", true)));
        // A nested class of one changed: the memo is dropped, the classes split again.
        classFile(classes, "a/OneTest$Inner.class", "inner, edited");
        assertThat(SplitRerun.read(memo, classes)).isEmpty();
        assertThat(memo).doesNotExist();
    }

    @Test
    void aClassGoneIsForgottenAndTheOthersStay(@TempDir Path tmp) throws IOException {
        Path classes = tmp.resolve("classes");
        Path one = classFile(classes, "a/OneTest.class", "one");
        Path memo = SplitRerun.memoFile(tmp.resolve("reads.json"));
        classFile(classes, "a/TwoTest.class", "two");
        SplitRerun.write(memo, classes, Map.of("a.OneTest", false, "a.TwoTest", true));
        Files.delete(one);
        assertThat(SplitRerun.read(memo, classes)).containsExactlyEntriesOf(Map.of("a.TwoTest", true));
        assertThat(SplitRerun.read(tmp.resolve("none"), classes)).isEmpty();
    }

    /**
     * The whole decision over a spool: a split over two JVMs with one class failing runs it again
     * apart, quietly; it passes, so the run is green, the class is named and remembered, and the
     * next split runs it in one JVM of its own beside the others.
     */
    @Test
    void aClassThatPassesApartIsGreenSaidAndKeptTogether(@TempDir Path tmp) throws Exception {
        Path classes = tmp.resolve("classes");
        classFile(classes, "a/RaceTest.class", "race");
        classFile(classes, "a/GreenTest.class", "green");
        Map<String, Object> spec =
                J.obj("readsFile", tmp.resolve("state/reads.json").toString());
        List<String> said = new ArrayList<>();
        AtomicBoolean quiet = new AtomicBoolean();
        List<String> runs = new ArrayList<>();
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun first = new SplitRerun(spec, spool, classes, said::add, said::add, quiet);
            List<String> queue = List.of("a.GreenTest", "a.RaceTest");
            assertThat(first.split(queue)).isEqualTo(queue);
            int exit = first.run(queue, 2, (cs, n, id) -> {
                runs.add(cs + "x" + n);
                spool.add(J.obj("test", J.obj("container", List.of("a.GreenTest"), "case", "g"), "outcome", "passed"));
                spool.add(J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "failed"));
                return 1;
            });
            exit = first.rerun(exit, 2, false, (cs, n, id) -> {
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
            SplitRerun next = new SplitRerun(spec, spool, classes, said::add, said::add, quiet);
            List<String> rest = next.split(queue);
            assertThat(rest).containsExactly("a.GreenTest");
            next.run(rest, 2, (cs, n, id) -> {
                synchronized (runs) {
                    runs.add(cs + "x" + n + "@" + id);
                }
                return 0;
            });
            // Beside the others, in a JVM of its own (worker 2), not after them.
            assertThat(runs).containsExactlyInAnyOrder("[a.GreenTest]x1@1", "[a.RaceTest]x1@2");
            assertThat(said).singleElement().asString().contains("kept together in one test JVM beside", "a.RaceTest");
        }
    }

    /**
     * The kept-together group runs at the same time as the split's other JVMs: neither waits for
     * the other to end (the old order ran it after them, alone: about 4 s of assertj's wall).
     */
    @Test
    void theKeptGroupRunsBesideTheOthersAtOnce(@TempDir Path tmp) throws Exception {
        Path classes = tmp.resolve("classes");
        classFile(classes, "a/RaceTest.class", "race");
        Path memo = SplitRerun.memoFile(tmp.resolve("reads.json"));
        SplitRerun.write(memo, classes, Map.of("a.RaceTest", false));
        CountDownLatch both = new CountDownLatch(2);
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun r = new SplitRerun(
                    J.obj("readsFile", tmp.resolve("reads.json").toString()),
                    spool,
                    classes,
                    s -> {},
                    s -> {},
                    new AtomicBoolean());
            List<String> rest = r.split(List.of("a.GreenTest", "a.OtherTest", "a.RaceTest"));
            int exit = r.run(rest, 3, (cs, n, id) -> {
                both.countDown();
                // Each run waits for the other to have started: run one after the other, this never ends.
                if (!both.await(10, TimeUnit.SECONDS)) throw new AssertionError("ran one after the other: " + cs);
                return cs.contains("a.RaceTest") ? 0 : (n == 2 && id == 1 ? 0 : 7);
            });
            assertThat(exit).isZero();
        }
    }

    /**
     * A kept-together class that fails beside the others and passes alone is remembered apart: the
     * next split runs it after the others, with no other JVM of the suite running.
     */
    @Test
    void aKeptClassThatStillRacesIsKeptApart(@TempDir Path tmp) throws Exception {
        Path classes = tmp.resolve("classes");
        classFile(classes, "a/RaceTest.class", "race");
        Path reads = tmp.resolve("reads.json");
        SplitRerun.write(SplitRerun.memoFile(reads), classes, Map.of("a.RaceTest", false));
        Map<String, Object> spec = J.obj("readsFile", reads.toString());
        List<String> said = new ArrayList<>();
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun r = new SplitRerun(spec, spool, classes, said::add, said::add, new AtomicBoolean());
            List<String> rest = r.split(List.of("a.GreenTest", "a.RaceTest"));
            int exit = r.run(rest, 2, (cs, n, id) -> {
                if (cs.contains("a.RaceTest"))
                    spool.add(
                            J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "failed"));
                return cs.contains("a.RaceTest") ? 1 : 0;
            });
            exit = r.rerun(exit, 2, false, (cs, n, id) -> {
                spool.add(J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "passed"));
                return 0;
            });
            assertThat(exit).isZero();
            assertThat(said).last().asString().contains("run apart from now on", "a.RaceTest");
            assertThat(SplitRerun.read(SplitRerun.memoFile(reads), classes))
                    .containsExactlyEntriesOf(Map.of("a.RaceTest", true));

            List<String> runs = new ArrayList<>();
            SplitRerun next = new SplitRerun(spec, spool, classes, said::add, said::add, new AtomicBoolean());
            next.run(next.split(List.of("a.GreenTest", "a.RaceTest")), 2, (cs, n, id) -> {
                runs.add(cs + "x" + n);
                return 0;
            });
            assertThat(runs).containsExactly("[a.GreenTest]x2", "[a.RaceTest]x1");
            // Kept apart, it failed alone: its failure stands, no rerun.
            assertThat(SplitRerun.again(Set.of("a.RaceTest"), Set.of("a.RaceTest"), 2, false, true))
                    .isEmpty();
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
            SplitRerun r = new SplitRerun(spec, spool, classes, said::add, said::add, new AtomicBoolean());
            r.split(List.of("a.BrokenTest"));
            spool.add(J.obj("test", J.obj("container", List.of("a.BrokenTest"), "case", "b"), "outcome", "failed"));
            int exit = r.rerun(1, 3, false, (cs, n, id) -> {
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
            SplitRerun r =
                    new SplitRerun(J.obj("rerunApart", false), spool, tmp, s -> {}, s -> {}, new AtomicBoolean());
            spool.add(J.obj("test", J.obj("container", List.of("a.RaceTest"), "case", "r"), "outcome", "failed"));
            assertThat(r.rerun(1, 2, false, (cs, n, id) -> {
                        throw new AssertionError("ran again");
                    }))
                    .isEqualTo(1);
        }
    }

    /** A run of a few classes that finds a new one to keep apart does not forget the ones it left out. */
    @Test
    void aNarrowedRunKeepsWhatItLeftOut(@TempDir Path tmp) throws Exception {
        Path classes = tmp.resolve("classes");
        for (String c : List.of("Known", "Alone", "New", "Green")) classFile(classes, "a/" + c + "Test.class", c);
        Path reads = tmp.resolve("reads.json");
        Path memo = SplitRerun.memoFile(reads);
        SplitRerun.write(memo, classes, Map.of("a.KnownTest", false, "a.AloneTest", true));
        try (CaseSpool spool = new CaseSpool(tmp.resolve(".cases"))) {
            SplitRerun narrowed = new SplitRerun(
                    J.obj("readsFile", reads.toString()), spool, classes, s -> {}, s -> {}, new AtomicBoolean());
            List<String> queue = List.of("a.GreenTest", "a.NewTest");
            assertThat(narrowed.split(queue)).isEqualTo(queue);
            int exit = narrowed.run(queue, 2, (cs, n, id) -> {
                spool.add(J.obj("test", J.obj("container", List.of("a.NewTest"), "case", "r"), "outcome", "failed"));
                return 1;
            });
            exit = narrowed.rerun(exit, 2, false, (cs, n, id) -> {
                spool.add(J.obj("test", J.obj("container", List.of("a.NewTest"), "case", "r"), "outcome", "passed"));
                return 0;
            });
            assertThat(exit).isZero();
        }
        assertThat(SplitRerun.read(memo, classes))
                .isEqualTo(Map.of("a.KnownTest", false, "a.NewTest", false, "a.AloneTest", true));
    }
}
