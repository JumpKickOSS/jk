// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.java.compiler.ZincJavaCompiler;
import cc.jumpkick.run.JkThreads;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/**
 * What the idle compiler gives back a while after its trim: its idle annotation processors'
 * loaders ({@link ZincJavaCompiler#releaseIdleProcessors}; a processor's static state can hold its
 * last compile's trees) and the state of the workspaces served least recently ({@link
 * HostSettle#onSettle}), then a collection. An edit within the window compiles on the warm loaders.
 */
final class CompilerSettle {

    /** How long the compiler stays idle after its trim before it settles, by default. */
    static final long AFTER_MS = 25_000;

    /** Overrides {@link #AFTER_MS}, in milliseconds (measurements and tests of the settle). */
    static final String AFTER_ENV = "JK_PACK_HOST_SETTLE_MS";

    private CompilerSettle() {}

    /** {@link #AFTER_ENV} when it is a number of at least 0, else {@link #AFTER_MS}. */
    static long afterMs() {
        String v = ProcessEnv.get(AFTER_ENV);
        if (v != null) {
            try {
                long ms = Long.parseLong(v.trim());
                if (ms >= 0) return ms;
            } catch (NumberFormatException e) {
                // the default
            }
        }
        return AFTER_MS;
    }

    /**
     * {@link #afterMs} from now, if nothing ran on the compiler in between ({@code inflight} is
     * zero and {@code started} has not moved) and nothing runs in this JVM then.
     */
    static void later(AtomicInteger inflight, AtomicLong started) {
        long at = started.get();
        JkThreads.platform().submit(() -> {
            try {
                Thread.sleep(afterMs());
            } catch (InterruptedException e) {
                return;
            }
            // Under the settle's lock, with nothing running in this JVM: no compile, test run or
            // plugin step starts while the loaders close and the heap is collected.
            HostSettle.ifNothingRuns(() -> inflight.get() == 0 && started.get() == at, () -> {
                int closed = ZincJavaCompiler.releaseIdleProcessors();
                int dropped = HostSettle.settleDrops();
                if (closed > 0 || dropped > 0) System.gc();
                Log.debug("pack-host: the idle compiler closed " + closed + " annotation processor loaders");
                if (dropped > 0) Log.info("pack-host: the settle dropped " + dropped + " workspaces' state");
            });
        });
    }
}
