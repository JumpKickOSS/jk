// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.GitConfigFiles;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.UserHome;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.UnreadableDirectory;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.run.ContextPropagator;
import cc.jumpkick.run.JkThreads;
import java.io.BufferedReader;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Newline-delimited JSON-RPC 2.0 on a pair of streams, as the pack and worker contracts frame it:
 * one object per line, no batches. Requests run on their own threads, so a {@code $/cancel} or a
 * second request is read while the first works; writes are serialized.
 */
final class Rpc {

    /** JSON-RPC and jk error codes (protocol/README.md, Errors). */
    static final int METHOD_NOT_FOUND = -32601;

    static final int INVALID_PARAMS = -32602;
    static final int CANCELLED = -32800;
    static final int REQUEST_FAILED = -32000;

    /** A request's failure as a JSON-RPC error object. */
    static final class Failure extends RuntimeException {
        final int code;
        final @Nullable Object data;

        Failure(int code, String message) {
            this(code, message, null);
        }

        Failure(int code, String message, @Nullable Object data) {
            super(message);
            this.code = code;
            this.data = data;
        }
    }

    /** Serves one method. Returns the result object (a Map, never null for a request). */
    interface Handler {
        Object handle(Map<String, Object> params, Call call) throws Exception;
    }

    /** The context of one request: its id, notifications back, cancellation. */
    static final class Call {
        final Object id;
        volatile boolean cancelled;

        /**
         * False for a request whose thread a cancel must not interrupt: a compile reads files through
         * channels an interrupt closes, and what javac keeps for every later compile in this JVM
         * would be left broken: its jar cache ("bad class file … ClosedChannelException") and the
         * releases it supports, read once ("release version 25 not supported"). Known before the
         * request can be cancelled, so no cancel comes too early for it.
         */
        private final boolean interruptible;

        /** The thread the request runs on, while it does: a cancel after that interrupts nothing. */
        private @Nullable Thread thread;

        Call(Object id, boolean interruptible) {
            this.id = id;
            this.interruptible = interruptible;
        }

        /** Takes the thread the request runs on; a cancel that came first interrupts it now. */
        synchronized void begin() {
            thread = Thread.currentThread();
            if (cancelled && interruptible) thread.interrupt();
        }

        synchronized void end() {
            thread = null;
        }

        synchronized void cancel() {
            cancelled = true;
            Thread t = thread;
            if (t != null && interruptible) t.interrupt();
        }
    }

    /** A method's handler, and which of its requests a cancel may interrupt. */
    private record Method(Handler handler, Predicate<Map<String, Object>> interruptible) {}

    private final BufferedReader in;
    private final OutputStream out;
    private final PrintStream log;
    private final Map<String, Method> methods = new ConcurrentHashMap<>();
    private final Map<String, Call> inflight = new ConcurrentHashMap<>();
    private final ExecutorService pool = JkThreads.platform();
    private volatile boolean stopping;

    /** The planning requests running, by token, watched for silence ({@link SilentCall}). */
    private final Map<String, SilentCall> watched = new ConcurrentHashMap<>();

    private final Duration silentAfter;

    Rpc(InputStream in, OutputStream out, PrintStream log) {
        this(in, out, log, SilentCall.AFTER);
    }

