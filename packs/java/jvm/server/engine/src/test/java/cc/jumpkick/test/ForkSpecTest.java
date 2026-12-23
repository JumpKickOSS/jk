// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * The launcher starts every JVM from its fork spec: the spec's flags around the module's own JVM
 * arguments and its selection arguments, each of which the spec's stamp token spells.
 */
class ForkSpecTest {

    private static final ForkSpec SPEC = new ForkSpec(
            true,
            false,
            0,
            List.of(),
            List.of("fast"),
            List.of("slow"),
            List.of("com.acme.FooTest#adds"),
            List.of("*PerfTest"),
            true);

    @Test
    void the_token_spells_what_the_launch_adds() {
        String token = SPEC.token();

        for (String flag : SPEC.leading()) assertThat(token).contains(flag);
        for (String flag : SPEC.trailing()) assertThat(token).contains(flag);
        for (String arg : SPEC.tagArgs(List.of())) assertThat(token).contains(arg);
        SPEC.env().forEach((name, value) -> assertThat(token).contains("env:" + name + "=" + value));
        assertThat(token).contains("include=" + SPEC.classFilter());
        assertThat(token)
                .as("settled classes are the ledger's, under the same stamp")
                .doesNotContain("DoneTest");
    }

    @Test
    void the_settings_it_carries_each_move_the_token() {
        String base = ForkSpec.DEFAULT.token();
        List<ForkSpec> moved = List.of(
                new ForkSpec(false, false, 0, List.of(), List.of(), List.of(), List.of(), List.of(), false),
                new ForkSpec(true, true, 0, List.of(), List.of(), List.of(), List.of(), List.of(), false),
                new ForkSpec(true, false, 5, List.of(), List.of(), List.of(), List.of(), List.of(), false),
                new ForkSpec(true, false, 0, List.of("db"), List.of(), List.of(), List.of(), List.of(), false),
                new ForkSpec(true, false, 0, List.of(), List.of(), List.of(), List.of(), List.of("X"), false),
                new ForkSpec(true, false, 0, List.of(), List.of(), List.of(), List.of(), List.of(), true));
        for (ForkSpec spec : moved) assertThat(spec.token()).as(spec.toString()).isNotEqualTo(base);
    }
}
