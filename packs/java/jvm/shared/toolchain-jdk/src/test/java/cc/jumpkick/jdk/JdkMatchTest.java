// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.ToolchainSpec;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;

class JdkMatchTest {

    @Test
    void a_required_version_admits_nothing_else() {
        JdkHit older = hit("25.0.3", JdkVendor.TEMURIN);
        JdkHit exact = hit("25.0.4", JdkVendor.TEMURIN);
        JdkHit newer = hit("25.1.0", JdkVendor.TEMURIN);
        ToolchainSpec required = required("", "25.0.4");
        assertThat(JdkMatch.choose(List.of(older, newer), required)).isEmpty();
        assertThat(JdkMatch.choose(List.of(older, exact, newer), required)).contains(exact);
    }

    @Test
    void a_required_vendor_admits_no_other_vendor() {
        JdkHit corretto = hit("25.0.9", JdkVendor.CORRETTO);
        JdkHit temurin = hit("25.0.4", JdkVendor.TEMURIN);
        assertThat(JdkMatch.choose(List.of(corretto), required("temurin", ""))).isEmpty();
        assertThat(JdkMatch.choose(List.of(corretto, temurin), required("temurin", "")))
                .contains(temurin);
    }

    /** A patch floor holds within its major, whose newest install is taken. */
    @Test
    void a_floor_takes_the_newest_install_of_its_major() {
        JdkHit below = hit("25.0.4", JdkVendor.TEMURIN);
        JdkHit v25 = hit("25.0.6", JdkVendor.CORRETTO);
        JdkHit newest = hit("25.0.9", JdkVendor.TEMURIN);
        JdkHit v26 = hit("26.0.1", JdkVendor.TEMURIN);
        ToolchainSpec floor = required("", ">=25.0.5");
        assertThat(JdkMatch.choose(List.of(below, v25, v26, newest), floor)).contains(newest);
        assertThat(JdkMatch.choose(List.of(below, v26), floor)).isEmpty();
    }

    @Test
    void install_spec_is_vendor_and_major_and_an_exact_build_itself() {
        assertThat(JdkMatch.installSpec(required("corretto", ">=21.0.4"))).isEqualTo("corretto-21");
        assertThat(JdkMatch.installSpec(required("corretto", "21"))).isEqualTo("corretto-21");
        assertThat(JdkMatch.installSpec(required("", ">=25.0.5"))).isEqualTo("25");
        assertThat(JdkMatch.installSpec(required("temurin", "25.0.4"))).isEqualTo("temurin-25.0.4");
        assertThat(JdkMatch.installSpec(required("temurin", ""))).isEqualTo("temurin");
    }

    private static ToolchainSpec required(String vendor, String version) {
        return new ToolchainSpec("", "", vendor, version);
    }

    private static JdkHit hit(String version, JdkVendor vendor) {
        return new JdkHit(Path.of("/jdks", vendor.name() + "-" + version), version, vendor, "jk");
    }
}
