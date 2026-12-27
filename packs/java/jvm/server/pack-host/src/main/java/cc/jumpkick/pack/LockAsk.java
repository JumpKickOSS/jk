// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.time.Clock;
import java.time.Instant;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.Consumer;

/**
 * What one resolve asks of each member's solve.
 *
 * @param mode {@code frozen}, {@code lock} or {@code update} ({@link Resolutions})
 * @param update the packages an update names, none for every one
 * @param builds whether a plan follows: a lock a build on this machine cannot use is then refused
 * @param force whether no version list from before {@code begun} is believed ({@code -F})
 * @param begun when the resolve began, for what was found missing before it ({@code
 *     LockOrchestrator#withAskedSince})
 */
record LockAsk(String mode, boolean offline, List<String> update, boolean builds, boolean force, Instant begun) {

    /** Of a question about the project, which plans nothing. */
    static LockAsk question(String mode, boolean offline, List<String> update) {
        return new LockAsk(mode, offline, update, false, false, Clock.SYSTEM.instant());
    }

    boolean frozen() {
        return "frozen".equals(mode);
    }

    boolean updates() {
        return "update".equals(mode);
    }

    /** This, of a member whose mode is {@code own}: one an update leaves as it is asks as a lock does. */
    LockAsk in(String own) {
        return own.equals(mode) ? this : new LockAsk(own, offline, update, builds, force, begun);
    }

    /**
     * Those of {@code held}, the members a lock section has rows of, that left {@code workspace} (every
     * member jkd lists, none when it did not say). A project built from source is listed only when a
     * member of {@code asked} includes it, so its members left only where the whole workspace was asked.
     */
    static Set<String> gone(Set<String> held, List<String> asked, List<String> workspace) {
        Set<String> gone = new TreeSet<>();
        if (workspace.isEmpty()) return gone;
        boolean whole = asked.containsAll(workspace);
        for (String id : held) {
            if (!workspace.contains(id) && !asked.contains(id) && (whole || !id.startsWith("@"))) gone.add(id);
        }
        return gone;
    }

    LockAsk whileOffline() {
        return new LockAsk(mode, true, update, builds, force, begun);
    }

    /**
     * Where a solve says what goes with its answer: a warning, why no build may follow though the lock
     * is right, and a tool another platform's rows go without.
     */
    record Said(Consumer<String> warn, Consumer<String> refuse, Consumer<String> leftOut) {}
}
