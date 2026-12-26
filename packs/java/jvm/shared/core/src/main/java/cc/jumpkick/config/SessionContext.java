// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.run.ContextPropagator;
import java.util.concurrent.Callable;
import org.jspecify.annotations.Nullable;

/**
 * Ambient holder for the current {@link Session} and {@link Request}. {@link #current()} prefers a
 * per-thread {@link ScopedValue} binding ({@link #where}/{@link #runWhere}) so concurrent in-JVM
 * builds each see their own session; otherwise a process-wide static.
 *
 * <p>One {@link ScopedValue} carries both the session and the request, registered with {@link
 * ContextPropagator} so that binding follows work onto {@link cc.jumpkick.run.JkThreads} workers and
 * onto the threads {@link #startPlatform} starts. A bare thread sees
 * neither: it reads the static session and no request.
 *
 * <p>{@link #install}/{@link #installConfig} and {@link #reset} write the static fallback. A
 * {@code where} binding is immutable for the life of its
 * scope — nest {@code where} to change it. Engine code should take an explicit {@code Session}
 * parameter rather than ambient lookup.
 */
public final class SessionContext {

    /**
     * The session and request bound on this thread. A {@code null} session is a request bound without
     * pinning one: {@link #current()} then falls through to the static session.
     */
    private record Bound(
            @Nullable Session session, @Nullable Request request) {}

    private static final ScopedValue<Bound> SCOPED = ScopedValue.newInstance();

    /** Process-wide fallback for code outside any binding. */
    private static volatile Session current = Session.defaults();

    static {
        // Carried pinned: a worker reads the submitter's session even when it came from
        // the static, and a submitter off a request hands the worker no request.
        ContextPropagator.carry(SCOPED, SessionContext::capture);
    }

    /** The calling thread's session, pinned, and its request: what a hop to another thread carries. */
    private static Bound capture() {
        return new Bound(current(), request());
    }

    private SessionContext() {}

    /** Install {@code session} onto the process-static fallback. */
    public static void install(Session session) {
        current = (session == null) ? Session.defaults() : session;
    }

    /** Convenience: install the config slice onto the current session (keeps the other fields). */
    public static void installConfig(JkConfig config) {
        install(current().withConfig(config == null ? JkConfig.empty() : config));
    }

    /**
     * The current session (never null; {@link Session#defaults()} before install). Prefers the
     * {@link ScopedValue} binding of the calling thread when one is bound, else the
     * process static.
     */
    public static Session current() {
        if (SCOPED.isBound()) {
            Session s = SCOPED.get().session();
            if (s != null) return s;
        }
        return current;
    }

    /** The request bound on this thread, or {@code null}; read through {@link Request#current()}. */
    static @Nullable Request request() {
        return SCOPED.isBound() ? SCOPED.get().request() : null;
    }

    /** Run {@code body} with {@code request} bound, keeping the session bound now; see {@link Request#call}. */
    static <T extends @Nullable Object, X extends Throwable> T bind(Request request, Request.Body<T, X> body) throws X {
        Session pinned = SCOPED.isBound() ? SCOPED.get().session() : null;
        return ScopedValue.where(SCOPED, new Bound(pinned, request)).call(body::call);
    }

    /**
     * Run {@code body} with {@code s} bound as the current session for the dynamic extent of the call
     * (and any threads it structurally forks). {@link #current()} returns {@code s} within that scope;
     * the request bound now stays bound.
     */
    public static <T> T where(Session s, Callable<T> body) throws Exception {
        // Java 25's finalized Carrier.call takes a ScopedValue.CallableOp; adapt the Callable via a
        // method reference (Callable.call and CallableOp.call share the R call() throws X shape).
        return ScopedValue.where(SCOPED, new Bound(s, request())).<T, Exception>call(body::call);
    }

    /** Void-returning variant of {@link #where(Session, java.util.concurrent.Callable)}. */
    public static void runWhere(Session s, Runnable body) {
        ScopedValue.where(SCOPED, new Bound(s, request())).run(body);
    }

    /**
     * Start a daemon platform thread that runs {@code body} under the calling thread's session,
     * request and every other {@link ContextPropagator carried} value. A bare {@code Thread} start
     * carries no {@link ScopedValue} binding, so code on it reads the process default and no request
     * — a worker JVM forked from such a thread is sized and flagged without the request's tuning,
     * runs without its cancel token, and is not the request's to kill on cancel. Never a virtual
     * thread: {@link cc.jumpkick.run.JkThreads} says why.
     */
    public static Thread startPlatform(String name, Runnable body) {
        return Thread.ofPlatform().daemon().name(name).start(ContextPropagator.wrapRunnable(body));
    }

    /**
     * The process-static fallback itself, ignoring any {@link ScopedValue} binding on the calling
     * thread. Test support: {@link #current()} prefers the binding, so snapshotting it and writing
     * it back with {@link #install} publishes one thread's session to every other. Snapshot this
     * when the static's own prior value is what has to be restored.
     */
    public static Session installed() {
        return current;
    }

    /** Reset the process-static fallback to defaults. Primarily for tests that share a JVM. */
    public static void reset() {
        current = Session.defaults();
    }
}