    /** As above, its threads said when a planning request is silent for {@code silentAfter}. */
    Rpc(InputStream in, OutputStream out, PrintStream log, Duration silentAfter) {
        this.silentAfter = silentAfter;
        this.in = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8), 1 << 16);
        this.out = out;
        this.log = log;
    }

    /**
     * The homes jkd gave this process: {@code JK_HOME}, and as {@code user.home} the user's,
     * {@code HOME} ({@code USERPROFILE} on Windows). The JVM reads the password database on Unix
     * and the account's profile on Windows instead, so a jkd run with a private home, as every test
     * is, would still have its host read the account's {@code ~/.m2/settings.xml} and git config.
     * jkd always names both; without one this process ends rather than write the account's.
     * The account's home is kept in {@link GitConfigFiles#ACCOUNT_HOME_PROPERTY}, so what walks up
     * from a project can pass it by. Called first in each main; the plugin forks and KSP take the
     * result on their command line.
     */
    static void homeFromEnvironment() {
        boolean windows = Os.isWindows();
        String home = UserHome.of(ProcessEnv::get, windows);
        if (home == null || absolute(ProcessEnv.get("JK_HOME")) == null) {
            // The process's own stderr, which jkd keeps: no main has made its streams yet.
            new PrintStream(new FileOutputStream(FileDescriptor.err), true, StandardCharsets.UTF_8)
                    .println("jk-java: started without its home directories: JK_HOME and " + UserHome.variable(windows)
                            + " must both name an absolute path");
            System.exit(Exit.CONFIG);
            return;
        }
        String account = System.getProperty("user.home");
        if (account != null && !account.isBlank() && System.getProperty(GitConfigFiles.ACCOUNT_HOME_PROPERTY) == null) {
            System.setProperty(GitConfigFiles.ACCOUNT_HOME_PROPERTY, account);
        }
        System.setProperty("user.home", home);
    }

    private static @Nullable String absolute(@Nullable String path) {
        return path != null && !path.isBlank() && Path.of(path).isAbsolute() ? path : null;
    }

    void on(String method, Handler h) {
        on(method, h, params -> true);
    }

    /** Serves {@code method} with {@code h}; a cancel interrupts only the requests {@code interruptible} takes. */
    void on(String method, Handler h, Predicate<Map<String, Object>> interruptible) {
        methods.put(method, new Method(h, interruptible));
    }

    /** The notifications served, each on the reading thread, in the order they came among the requests. */
    private final Map<String, Consumer<Map<String, Object>>> notifications = new ConcurrentHashMap<>();

    /** Serves the notification {@code method} with {@code h}, which must not block: the reading thread runs it. */
    void onNotification(String method, Consumer<Map<String, Object>> h) {
        notifications.put(method, h);
    }

    /** After the current response is written, stop reading and return from {@link #serve}. */
    void stopAfterReply() {
        stopping = true;
    }

    /** Reads requests until end of input (or a shutdown), then waits for running calls. */
    void serve() throws IOException {
        String line;
        while (!stopping && (line = in.readLine()) != null) {
            if (line.isBlank()) continue;
            Object msg;
            try {
                msg = MiniJson.parse(line);
            } catch (RuntimeException e) {
                writeError(null, -32700, "parse error: " + e.getMessage(), null);
                continue;
            }
            if (!(msg instanceof Map<?, ?> m)) {
                writeError(null, -32600, "not an object", null);
                continue;
            }
            Object method = m.get("method");
            Object id = m.get("id");
            if (!(method instanceof String name)) {
                answered(id, m); // a response to a request of this side's (call)
                continue;
            }
            Map<String, Object> params = asMap(m.get("params"));
            if (id == null) {
                notification(name, params);
                continue;
            }
            Method served = methods.get(name);
            if (served == null) {
                writeError(id, METHOD_NOT_FOUND, "method not found: " + name, null);
                continue;
            }
            Handler h = served.handler();
            Call call = new Call(id, served.interruptible().test(params));
            inflight.put(String.valueOf(id), call);
            boolean inline = name.endsWith("/shutdown") || name.endsWith("/describe") || name.equals("worker/hello");
            if (inline) {
                run(name, h, params, call);
            } else {
                Future<?> unused = pool.submit(() -> run(name, h, params, call));
            }
        }
        // The peer is gone: this side's requests get no answer.
        for (var answer : pending.values()) answer.completeExceptionally(new IOException("the connection closed"));
        // Let the calls still running answer before the caller exits.
        long deadline = Clock.SYSTEM.nanos() + 30_000_000_000L;
        while (!inflight.isEmpty() && Clock.SYSTEM.nanos() < deadline) {
            try {
                Thread.sleep(10);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return;
            }
        }
    }

    /** {@code JK_PACK_TIMINGS=1}: each method's wall time on stderr (jkd's log). */
    static final boolean TIMINGS =
            EnvValues.parseBool(ProcessEnv.get("JK_PACK_TIMINGS")).orElse(false);

    /**
     * The request a thread works for: its {@code token} (a host request's, pack/event's and
     * fetch/get's) or its {@code exec} (a worker execution's). Carried onto pool threads, so a
     * fetch/get the request's solve sends names it and jkd applies that request's offline setting.
     */
    private static final ScopedValue<String> REQUEST = ScopedValue.newInstance();

    /**
     * The root of the workspace the request a thread works for is about (its params' {@code
     * root}), carried as {@link #REQUEST} is: one host serves many workspaces, so a fetch/get the
     * request's solve sends names it and jkd answers it with that workspace's logins.
     */
    private static final ScopedValue<String> ROOT = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(REQUEST);
        ContextPropagator.carry(ROOT);
    }

    /** The token or execution id of the request this thread works for, or null. */
    static @Nullable String requestToken() {
        return ContextPropagator.get(REQUEST);
    }

    /** The workspace root of the request this thread works for, or null when it names none. */
    static @Nullable String requestRoot() {
        return ContextPropagator.get(ROOT);
    }

    /**
     * Whether {@code params} ask for no network: their {@code offline} field or their build
     * request's (the job's setting, which jkd passes on every planning request and execution).
     * This process's {@link Resolutions#OFFLINE_ENV} is not a request's: it makes resolution read
     * the store alone (Resolutions) and keeps every other request on this machine (JkdFetch,
     * JkdHttp refuse what leaves it); see
     * {@link Resolutions#OFFLINE_ENV}.
     */
    static boolean offline(Map<String, Object> params) {
        return J.bool(params, "offline") || J.bool(J.map(params, "request"), "offline");
    }

    /**
     * Whether {@code params} plan a release build: their build request's {@code release}, the
     * verdict jkd decides from the verb and the tree. Otherwise every build is a snapshot of the
     * next release, each member's outputs named for its declared version plus {@code -SNAPSHOT}
     * ({@link cc.jumpkick.config.SnapshotQualifier}).
     */
    static boolean release(Map<String, Object> params) {
        return J.bool(J.map(params, "request"), "release");
    }

    /**
     * {@code body} as the request {@code params} asks for it: under a session that is offline when
     * the request is ({@link #offline}), so jk's own offline gates hold for it alone (the HTTP
     * client refuses, a version list is what the store holds) and the next request is online
     * again; that ships the declared version when the request is a release ({@link #release}), so
     * every name jk's code gives an output follows it for this request alone; and with its token
     * and workspace root bound ({@link #requestToken}, {@link #requestRoot}).
     */
    static <T> T scoped(Map<String, Object> params, Callable<T> body) throws Exception {
        String token = J.str(params, "token");
        if (token == null) token = J.str(params, "exec");
        Callable<T> inner = body;
        boolean offline = offline(params);
        boolean release = release(params);
        if (offline || release) {
            Session s = SessionContext.current();
            if (offline) s = s.withConfig(s.config().withOffline(true));
            if (release) s = s.withRelease(true);
            Session bound = s;
            inner = () -> SessionContext.where(bound, body);
        }
        String root = J.str(params, "root");
        if (root != null) {
            Callable<T> rooted = inner;
            inner = () -> ScopedValue.where(ROOT, root).<T, Exception>call(rooted::call);
        }
        if (token == null) return inner.call();
        Callable<T> bound = inner;
        return ScopedValue.where(REQUEST, token).<T, Exception>call(bound::call);
    }

    /** A failure's words: some hold a URL as a person, a build or a library gave it. */
    private static @Nullable String said(@Nullable String message) {
        return message == null ? null : SafeUri.inText(message);
    }

    private void run(String name, Handler h, Map<String, Object> params, Call call) {
        call.begin();
        long t0 = Clock.SYSTEM.nanos();
        String token = J.str(params, "token");
        SilentCall silent = token != null && SilentCall.watches(name) ? SilentCall.of(name, silentAfter, log) : null;
        if (silent != null) watched.put(token, silent);
        try {
            writeResult(call.id, scoped(params, () -> Notices.answering(name, () -> h.handle(params, call))));
            long ms = (Clock.SYSTEM.nanos() - t0) / 1_000_000;
            if (TIMINGS) log.println("pack-host: " + name + " took " + ms + " ms");
        } catch (Failure f) {
            writeError(call.id, f.code, said(f.getMessage()), f.data);
        } catch (UnreadableDirectory e) {
            writeError(call.id, REQUEST_FAILED, said(e.getMessage()), null);
        } catch (Throwable t) {
            if (call.cancelled) {
                writeError(call.id, CANCELLED, "cancelled", null);
            } else {
                t.printStackTrace(log);
                // A file that could not be read or written says so itself; anything else is a defect,
                // which its type and the call name.
                writeError(
                        call.id,
                        REQUEST_FAILED,
                        said(t instanceof IOException ? Errors.text(t) : name + ": " + t),
                        null);
            }
        } finally {
            if (silent != null) {
                watched.remove(token);
                silent.close();
            }
            call.end();
            inflight.remove(String.valueOf(call.id));
        }
    }

    private void notification(String name, Map<String, Object> params) {
        if (name.equals("$/cancel")) {
            Call c = inflight.get(String.valueOf(params.get("id")));
            if (c != null) c.cancel();
            return;
        }
        Consumer<Map<String, Object>> served = notifications.get(name);
        if (served == null) return;
        try {
            served.accept(params);
        } catch (RuntimeException e) {
            log.println("pack-host: " + name + ": " + e); // it has no answer to say it in
        }
        // Unknown notifications are ignored, as the contract asks of readers.
    }

    /** This side's requests waiting on their answers, by id. */
    private final Map<String, CompletableFuture<Map<?, ?>>> pending = new ConcurrentHashMap<>();

    private final AtomicLong nextId = new AtomicLong();

    /**
     * Sends a request to the peer and waits for its answer (the pack contract's pack → jkd
     * methods, such as fetch/get). The reading loop delivers the response, so this must not be
     * called from it; handlers run on their own threads.
     *
     * @throws Failure the peer's error, by its code, message and data
     */
    Map<String, Object> call(String method, Map<String, Object> params) throws InterruptedException {
        long id = nextId.incrementAndGet();
        var answer = new CompletableFuture<Map<?, ?>>();
        pending.put(String.valueOf(id), answer);
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("jsonrpc", "2.0");
        m.put("id", id);
        m.put("method", method);
        m.put("params", params);
        SilentCall asker = watching(params);
        if (asker != null) asker.asks();
        write(m);
        Map<?, ?> r;
        try {
            r = answer.get();
        } catch (InterruptedException interrupted) {
            // The peer is told, so the work stops there too: a fetch/get whose leg lost to an earlier
            // repository's answer is not left holding one of jkd's requests to that host.
            notify("$/cancel", J.obj("id", id));
            throw interrupted;
        } catch (ExecutionException e) {
            throw new Failure(REQUEST_FAILED, method + ": " + e.getCause());
        } finally {
            pending.remove(String.valueOf(id));
            if (asker != null) asker.answered();
        }
        if (r.get("error") instanceof Map<?, ?> err) {
            Object code = err.get("code");
            throw new Failure(
                    code instanceof Number n ? n.intValue() : REQUEST_FAILED,
                    String.valueOf(err.get("message")),
                    err.get("data"));
        }
        return asMap(r.get("result"));
    }

    private void answered(@Nullable Object id, Map<?, ?> response) {
        if (id == null) return;
        String key = id instanceof Number n ? String.valueOf(n.longValue()) : String.valueOf(id);
        var answer = pending.get(key);
        if (answer != null) answer.complete(response);
    }

    /** Sends a notification to the peer. */
    void notify(String method, Map<String, Object> params) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("jsonrpc", "2.0");
        m.put("method", method);
        m.put("params", params);
        write(m);
        SilentCall sender = watching(params);
        if (sender != null) sender.heard();
    }

    /** The watched request {@code params} name by its token, if one runs. */
    private @Nullable SilentCall watching(Map<String, Object> params) {
        String token = J.str(params, "token");
        return token == null ? null : watched.get(token);
    }

    private void writeResult(Object id, Object result) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("jsonrpc", "2.0");
        m.put("id", id);
        m.put("result", result);
        write(m);
    }

    private void writeError(@Nullable Object id, int code, String message, @Nullable Object data) {
        Map<String, Object> err = new LinkedHashMap<>();
        err.put("code", code);
        err.put("message", message == null ? "error" : message);
        if (data != null) err.put("data", data);
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("jsonrpc", "2.0");
        m.put("id", id);
        m.put("error", err);
        write(m);
    }

    private void write(Map<String, Object> m) {
        byte[] bytes = (MiniJson.write(m) + "\n").getBytes(StandardCharsets.UTF_8);
        synchronized (out) {
            try {
                out.write(bytes);
                out.flush();
            } catch (IOException e) {
                log.println("rpc: write failed: " + e);
            }
        }
    }

    @SuppressWarnings("unchecked")
    static Map<String, Object> asMap(@Nullable Object o) {
        return o instanceof Map<?, ?> ? (Map<String, Object>) o : new LinkedHashMap<>();
    }
}
