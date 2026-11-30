// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

class ChildPeakTest {

    /**
     * A test JVM's own reading of its peak, said as it ended, counts even when the JVM ended
     * between two reads (it was never read, or read before it grew): what jkd reserves next time
     * is no less than what it held.
     */
    @Test
    void aPeakAJvmReportsAsItEndsIsCounted() {
        try (ChildPeak peak = new ChildPeak()) {
            assertThat(peak.peakBytes()).isZero();
            peak.report(4242, 900L << 20);
            assertThat(peak.peakBytes()).isEqualTo(900L << 20);
            // Another JVM's report after the first ended: each its own, not added to a gone one.
            peak.report(4343, 300L << 20);
            assertThat(peak.peakBytes()).isEqualTo(900L << 20);
            peak.report(4242, 0);
            assertThat(peak.peakBytes()).isEqualTo(900L << 20);
        }
    }
}
