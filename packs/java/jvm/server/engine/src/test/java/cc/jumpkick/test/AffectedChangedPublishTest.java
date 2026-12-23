// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.AffectedChanged;
import org.junit.jupiter.api.Test;

class AffectedChangedPublishTest {

    @Test
    void abi_wins_when_two_modules_vote_on_one_type() {
        AffectedChanged carrier = new AffectedChanged();
        carrier.put("com.acme.Foo", "BODY");
        carrier.put("com.acme.Foo", "ABI");
        carrier.put("com.acme.Foo", "BODY");
        assertThat(carrier.snapshot()).containsEntry("com.acme.Foo", "ABI");
    }
}
