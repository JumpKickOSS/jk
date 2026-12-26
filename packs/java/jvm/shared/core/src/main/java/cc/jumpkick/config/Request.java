// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * The request the work running now serves: bound once where the request starts and carried by
 * {@link SessionContext} onto every pool task and every thread it starts, beside the session.
 * {@link #current()} is {@code null} off a request.
 *
 * <p>A copy made with {@link #withShell} is the same request: {@link RequestScope} keys on
 * {@link #io}.
 *
 * @param id the job's id, positive, or {@code 0} for a request that is no job (a synchronous read)
 * @param io the run's identity; every {@link Session#defaults()} built under it carries it
 * @param shell the environment of the shell that sent the request, or {@code null} for none
 */
public record Request(long id, IoLedger io, @Nullable RequestShell shell) {

    public Request {
        Objects.requireNonNull(io);
        if (id < 0) throw new IllegalArgumentException("a job id is positive, or 0 for no job: " + id);
    }

    /** Work under a request that answers a value and may throw {@code X}. */
    @FunctionalInterface
    public interface Body<T extends @Nullable Object, X extends Throwable> {
        T call() throws X;
    }

    /** Work under a request with no result that may throw {@code X}. */
    @FunctionalInterface
    public interface Action<X extends Throwable> {
        void run() throws X;
    }

    /** A request with {@code id} and {@code io} and nothing else: job {@code id} when it is positive. */
    public static Request of(long id, IoLedger io) {
        return new Request(id, io, null);
    }

    /** A request that is no job, with a ledger of its own. */
    public static Request detached() {
        return of(0, new IoLedger());
    }

    /** The request bound now, or {@code null} off a request. */
    public static @Nullable Request current() {
        return SessionContext.request();
    }

    /** The request bound now, or {@link #detached()} off one: the base a narrower binding copies. */
    public static Request currentOrDetached() {
        Request r = current();
        return r != null ? r : detached();
    }

    /** True for a request serving a job: its derived facts are {@link RequestScope request-scoped}. */
    public boolean isJob() {
        return id > 0;
    }

    public Request withShell(@Nullable RequestShell next) {
        return new Request(id, io, next);
    }

    /** Run {@code body} with this request bound, keeping the session bound now. */
    public <T extends @Nullable Object, X extends Throwable> T call(Body<T, X> body) throws X {
        return SessionContext.bind(this, body);
    }

    /** {@link #call} for a body with no result. */
    public <X extends Throwable> void run(Action<X> body) throws X {
        SessionContext.bind(this, () -> {
            body.run();
            return null;
        });
    }

    /** Names only the id: a shell holds the caller's secrets. */
    @Override
    public String toString() {
        return "Request[" + id + "]";
    }
}
