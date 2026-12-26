// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestPickTest {

    @Test
    void containersAndCasesAreClassPatterns() {
        assertThat(TestPick.classPatterns(List.of("FooTest", "Bar#baz"), List.of("a", "b")))
                .containsExactly("FooTest#a", "FooTest#b", "Bar#baz");
        assertThat(TestPick.classPatterns(List.of(), List.of("a"))).containsExactly("*#a");
        assertThat(TestPick.classPatterns(List.of("com.x.*IT"), List.of())).containsExactly("com.x.*IT");
    }

    @Test
    void aRequestWithoutTestsSelectsNothing() {
        TestPick p = TestPick.of(J.obj("profile", "ci"));
        assertThat(p.given).isFalse();
        assertThat(p.profile).isEqualTo("ci");
        TestPick q = TestPick.of(J.obj("tests", J.obj("suites", List.of("slow"), "coverage", true)));
        assertThat(q.given).isTrue();
        assertThat(q.selection.suites()).containsExactly("slow");
        // jk test -T: coverage is honoured (the JaCoCo agent on the test JVMs), not refused.
        assertThat(q.unsupported).isEmpty();
        assertThat(q.coverage).isTrue();
    }

    /**
     * What the pack says it found beside a simple layout's sources is from before it resolves the
     * suites: one that comes in between is resolved and not said, so jkd, which finds it, drops the
     * answer.
     */
    @Test
    void theSearchForSuitesComesBeforeTheyAreResolved(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nlayout = \"simple\"\n");
        Files.writeString(Files.createDirectories(dir.resolve("perf/src")).resolve("P.java"), "class P {}\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", ".", "dir", dir.toString()));
        Planner.Picked picked =
                new Planner.Picked(TestPick.of(J.obj("tests", J.obj("allSuites", true))), new ArrayList<>());
        List<String> roots = picked.suiteRoots(members.get("."), m -> {
            try {
                Files.writeString(
                        Files.createDirectories(dir.resolve("late/src")).resolve("L.java"), "class L {}\n");
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
            return picked.pick().extraSuiteRoots(m);
        });
        assertThat(roots).containsExactlyInAnyOrder("perf/src", "late/src");
        assertThat(picked.searchedForSrc.values()).containsExactly(List.of("perf"));
    }

    /**
     * A class pattern matches a test under {@code [java.test] extra-src} (guava-tests' tests are all
     * in {@code test/}): the scan once read only the layout's and the suites' roots, and {@code jk
     * test -S} answered No Tests Matched for a class the run would have found.
     */
    @Test
    void aClassUnderTestExtraSrcMayMatch(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java.test]\nextra-src = [\"qa\"]\n");
        Path test = Files.createDirectories(dir.resolve("qa/com/example")).resolve("GreeterTest.java");
        Files.writeString(test, "package com.example;\nclass GreeterTest {}\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", ".", "dir", dir.toString()));
        Members.Member m = members.get(".");
        TestPick pick = TestPick.of(J.obj("tests", J.obj("containers", List.of("com.example.GreeterTest"))));
        List<String> layout = CaseLaunches.testSourceRoots(m, List.of());
        assertThat(pick.mayMatch(m, pick.forMember(m), layout)).isTrue();
        assertThat(pick.mayMatch(
                        m,
                        TestPick.of(J.obj("tests", J.obj("containers", List.of("GreeterTest"))))
                                .forMember(m),
                        layout))
                .as("a simple name")
                .isTrue();
        TestPick other = TestPick.of(J.obj("tests", J.obj("containers", List.of("com.example.OtherTest"))));
        assertThat(other.mayMatch(m, other.forMember(m), layout)).isFalse();
    }

    /** An extra-src entry that is one file, and a Kotlin file its class's name does not name. */
    @Test
    void aClassIsFoundInASingleFileAndByWhatAKotlinFileDeclares(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"), "name = \"app\"\n[java.test]\nextra-src = [\"qa/GreeterTest.java\"]\n");
        Files.writeString(
                Files.createDirectories(dir.resolve("qa")).resolve("GreeterTest.java"),
                "package com.example;\nclass GreeterTest {}\n");
        Files.writeString(
                Files.createDirectories(dir.resolve("src/test/kotlin")).resolve("Specs.kt"),
                "package com.example\nclass FirstSpec\nclass SecondSpec\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", ".", "dir", dir.toString()));
        Members.Member m = members.get(".");
        List<String> sources = CaseLaunches.testSourceRoots(m, List.of());
        for (String asked : List.of("com.example.GreeterTest", "GreeterTest", "com.example.SecondSpec")) {
            TestPick pick = TestPick.of(J.obj("tests", J.obj("containers", List.of(asked))));
            assertThat(pick.mayMatch(m, pick.forMember(m), sources)).as(asked).isTrue();
        }
        TestPick other = TestPick.of(J.obj("tests", J.obj("containers", List.of("qa.GreeterTest2"))));
        assertThat(other.mayMatch(m, other.forMember(m), sources)).isFalse();
    }
}
