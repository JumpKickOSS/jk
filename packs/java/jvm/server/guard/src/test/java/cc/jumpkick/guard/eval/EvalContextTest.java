// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.schema.Lane;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.function.Supplier;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The module lanes run beside each other: what one computes for itself holds up no other. */
class EvalContextTest {

    @TempDir
    Path root;

    private EvalContext lane(String module, Supplier<FactsIndex> facts) {
        Path dir = root.resolve(module);
        return new EvalContext(Lane.MODULE, root, module, dir, List.of(dir), facts, () -> null, List::of);
    }

    @Test
    void one_modules_slow_facts_hold_up_no_other_modules_hierarchy() throws Exception {
        CountDownLatch loading = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        EvalContext slow = lane("slow", () -> {
            loading.countDown();
            try {
                assertThat(release.await(60, TimeUnit.SECONDS)).isTrue();
            } catch (InterruptedException e) {
                throw new IllegalStateException(e);
            }
            return FactsIndex.EMPTY;
        });
        EvalContext quick = lane("quick", () -> FactsIndex.EMPTY);
        Thread behind = Thread.ofPlatform().start(slow::hierarchy);
        try {
            assertThat(loading.await(60, TimeUnit.SECONDS)).isTrue();
            assertThat(CompletableFuture.supplyAsync(quick::hierarchy).get(20, TimeUnit.SECONDS))
                    .isSameAs(quick.hierarchy());
        } finally {
            release.countDown();
            behind.join();
            quick.closeHierarchy();
            slow.closeHierarchy();
        }
    }

    @Test
    void a_memoised_value_may_be_derived_from_another() {
        EvalContext ctx = lane("m", () -> FactsIndex.EMPTY);
        for (int i = 0; i < 64; i++) {
            int n = i;
            assertThat(ctx.<Integer>memo("outer" + n, c -> c.<Integer>memo("inner" + n, d -> n) + 1))
                    .isEqualTo(n + 1);
        }
        ctx.closeHierarchy();
    }
}
