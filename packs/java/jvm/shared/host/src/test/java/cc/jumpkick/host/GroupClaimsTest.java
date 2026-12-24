// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.GroupClaims.Claim;
import java.util.List;
import org.junit.jupiter.api.Test;

class GroupClaimsTest {

    @Test
    void exact_and_star_patterns() {
        assertThat(GroupClaims.matches("com.acme", "com.acme")).isTrue();
        assertThat(GroupClaims.matches("com.acme", "com.acme.util")).isFalse();
        // x.* claims subgroups only — the bare group needs its own entry.
        assertThat(GroupClaims.matches("com.acme.*", "com.acme")).isFalse();
        assertThat(GroupClaims.matches("com.acme.*", "com.acme.util")).isTrue();
        assertThat(GroupClaims.matches("com.acme.*", "com.other")).isFalse();
        assertThat(GroupClaims.matches("*", "anything")).isTrue();
    }

    @Test
    void only_the_repositories_that_claim_a_group_are_its_claimants() {
        List<List<Claim>> claims = List.of(
                List.of(), // central
                Claim.of(List.of("com.acme", "com.acme.*"), 0), // internal
                Claim.of(List.of("org.example"), 0)); // other
        assertThat(GroupClaims.claimants(claims, "com.acme.core")).containsExactly(1);
        assertThat(GroupClaims.claimants(claims, "org.example")).containsExactly(2);
        assertThat(GroupClaims.claimants(claims, "junit")).isEmpty();
    }

    @Test
    void a_stronger_claim_leaves_the_weaker_ones_out() {
        List<List<Claim>> claims = List.of(
                List.of(new Claim("com.acme", 2)),
                List.of(new Claim("com.acme.*", 0), new Claim("com.acme", 2)),
                List.of(new Claim("*", 0)),
                List.of(new Claim("com.acme.core", GroupClaims.BUILT_IN)));
        assertThat(GroupClaims.claimants(claims, "com.acme.core")).containsExactly(1, 2);
        assertThat(GroupClaims.claimants(claims, "com.acme")).containsExactly(2);
        assertThat(GroupClaims.claimants(claims.subList(0, 2), "com.acme")).containsExactly(0, 1);
    }

    @Test
    void a_claim_reads_back_as_it_is_written() {
        Claim c = new Claim("com.acme.*", 2);
        assertThat(Claim.parse(c.text())).isEqualTo(c);
        assertThatThrownBy(() -> Claim.parse("com.acme")).isInstanceOf(IllegalArgumentException.class);
    }
}
