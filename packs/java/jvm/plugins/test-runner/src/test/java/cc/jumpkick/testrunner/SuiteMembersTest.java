// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.AbstractTestDescriptor;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.EngineDescriptor;
import org.junit.platform.launcher.PostDiscoveryFilter;

/** Which class places a test in a suite of the run: its own, or the JUnit suite that runs it. */
class SuiteMembersTest {

    /** jgrapht: Surefire includes FastTestSuite alone, a JUnit {@code @Suite} whose classes no pattern names. */
    @ParameterizedTest
    @CsvSource({
        "p.FastTestSuite, p.ATest, p[.]FastTestSuite, true",
        "p.FastTestSuite, p.ATest, p[.]ATest, false",
        "p.OuterTest, p.OuterTest$Inner, p[.]OuterTest[$]Inner, true",
        "p.OuterTest, p.OuterTest$Inner, p[.]OuterTest, false",
    })
    void a_class_a_suite_runs_is_placed_by_the_suite(String outer, String holder, String classes, boolean runs) {
        PostDiscoveryFilter filter =
                Objects.requireNonNull(SuiteMembers.filter(List.of(SuiteMembers.parse("||" + classes))));

        TestDescriptor engine = new EngineDescriptor(UniqueId.forEngine("e"), "e");
        TestDescriptor test = child(child(child(engine, outer), holder), null);

        assertThat(filter.apply(test).included()).isEqualTo(runs);
    }

    private static TestDescriptor child(TestDescriptor parent, @Nullable String className) {
        TestSource source = className == null ? null : ClassSource.from(className);
        TestDescriptor child = new AbstractTestDescriptor(parent.getUniqueId().append("node", "x"), "x", source) {
            @Override
            public Type getType() {
                return source == null ? Type.TEST : Type.CONTAINER;
            }
        };
        parent.addChild(child);
        return child;
    }
}
