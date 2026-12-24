// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/** A method signature matches method descriptors only; an empty argument list means none. */
class SignatureMatchTest {

    @Test
    void an_empty_argument_list_matches_the_no_argument_method_and_nothing_else() {
        Signature cpu = Signature.parse("cc.jumpkick.run.JkThreads#cpu()");
        assertThat(cpu.methodMatches("cpu", "()Ljava/util/concurrent/ExecutorService;"))
                .isTrue();
        assertThat(cpu.methodMatches("cpu", "(I)Ljava/util/concurrent/ExecutorService;"))
                .isFalse();
        // A field of the same name has a field descriptor: no match, and no exception reading it.
        assertThat(cpu.methodMatches("cpu", "Ljava/util/concurrent/ExecutorService;"))
                .isFalse();
    }

    @Test
    void any_arguments_still_match_every_overload() {
        Signature any = Signature.parse("cc.jumpkick.run.JkThreads#cpu(**)");
        assertThat(any.methodMatches("cpu", "()Ljava/util/concurrent/ExecutorService;"))
                .isTrue();
        assertThat(any.methodMatches("cpu", "(I)V")).isTrue();
    }
}
