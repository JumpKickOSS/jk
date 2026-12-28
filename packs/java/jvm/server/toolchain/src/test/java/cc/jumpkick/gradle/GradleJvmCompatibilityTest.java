// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.jdk.JdkHit;
import cc.jumpkick.jdk.JdkVendor;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class GradleJvmCompatibilityTest {

    @Test
    void each_gradle_line_has_the_newest_jdk_it_runs_on() {
        assertThat(GradleJvmCompatibility.maxRunningJdk("8.3")).isEqualTo(20);
        assertThat(GradleJvmCompatibility.maxRunningJdk("8.14.2")).isEqualTo(24);
        assertThat(GradleJvmCompatibility.maxRunningJdk("9.0.0")).isEqualTo(24);
        assertThat(GradleJvmCompatibility.maxRunningJdk("9.7.1")).isEqualTo(25);
        assertThat(GradleJvmCompatibility.maxRunningJdk("9.9.0-milestone-1")).isEqualTo(25);
        assertThat(GradleJvmCompatibility.maxRunningJdk("7.6.4")).isEqualTo(19);
        assertThat(GradleJvmCompatibility.maxRunningJdk("6.8")).isEqualTo(15);
        assertThat(GradleJvmCompatibility.maxRunningJdk("wrapper")).isEqualTo(25);
        assertThat(GradleJvmCompatibility.minRunningJdk("9.5.1")).isEqualTo(17);
        assertThat(GradleJvmCompatibility.minRunningJdk("8.14")).isEqualTo(8);
    }

    @Test
    void the_engines_own_jdk_is_used_when_the_distribution_accepts_it() throws Exception {
        Path running = Path.of("/jdks/25");

        GradleJvmCompatibility.Pick pick = GradleJvmCompatibility.pick("9.7.1", running, 25, List::of, NO_INSTALL);

        assertThat(pick.javaHome()).isEqualTo(running);
        assertThat(pick.major()).isEqualTo(25);
    }

    @Test
    void an_older_wrapper_runs_on_the_newest_installed_jdk_under_its_ceiling() throws Exception {
        List<JdkHit> installed =
                List.of(hit("/jdks/25", "25.0.4.1"), hit("/jdks/17", "17.0.20.1"), hit("/jdks/21", "21.0.12.1"));

        GradleJvmCompatibility.Pick pick =
                GradleJvmCompatibility.pick("8.3", Path.of("/jdks/25"), 25, () -> installed, NO_INSTALL);

        assertThat(pick.javaHome()).isEqualTo(Path.of("/jdks/17"));
        assertThat(pick.major()).isEqualTo(17);
    }

    /** mapstruct-on-gradle's wrapper (8.3) on a machine whose only JDK is the engine's 25. */
    @Test
    void no_jdk_in_range_provisions_the_newest_lts_the_distribution_runs_on() throws Exception {
        List<Integer> asked = new ArrayList<>();
        GradleJvmCompatibility.JdkInstall install = major -> {
            asked.add(major);
            return Path.of("/jdks/temurin-" + major);
        };

        GradleJvmCompatibility.Pick pick = GradleJvmCompatibility.pick(
                "8.3", Path.of("/jdks/25"), 25, () -> List.of(hit("/jdks/25", "25.0.4.1")), install);

        assertThat(asked).containsExactly(17);
        assertThat(pick.javaHome()).isEqualTo(Path.of("/jdks/temurin-17"));
        assertThat(pick.major()).isEqualTo(17);
        assertThat(GradleJvmCompatibility.installMajor(8, 24)).isEqualTo(21);
        assertThat(GradleJvmCompatibility.installMajor(12, 16))
                .as("no LTS in range: the ceiling")
                .isEqualTo(16);
    }

    /** java-jwt's wrapper (6.9.2) runs on none of the JDKs jk builds on: an older one, installed or fetched. */
    @Test
    void a_wrapper_before_jdk_17_runs_on_an_older_jdk() throws Exception {
        List<JdkHit> none = List.of(hit("/jdks/25", "25.0.4.1"), hit("/jdks/17", "17.0.20.1"));
        List<JdkHit> old = List.of(hit("/jdks/17", "17.0.20.1"), hit("/jdks/8", "1.8.0_492"));
        List<Integer> asked = new ArrayList<>();
        GradleJvmCompatibility.JdkInstall install = major -> {
            asked.add(major);
            return Path.of("/tools/jdks/" + major);
        };
        Path running = Path.of("/jdks/25");

        assertThat(GradleJvmCompatibility.pick("6.9.2", running, 25, () -> none, install)
                        .major())
                .isEqualTo(11);
        assertThat(GradleJvmCompatibility.pick("7.2", running, 25, () -> none, install)
                        .major())
                .isEqualTo(11);
        assertThat(GradleJvmCompatibility.pick("4.0", running, 25, () -> none, install)
                        .major())
                .isEqualTo(8);
        assertThat(asked).containsExactly(11, 11, 8);
        assertThat(GradleJvmCompatibility.pick("6.9.2", running, 25, () -> old, NO_INSTALL))
                .isEqualTo(new GradleJvmCompatibility.Pick(Path.of("/jdks/8"), 8));
    }

    /** testng: its publishing plugin needs a newer JDK than its Gradle does; {@code gradlew} runs on JAVA_HOME. */
    @ParameterizedTest
    @CsvSource({"21.0.9, 8.11.1, 21", "1.8.0_514, 6.9.2, 8", "25.0.5, 8.11.1,", "11.0.33, 9.1.0,", "'', 8.11.1,"})
    void the_callers_java_home_runs_the_gradle_that_runs_on_it(
            String version, String gradle, @Nullable Integer major, @TempDir Path home) throws Exception {
        if (!version.isEmpty()) Files.writeString(home.resolve("release"), "JAVA_VERSION=\"" + version + "\"\n");
        Path javac = JdkFingerprint.javac(home);
        Files.createDirectories(javac.getParent());
        Files.createFile(javac);

        assertThat(GradleJvmCompatibility.callers(gradle, home.toString()))
                .isEqualTo(major == null ? null : new GradleJvmCompatibility.Pick(home, major));
        Files.delete(javac);
        assertThat(GradleJvmCompatibility.callers(gradle, home.toString())).isNull();
        assertThat(GradleJvmCompatibility.callers(gradle, null)).isNull();
    }

    /** {@code jk jdk install} refuses a JDK below jk's floor, so the refusal names what does work. */
    @Test
    void a_machine_with_no_old_jdk_to_fetch_is_told_of_java_home() {
        GradleJvmCompatibility.JdkInstall install = major -> {
            throw new IOException("the JetBrains JDK feed has no JDK 8 for WINDOWS/ARM64");
        };

        assertThatThrownBy(() -> GradleJvmCompatibility.pick("4.0", Path.of("/jdks/25"), 25, List::of, install))
                .hasMessageContaining("has no JDK 8 for WINDOWS/ARM64")
                .hasMessageContaining("set JAVA_HOME")
                .hasMessageNotContaining("jk jdk install");
    }

    @Test
    void a_failed_provisioning_is_refused_naming_the_range_the_cause_and_the_install_command() {
        GradleJvmCompatibility.JdkInstall install = major -> {
            throw new IOException("no JDK matches 17 on linux/riscv64");
        };

        assertThatThrownBy(() -> GradleJvmCompatibility.pick(
                        "8.3", Path.of("/jdks/25"), 25, () -> List.of(hit("/jdks/25", "25.0.4.1")), install))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("Gradle 8.3 needs JDK 8 to 20 and none is installed")
                .hasMessageContaining("installing JDK 17 failed: no JDK matches 17 on linux/riscv64")
                .hasMessageContaining("jk jdk install 17");
    }

    private static final GradleJvmCompatibility.JdkInstall NO_INSTALL = major -> {
        throw new AssertionError("an installed JDK fits; nothing is provisioned");
    };

    private static JdkHit hit(String home, String version) {
        return new JdkHit(Path.of(home), version, JdkVendor.fromFeed("Eclipse Adoptium", "Temurin"), "test");
    }
}
