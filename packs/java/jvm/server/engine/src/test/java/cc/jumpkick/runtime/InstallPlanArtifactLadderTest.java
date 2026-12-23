// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.BuildPlan;
import org.junit.jupiter.api.Test;

/**
 * The install plan must build every artifact the module declares, because the artifact it installs
 * is chosen from what is on disk — native binary, then minified jar, then fat jar, then the thin
 * jar with a launcher. A tail that never runs is a rung the ladder silently falls through.
 *
 * <p>{@code cache-install} takes the terminal, and {@link BuildPlan.Builder#build()} keeps only the
 * terminal's <em>upstream</em> closure. Requiring package-jar alone therefore pruned the assembly
 * and minified tails that {@code appendDeclaredTails} had just re-rooted the plan onto — so
 * {@code jk install} on a project declaring {@code assembly = true} built no fat jar and installed
 * a thin-jar launcher.
 */
class InstallPlanArtifactLadderTest {

    @Test
    void the_builder_reports_the_terminal_a_tail_would_displace() {
        assertThat(BuildPlan.builder("x").currentTerminal()).isNull();
        assertThat(BuildPlan.builder("x").terminal("package-jar").currentTerminal())
                .isEqualTo("package-jar");
    }
}
