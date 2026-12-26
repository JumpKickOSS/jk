// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Map;
import org.junit.jupiter.api.Test;

class UserHomeTest {

    private static final String PRIVATE = "/var/tmp/private-home";
    private static final String OTHER = "/var/tmp/other-home";

    @Test
    void unix_takes_home() {
        assertThat(UserHome.of(Map.of("HOME", PRIVATE, "USERPROFILE", OTHER)::get, false))
                .isEqualTo(PRIVATE);
    }

    @Test
    void windows_takes_the_user_profile_and_home_alone_is_none() {
        assertThat(UserHome.of(Map.of("HOME", OTHER, "USERPROFILE", PRIVATE)::get, true))
                .isEqualTo(PRIVATE);
        assertThat(UserHome.of(Map.of("HOME", PRIVATE)::get, true)).isNull();
    }

    @Test
    void blank_or_relative_is_no_home() {
        assertThat(UserHome.of(Map.of("HOME", "  ")::get, false)).isNull();
        assertThat(UserHome.of(Map.of("HOME", "relative/home")::get, false)).isNull();
        assertThat(UserHome.of(Map.<String, String>of()::get, true)).isNull();
    }

    @Test
    void a_child_jvm_gets_the_home_of_its_environment() {
        assertThat(UserHome.flags(Map.of("HOME", PRIVATE), false)).containsExactly("-Duser.home=" + PRIVATE);
        assertThat(UserHome.flags(Map.of("UserProfile", PRIVATE), true)).containsExactly("-Duser.home=" + PRIVATE);
        assertThat(UserHome.flags(Map.of(), false)).isEmpty();
    }

    @Test
    void a_home_the_user_set_through_the_jvms_options_stays() {
        assertThat(UserHome.flags(Map.of("HOME", PRIVATE, "JAVA_TOOL_OPTIONS", "-Xmx1g -Duser.home=" + OTHER), false))
                .isEmpty();
        assertThat(UserHome.flags(Map.of("HOME", PRIVATE, "JAVA_TOOL_OPTIONS", "-Xmx1g"), false))
                .containsExactly("-Duser.home=" + PRIVATE);
    }
}
