// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A failed case's place: the file that declares its class, and the line of its own frame. */
class TestSitesTest {

    @TempDir
    Path dir;

    private static final String ASSERTED = "org.opentest4j.AssertionFailedError: expected: <1> but was: <2>\n"
            + "\tat org.junit.jupiter.api.AssertionUtils.fail(AssertionUtils.java:38)\n";

    @Test
    void theTopmostFrameOfTheTestsOwnClassGivesTheLine() throws Exception {
        Path test = write("src/test/java/a/FooTest.java", "package a;\nclass FooTest {}\n");
        assertThat(at(
                        List.of("a.FooTest"),
                        ASSERTED + "\tat a.FooTest.check(FooTest.java:9)\n\tat a.FooTest.adds(FooTest.java:21)\n"))
                .isEqualTo(place(test, 9));
        assertThat(at(List.of("a.FooTest", "Inner"), ASSERTED + "\tat app//a.FooTest$Inner.adds(FooTest.java:30)\n"))
                .as("a nested class's, behind a loader's name")
                .isEqualTo(place(test, 30));
        assertThat(at(List.of("a.SuiteOfThem", "a.FooTest"), ASSERTED + "\tat a.FooTest.adds(FooTest.java:3)\n"))
                .as("run by a suite class")
                .isEqualTo(place(test, 3));
    }

    /** A Kotlin or Groovy file lies where it likes, under any name, with any number of classes. */
    @Test
    void theFileIsTheOneThatDeclaresTheClass() throws Exception {
        write("src/test/kotlin/Specs.kt", "package b\nclass OtherTest\n");
        Path specs = write("src/test/kotlin/deep/Specs.kt", "package a\n\nclass FirstTest\nclass SecondTest\n");
        assertThat(at(List.of("a.SecondTest"), "\tat a.SecondTest.adds two (ints)(Specs.kt:4)\n"))
                .isEqualTo(place(specs, 4));
        Path groovy = write("src/test/groovy/x/MathSpec.groovy", "package a\nclass MathSpec {}\n");
        assertThat(at(List.of("a.MathSpec"), "\tat a.MathSpec.$spock_feature_0_0(MathSpec.groovy:7)\n"))
                .isEqualTo(place(groovy, 7));
    }

    @Test
    void generatedSourcesAndSingleFilesAreSearched() throws Exception {
        Path generated = write("target/plugin/gen/java/a/GenTest.java", "package a;\nclass GenTest {}\n");
        Path one = write("checks/OneTest.java", "package a;\nclass OneTest {}\n");
        TestSites sites = new TestSites(List.of(dir.resolve("target/plugin/gen/java"), one, dir.resolve("absent")));
        assertThat(sites.locate(List.of("a.GenTest"), "\tat a.GenTest.t(GenTest.java:2)\n"))
                .isEqualTo(place(generated, 2));
        assertThat(sites.locate(List.of("a.OneTest"), "\tat a.OneTest.t(OneTest.java:2)\n"))
                .isEqualTo(place(one, 2));
    }

    @Test
    void noPlaceRatherThanAWrongOne() throws Exception {
        write("src/test/java/a/BaseTest.java", "package a;\nabstract class BaseTest {}\n");
        write("src/test/java/a/FooTest.java", "package a;\nclass FooTest extends BaseTest {}\n");
        assertThat(at(List.of("a.FooTest"), "\tat a.BaseTest.inherited(BaseTest.java:5)\n"))
                .as("no frame of its own")
                .isNull();
        assertThat(at(List.of("a.FooTest"), "\tat a.FooTest.t(Native Method)\n\tat a.FooTest.t(Unknown Source)\n"))
                .isNull();
        assertThat(at(List.of("z.FooTest"), "\tat z.FooTest.t(FooTest.java:5)\n"))
                .as("the file of that name declares another package's class")
                .isNull();
        write("src/test/kotlin/FooTest.java", "package a;\nclass FooTest {}\n");
        assertThat(at(List.of("a.FooTest"), "\tat a.FooTest.t(FooTest.java:5)\n"))
                .as("two files declare it")
                .isNull();
        assertThat(at(List.of("a.FooTest"), null)).isNull();
    }

    private @Nullable Map<String, Object> at(List<String> container, @Nullable String stack) {
        return new TestSites(List.of(
                        dir.resolve("src/test/java"), dir.resolve("src/test/kotlin"), dir.resolve("src/test/groovy")))
                .locate(container, stack);
    }

    private static Map<String, Object> place(Path file, int line) {
        return J.obj("file", file.toString(), "line", line);
    }

    private Path write(String rel, String text) throws IOException {
        Path f = dir.resolve(rel);
        Files.createDirectories(f.getParent());
        return Files.writeString(f, text);
    }
}
