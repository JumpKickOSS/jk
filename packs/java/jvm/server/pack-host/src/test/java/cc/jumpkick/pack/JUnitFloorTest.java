// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** Spring Boot 2.5 manages JUnit 5.7, which jk's test runner does not run on. */
class JUnitFloorTest {

    @ParameterizedTest
    @CsvSource({"1.7.2, false", "1.8.0, true", "1.8.2, true", "6.1.3, true"})
    void aPlatformOlderThanTheRunnersIsSaidWithTheVersionToWrite(String platform, boolean runs) {
        String said = JUnitFloor.tooOld("app", List.of(engine(platform)));

        if (runs) assertThat(said).isNull();
        else
            assertThat(said)
                    .contains("JUnit Platform " + platform)
                    .contains("Spring Boot manages from 2.6")
                    .contains("junit-jupiter = \"5.8.2\"");
    }

    @Test
    void testsWithoutTheJUnitPlatformHaveNothingToSay() {
        assertThat(JUnitFloor.tooOld("app", List.of())).isNull();
    }

    private static Resolutions.Pkg engine(String version) {
        return new Resolutions.Pkg(
                "maven:org.junit.platform:junit-platform-engine",
                version,
                "central",
                "a.jar",
                null,
                null,
                "sha256:0",
                1,
                null);
    }
}
