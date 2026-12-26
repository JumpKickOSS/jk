// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.form;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/** One field per line, as an agent or a {@code --help} reader types the answer. */
class FieldLineTest {

    @Test
    void the_param_spelling_names_the_flag_that_answers_the_field() {
        Field choice = Field.of("database", "Database", FieldKind.CHOICE)
                .option("none")
                .option("mysql")
                .build();
        assertThat(FieldLine.param(choice)).isEqualTo("-p database=none|mysql");
        Field multi = Field.of("libs", "Libraries", FieldKind.MULTI)
                .option("a")
                .option("b")
                .build();
        assertThat(FieldLine.param(multi)).isEqualTo("-p libs=a,b");
        assertThat(FieldLine.param(Field.of("motto", "Motto", FieldKind.TEXT).build()))
                .isEqualTo("-p motto=…");
    }
}
