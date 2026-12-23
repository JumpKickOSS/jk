package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Map;
import org.junit.jupiter.api.Test;

class RpcHomeTest {

    private static final String PRIVATE = "/var/tmp/private-home";
    private static final String OTHER = "/var/tmp/other-home";

    @Test
    void unixTakesHome() {
        assertThat(Rpc.homeOf(Map.of("HOME", PRIVATE, "USERPROFILE", OTHER)::get, false))
                .isEqualTo(PRIVATE);
    }

    @Test
    void windowsTakesUserProfile() {
        assertThat(Rpc.homeOf(Map.of("HOME", OTHER, "USERPROFILE", PRIVATE)::get, true))
                .isEqualTo(PRIVATE);
    }

    @Test
    void windowsWithHomeAloneHasNone() {
        assertThat(Rpc.homeOf(Map.of("HOME", PRIVATE)::get, true)).isNull();
    }

    @Test
    void blankOrRelativeIsNoHome() {
        assertThat(Rpc.homeOf(Map.of("HOME", "  ")::get, false)).isNull();
        assertThat(Rpc.homeOf(Map.of("HOME", "relative/home")::get, false)).isNull();
        assertThat(Rpc.homeOf(Map.<String, String>of()::get, true)).isNull();
    }
}
