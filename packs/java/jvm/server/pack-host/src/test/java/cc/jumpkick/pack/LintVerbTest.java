// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Map;
import org.junit.jupiter.api.Test;

class LintVerbTest {

    private static final LintVerb.Checks BUILD = new LintVerb.Checks(true, false);
    private static final LintVerb.Checks GUARD = new LintVerb.Checks(true, true);
    private static final LintVerb.Checks COMPILE = new LintVerb.Checks(false, false);

    /** The lint table's checks run where the verb judges the code (jk guard, jk test -g), not in build or test. */
    @Test
    void lintRunsUnderGuardAlone() {
        Map<String, Object> table = Map.of("checkstyle", "c.xml");
        assertThat(LintVerb.planned("lint", table, GUARD)).isTrue();
        assertThat(LintVerb.planned("lint", table, BUILD)).isFalse();
        assertThat(LintVerb.planned("lint", table, COMPILE)).isFalse();
        assertThat(LintVerb.planned("lint", Map.of(LintVerb.KEY, "guard"), BUILD))
                .isFalse();
    }

    /** run-on = "build" puts the checks back in every verb that builds the jar, guard among them. */
    @Test
    void runOnBuildLintsInEveryBuild() {
        Map<String, Object> table = Map.of(LintVerb.KEY, "build");
        assertThat(LintVerb.planned("lint", table, BUILD)).isTrue();
        assertThat(LintVerb.planned("lint", table, GUARD)).isTrue();
        assertThat(LintVerb.planned("lint", table, COMPILE)).isFalse();
    }

    /** Another plugin's check runs where the verb builds the jar, as before. */
    @Test
    void anotherPluginsCheckRunsInTheBuild() {
        assertThat(LintVerb.planned("acme", Map.of(), BUILD)).isTrue();
        assertThat(LintVerb.planned("acme", Map.of(), COMPILE)).isFalse();
    }

    /** The key places the steps and is not in their key: the table keys as it did without it. */
    @Test
    void theKeyIsNotKeyed() {
        Map<String, Object> table = Map.of("checkstyle", "c.xml", LintVerb.KEY, "build");
        assertThat(LintVerb.keyed("lint", table)).isEqualTo(Map.of("checkstyle", "c.xml"));
        assertThat(LintVerb.keyed("acme", table)).isSameAs(table);
    }
}
