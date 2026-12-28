// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.AbstractTestDescriptor;
import org.junit.platform.engine.support.descriptor.MethodSource;

/** A method is selected by the name a person knows it by. */
class MethodSelectionTest {

    @Test
    void aFeatureWhoseMethodNameIsGeneratedIsSelectedByItsTitle() {
        assertThat(selects("sum of #x", "$spock_feature_0_1", "sum of #x")).isTrue();
        assertThat(selects("sum*", "$spock_feature_0_1", "sum of #x")).isTrue();
        assertThat(selects("adds", "$spock_feature_0_1", "sum of #x")).isFalse();
    }

    @Test
    void aMethodAPersonNamedIsSelectedByThatNameAlone() {
        assertThat(selects("adds", "adds", "adds two numbers")).isTrue();
        assertThat(selects("adds two numbers", "adds", "adds two numbers")).isFalse();
    }

    private static boolean selects(String selection, String method, String title) {
        TestDescriptor test =
                new AbstractTestDescriptor(
                        UniqueId.forEngine("x").append("feature", method), title, MethodSource.from("a.S", method)) {
                    @Override
                    public Type getType() {
                        return Type.TEST;
                    }
                };
        return Objects.requireNonNull(MethodSelection.filter(MethodSelection.parse(List.of("^a\\.S$#" + selection))))
                .apply(test)
                .included();
    }
}
