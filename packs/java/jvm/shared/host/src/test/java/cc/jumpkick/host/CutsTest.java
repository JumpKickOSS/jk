// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

class CutsTest {

    @Test
    void aTextWithinTheBoundIsLeft() {
        assertThat(Cuts.head("abc", 3)).isEqualTo("abc");
        assertThat(Cuts.tail("abc", 3)).isEqualTo("abc");
    }

    @Test
    void aCutIsMarked() {
        assertThat(Cuts.head("ab cdef", 5)).isEqualTo("ab cd" + Cuts.MARK);
        assertThat(Cuts.tail("ab cdef", 2)).isEqualTo(Cuts.MARK + "ef");
    }

    @Test
    void neitherAnEscapeNorASurrogatePairIsCutThrough() {
        assertThat(Cuts.head("ab \\u0026 cd", 6)).isEqualTo("ab " + Cuts.MARK);
        assertThat(Cuts.tail("ab \\u0026 cd", 6)).isEqualTo(Cuts.MARK + "\\u0026 cd");
        assertThat(Cuts.head("ab 😀 cd", 4)).isEqualTo("ab " + Cuts.MARK);
    }
}
