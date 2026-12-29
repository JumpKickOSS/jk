// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.http;

import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.time.Clock;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CancellationException;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import org.jspecify.annotations.Nullable;

/**
 * The requests {@link Http} is waiting on right now, process-wide, so a stall watch that fires
 * while a thread is parked inside a read can say which URL never answered, and stop the wait. An
 * entry lives from the first attempt to the response or the failure; it belongs to the thread that
 * sent it, which waits for each attempt's answer through {@link #await}, so {@link #abort} of that
 * thread can end the wait.
 */
public final class InFlightRequests {

    private static final class Entry {
        final URI uri;
        final long startNanos;
        final Thread thread;

        /** The answer the thread is waiting on now; null between attempts. */
        volatile @Nullable CompletableFuture<?> awaited;

        /** Set by {@link #abort}: no answer to this request is waited for any more. */
        volatile boolean abandoned;

        Entry(URI uri, long startNanos, Thread thread) {
            this.uri = uri;
            this.startNanos = startNanos;
            this.thread = thread;
        }
    }

    private static final AtomicLong IDS = new AtomicLong();
    private static final Map<Long, Entry> IN_FLIGHT = new ConcurrentHashMap<>();

    private InFlightRequests() {}

    /** Register a request about to go out on this thread; the returned id ends it with {@link #end}. */
    static long begin(URI uri) {
        long id = IDS.incrementAndGet();
        IN_FLIGHT.put(id, new Entry(uri, Clock.SYSTEM.nanos(), Thread.currentThread()));
        return id;
    }

    static void end(long id) {
        IN_FLIGHT.remove(id);
    }

    /**
     * The answer {@code sent} will give, waited for on this thread as {@link HttpClient#send} waits:
     * an interrupt cancels the request. Once {@link #abort} of this thread gave up on its request,
     * the wait ends with {@link Aborted}, whatever the server does and however the wake-up came
     * (the cancellation, or an interrupt sent after it); the headers are what is waited for, so a
     * body still streaming afterwards is the reader's.
     */
    static <T> T await(CompletableFuture<T> sent) throws IOException, InterruptedException {
        Thread me = Thread.currentThread();
        List<Entry> mine = new ArrayList<>();
        for (Entry e : IN_FLIGHT.values()) {
            if (e.thread == me) {
                e.awaited = sent;
                mine.add(e);
            }
        }
        try {
            if (abandoned(mine)) {
                sent.cancel(true);
                throw new Aborted();
            }
            return sent.get();
        } catch (InterruptedException e) {
            sent.cancel(true);
            if (abandoned(mine)) {
                Thread.currentThread().interrupt();
                throw new Aborted();
            }
            throw e;
        } catch (CancellationException e) {
            throw new Aborted();
        } catch (ExecutionException e) {
            if (abandoned(mine)) throw new Aborted();
            Throwable cause = e.getCause();
            if (cause instanceof IOException io) throw io;
            if (cause instanceof InterruptedException interrupted) throw interrupted;
            if (cause instanceof RuntimeException runtime) throw runtime;
            if (cause instanceof Error error) throw error;
            throw new IOException(cause);
        } finally {
            for (Entry e : mine) e.awaited = null;
        }
    }

    private static boolean abandoned(List<Entry> entries) {
        for (Entry e : entries) if (e.abandoned) return true;
        return false;
    }

    /**
     * Give up on every request {@code thread} has in flight, as a stall watch does once the thread's
     * work stopped advancing: the answer it is waiting on is cancelled, and that wait, or the next
     * attempt's, ends with {@link Aborted} instead of lasting until the server answers or the
     * request's timeout. How many requests it gave up on.
     */
    public static int abort(Thread thread) {
        int abandoned = 0;
        for (Entry e : IN_FLIGHT.values()) {
            if (e.thread != thread) continue;
            e.abandoned = true;
            abandoned++;
            CompletableFuture<?> awaited = e.awaited;
            if (awaited != null) awaited.cancel(true);
        }
        return abandoned;
    }

    /** A request {@link #abort} gave up on: it is not asked again. */
    public static final class Aborted extends IOException {
        Aborted() {
            super("the request was abandoned: the work waiting on it stopped advancing");
        }
    }

    /**
     * {@code waiting on <url> (<n> s)} for every request in flight, oldest first, joined by
     * {@code ", "}; empty when nothing is. Credentials in a URL are elided as in every message.
     */
    public static String waitingOn() {
        List<Entry> entries = new ArrayList<>(IN_FLIGHT.values());
        if (entries.isEmpty()) return "";
        entries.sort((a, b) -> Long.compare(a.startNanos, b.startNanos));
        long now = Clock.SYSTEM.nanos();
        StringBuilder out = new StringBuilder();
        for (Entry entry : entries) {
            if (!out.isEmpty()) out.append(", ");
            out.append("waiting on ")
                    .append(SafeUri.forMessage(entry.uri))
                    .append(" (")
                    .append(TimeUnit.NANOSECONDS.toSeconds(now - entry.startNanos))
                    .append(" s)");
        }
        return out.toString();
    }
}
