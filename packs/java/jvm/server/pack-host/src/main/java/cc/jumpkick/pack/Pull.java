// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.engine.plugin.WorkerCommands;
import java.util.concurrent.ConcurrentLinkedDeque;
import org.jspecify.annotations.Nullable;

/**
 * One pull test JVM's side of a split suite's queue ({@code TestRunner --pull}): the class it
 * holds, and whether it was told DONE.
 */
final class Pull {
    final int id;
    final ConcurrentLinkedDeque<String> queue;
    final WorkerCommands commands;
    /** The classes this JVM runs before it is told DONE; 0 for no limit. */
    final int budget;

    private volatile int served;
    volatile @Nullable String held;
    volatile boolean done;
    /** The JVM's hang watch, once it started. */
    volatile @Nullable TestWatch watch;
    /** How the JVM's end reads as far as memory goes, from its lines. */
    final TestJvmEnd end = new TestJvmEnd();

    Pull(int id, ConcurrentLinkedDeque<String> queue, WorkerCommands commands, int budget) {
        this.id = id;
        this.queue = queue;
        this.commands = commands;
        this.budget = budget;
    }

    /** The classes the JVM was handed: none, when it ended before it asked for one. */
    int served() {
        return served;
    }

    /** {@code ready}: the next class, or DONE once the queue is empty or this JVM ran its budget. */
    void ready() {
        String next = budget > 0 && served >= budget ? null : queue.pollFirst();
        if (next != null) served++;
        held = next == null ? "" : next;
        if (next != null) {
            commands.send("RUN " + next);
        } else {
            done = true;
            // Not closed with it: a close while the JVM's last nudge is unread could take DONE along.
            commands.send("DONE");
        }
    }
}
