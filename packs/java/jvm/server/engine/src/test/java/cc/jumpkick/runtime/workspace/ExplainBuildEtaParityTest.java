// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.workspace;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.engine.plugin.MemoryProbe;
import cc.jumpkick.runtime.SettledHostCalibration;
import cc.jumpkick.test.TestWorkers;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;

/**
 * HARD INVARIANT: {@code jk explain} and {@code jk build}'s countdown seed use one function
 * ({@link BuildService#estimateEtaMillis}) with the same defaults, and that function prices the
 * plan it is handed whichever compiler workers the forecast behind it could ask for a plan. If
 * these diverge, the feature is actively misleading — see docs/contributors/progress-contract.md.
 */
@ExtendWith(SettledHostCalibration.class)
class ExplainBuildEtaParityTest {

    @Test
    void auto_workers_resolve_wider_than_forced_serial() {
        // Both commands pass 0 ("auto") when -w is omitted, and 0 must not resolve like 1. With no
        // class-wall history the modest default is 2, still wider than a forced serial run, so an
        // explain does not price the suite as one JVM. The claim that the two defaults ARE both 0
        // is not testable from :engine; BuildExplainPlanOptionsParityTest in :cli parses one argv
        // against both commands and compares the plan inputs they derive.
        // On a host with room: the heap clamp would otherwise answer how loaded this machine is.
        MemoryProbe.forTests(new MemoryProbe.Memory(32L << 30, 16L << 30));
        try {
            int auto = TestWorkers.resolve(0, 24, 8);
            int forcedOne = TestWorkers.resolve(1, 24, 8);
            assertThat(auto).isGreaterThan(forcedOne);
            assertThat(forcedOne).isEqualTo(1);
        } finally {
            MemoryProbe.forTests(null);
        }
    }
}
