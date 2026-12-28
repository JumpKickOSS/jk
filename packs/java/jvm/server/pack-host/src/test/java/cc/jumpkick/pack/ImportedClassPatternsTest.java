// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.TestClassPatterns;
import cc.jumpkick.test.SuiteFilter;
import java.util.List;
import java.util.function.Predicate;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** An imported test file pattern, read by the grammar the test run uses, selects the classes Surefire would. */
class ImportedClassPatternsTest {

    @ParameterizedTest
    @CsvSource({
        "**/perf/SlowTest.java, perf.SlowTest p.perf.SlowTest a.b.perf.SlowTest, SlowTest p.SlowTest p.superperf.SlowTest perf.VerySlowTest",
        "**/perf/**, p.perf.A p.perf.q.A, p.A p.perfect.A",
        "**/perf/*Test.class, p.perf.ATest, p.perf.q.ATest p.ATest",
        "org/acme/*IT.java, org.acme.AIT, org.acme.x.AIT p.org.acme.AIT",
        "org/acme/**/*IT.java, org.acme.AIT org.acme.x.AIT, p.org.acme.AIT",
        "org/acme/**/FooIT.java, org.acme.FooIT org.acme.x.FooIT, org.acme.BarFooIT",
        "org/acme/, org.acme.A org.acme.x.A, org.B",
        "**/perf*, p.perfTest, p.perf.ATest",
        "**/Outer$*.class, p.Outer$In, p.Outer",
        "**/*Test.java, ATest p.q.ATest, p.TestA",
        "**/*Test.*, ATest p.q.ATest, p.TestA p.ATests",
        "org/acme/FooTest.*, org.acme.FooTest, p.FooTest org.acme.FooTests",
    })
    void selects(String ant, String selected, String left) {
        String mapped = TestClassPatterns.ant(ant);
        assertThat(mapped).isNotNull();
        Predicate<String> selects = SuiteFilter.selects(List.of(mapped));
        assertThat(selected.split(" ")).as(mapped).allMatch(selects);
        assertThat(left.split(" ")).as(mapped).noneMatch(selects);
    }
}
