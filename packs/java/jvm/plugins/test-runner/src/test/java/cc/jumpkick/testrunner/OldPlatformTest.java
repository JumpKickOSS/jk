// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/** A project on Jupiter 5.5 or 5.7 is told the version jk needs, not to add the Jupiter it has. */
class OldPlatformTest {

    @Test
    void a_platform_without_the_runners_types_is_too_old_and_the_oldest_is_named() {
        assertThat(TestRunner.tooOld(new NoClassDefFoundError("org/junit/platform/launcher/LauncherDiscoveryListener")))
                .isTrue();
        assertThat(TestRunner.tooOld(new IncompatibleClassChangeError(
                        "class A can not implement org.junit.platform.launcher.LauncherDiscoveryListener")))
                .isTrue();
        assertThat(TestRunner.tooOld(new NoClassDefFoundError("com/example/Missing")))
                .isFalse();
        assertThat(TestRunner.TOO_OLD).contains("JUnit Jupiter 5.8").contains("raise its version");
    }
}
