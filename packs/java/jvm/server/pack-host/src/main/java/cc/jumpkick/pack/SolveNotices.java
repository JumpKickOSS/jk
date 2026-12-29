// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Log;
import java.util.List;
import java.util.concurrent.Callable;
import java.util.function.Consumer;

/**
 * What a resolve's library code notes of its own answer: a repository it went on without, metadata it
 * could not read, a URL whose login it did not send. The lock is written from that answer, so the person hears of it with the lock, once
 * a resolve; any other notice stays in this host's log.
 */
final class SolveNotices {

    private static final List<String> OF_THE_ANSWER = List.of(
            "repo-unreachable:",
            "repo-passed-over:",
            "repo-snapshot-unread:",
            "repo-credential-",
            "repo-url-userinfo:",
            "gradle-metadata-");

    private static final String PREFIX = "jk: warning: ";

    private SolveNotices() {}

    /** {@code resolve}, each notice of its answer told to {@code warn}, from whichever thread meets it. */
    static <T> T to(Consumer<String> warn, Callable<T> resolve) throws Exception {
        IoLedger run = new IoLedger();
        RunNotices.openSink(run, (code, message) -> {
            if (OF_THE_ANSWER.stream().noneMatch(code::startsWith)) Log.warn(message);
            else warn.accept(message.startsWith(PREFIX) ? message.substring(PREFIX.length()) : message);
        });
        return SessionContext.where(SessionContext.current().withIo(run), resolve);
    }
}
