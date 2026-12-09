// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/**
 * Guard the frozen wire field names. Renames here break every client build.
 */
class WireEnvelopeGoldenTest {

    @Test
    void hello_and_ack_carry_version_and_proto() {
        String hello = ProtoLifecycle.hello("0.12.0", "connect");
        assertThat(hello).contains("\"type\":\"hello\"");
        assertThat(hello).contains("\"version\":");
        assertThat(hello).contains("\"proto\":" + EngineProtocol.PROTOCOL);
        assertThat(hello).contains("\"purpose\":\"connect\"");

        String ack = ProtoLifecycle.helloAck("0.12.0", 1L, 100L, false, "bid");
        assertThat(ack).contains("\"type\":\"hello-ack\"");
        assertThat(ack).contains("\"startedAt\":");
        assertThat(ack).contains("\"proto\":" + EngineProtocol.PROTOCOL);
    }

    @Test
    void error_envelope_has_code_and_message() {
        String err = ProtoLifecycle.error(EngineProtocol.ERR_DEADLINE, "too long");
        assertThat(err).contains("\"type\":\"error\"");
        assertThat(err).contains("\"code\":\"deadline\"");
        assertThat(err).contains("\"message\":");
    }

    @Test
    void protocol_version_is_frozen_at_1() {
        assertThat(EngineProtocol.PROTOCOL).isEqualTo(1);
    }
}
