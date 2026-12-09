// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/**
 * One spelling for the failing test's class name on diagnostic lines:
 * {@link EngineProtocol#TEST_CLASS_FIELD}. The wire shipped it twice per line — {@code testClass}
 * then a {@code class} alias, unconditionally paired — and every reader grew a fallback ladder.
 * These assertions read the wire text, not a round trip, so a re-grown alias cannot hide behind a
 * decoder that tolerates it.
 */
class DiagnosticClassSpellingTest {

    @Test
    void the_field_is_the_journals_persisted_spelling() {
        assertThat(EngineProtocol.TEST_CLASS_FIELD).isEqualTo("testClass");
    }
}
