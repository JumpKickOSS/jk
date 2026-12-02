// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.m2;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;
import static org.junit.platform.engine.discovery.DiscoverySelectors.selectClass;

import cc.jumpkick.config.testing.HermeticReads;
import cc.jumpkick.m2.testing.MavenSettingsGlobal;
import java.util.Optional;
import org.junit.jupiter.api.ClassOrderer;
import org.junit.jupiter.api.Disabled;
import org.junit.jupiter.api.Order;
import org.junit.jupiter.api.Test;
import org.junit.platform.launcher.LauncherDiscoveryRequest;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;
import org.junit.platform.launcher.core.LauncherFactory;
import org.junit.platform.launcher.listeners.SummaryGeneratingListener;
import org.junit.platform.launcher.listeners.TestExecutionSummary;

/** A class that points the settings property at its own file and never restores it leaves the next class the original. */
class MavenSettingsBoundaryTest {

    /** What the property held before the launcher ran; the reading class compares against it. */
    private static volatile Optional<String> original = Optional.empty();

    @Test
    void the_class_after_one_that_leaves_the_settings_property_set_sees_the_original_value() {
        original = Optional.ofNullable(System.getProperty(MavenSettings.SETTINGS_PROPERTY));
        LauncherDiscoveryRequest request = LauncherDiscoveryRequestBuilder.request()
                .selectors(selectClass(SetsSettings.class), selectClass(ReadsSettings.class))
                .configurationParameter(
                        "junit.jupiter.testclass.order.default", ClassOrderer.OrderAnnotation.class.getName())
                .configurationParameter("junit.jupiter.conditions.deactivate", "org.junit.*DisabledCondition")
                .build();
        SummaryGeneratingListener listener = new SummaryGeneratingListener();
        LauncherFactory.create().execute(request, listener);
        TestExecutionSummary summary = listener.getSummary();

        assertThat(summary.getFailures())
                .extracting(f -> f.getTestIdentifier().getDisplayName() + ": " + f.getException())
                .isEmpty();
        assertThat(summary.getTestsSucceededCount()).as("both classes ran").isEqualTo(2);
        assertThat(Optional.ofNullable(System.getProperty(MavenSettings.SETTINGS_PROPERTY)))
                .isEqualTo(original);
    }

    /**
     * The boundary captures a class's globals before the sandbox's {@code beforeAll} names its
     * settings file, so it finds the property unset; putting that back must not leave the property
     * unset between two classes, where a reader goes to the real {@code ~/.m2/settings.xml}.
     */
    @Test
    void an_unset_capture_puts_back_the_sandbox_file() {
        String sandbox = HermeticReads.sandboxSettings();
        assumeTrue(sandbox != null, "outside a jk test sandbox");

        new MavenSettingsGlobal().restore("");

        assertThat(System.getProperty(MavenSettings.SETTINGS_PROPERTY)).isEqualTo(sandbox);
    }

    /** Runs only inside the launcher above, ahead of {@link ReadsSettings}. */
    @Disabled("run by MavenSettingsBoundaryTest")
    @Order(1)
    static class SetsSettings {

        @Test
        void sets_and_forgets() {
            System.setProperty(MavenSettings.SETTINGS_PROPERTY, "/nowhere/a-leaked-settings.xml");
        }
    }

    /** Runs only inside the launcher above, after {@link SetsSettings}. */
    @Disabled("run by MavenSettingsBoundaryTest")
    @Order(2)
    static class ReadsSettings {

        @Test
        void sees_the_original() {
            assertThat(Optional.ofNullable(System.getProperty(MavenSettings.SETTINGS_PROPERTY)))
                    .isEqualTo(original);
        }
    }
}
