// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.java.compiler.ZincJavaCompiler;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicInteger;
import org.jspecify.annotations.Nullable;

/**
 * What the host keeps about each workspace it serves, under the workspace's root. jkd runs one host
 * per pack, toolchain home, pack directory and launch for the whole daemon, so this process plans
 * for every workspace whose plan needs it, and member ids repeat across them ({@code "."} is every
 * workspace's root member): every request about a workspace names its root, and everything read
 * from manifests, locks and resolutions lives in that root's {@link Workspace}. What does not
 * depend on a workspace stays the process's: the plugin trust list, the HTTP client, the bundled
 * plugins, the test JVM budget, the JDK identity caches, the processor and plugin loader pools.
 *
 * <p>Two workspaces' requests run at once: nothing here is held across a request. A request holds
 * its workspace (counted in flight) while it runs, so the settle never drops one in use.
 */
final class Workspaces {

    /** One workspace's state: its manifests and members, its resolutions, its planner's caches. */
    static final class Workspace {
        final Path root;
        final Manifests manifests;
        final Members members;
        final Resolutions resolutions;
        final Planner planner;
        final Deps deps;
        final Exports exports;
        final IdeModels ideModels;
        private final AtomicInteger inflight = new AtomicInteger();
        private volatile long lastUsedNanos;

        Workspace(Path root, JkdFetch.@Nullable Caller through, @Nullable Path cache, Clock clock) {
            this.root = root;
            this.lastUsedNanos = clock.nanos();
            this.manifests = new Manifests(clock);
            this.members = new Members(manifests::stamp);
            this.resolutions = new Resolutions(members);
            this.planner = new Planner(members, resolutions);
            this.deps = new Deps(members, resolutions);
            this.exports = new Exports(members, resolutions);
            resolutions.fetchThrough(through);
            ideModels = new IdeModels(members, resolutions, through, cache);
        }

        /**
         * Drops the members that left the workspace, before request {@code p} plans or resolves:
         * what is neither named by it nor in the workspace as its members' reads last listed it.
         */
        void forgetAbsent(Map<String, Object> p) {
            if (!(p.get("members") instanceof List<?> asked)) return;
            List<String> ids = new ArrayList<>();
            for (Object o : asked) {
                Object id = o instanceof Map<?, ?> in ? in.get("member") : o;
                if (id != null) ids.add(id.toString());
            }
            for (Members.Member gone : members.forgetAbsent(ids)) {
                resolutions.forget(gone.id());
                CompileClasspaths.forget(gone.dir());
            }
        }
    }

    /**
     * How many workspaces' state the settle keeps, the most recently used: {@code
     * JK_PACK_JAVA_KEEP_WORKSPACES}, else {@link #DEFAULT_KEEP} (e2e/BENCH.md, "Branch
     * planning-host").
     */
    static final int DEFAULT_KEEP = 4;

    /**
     * A workspace past the kept ones is dropped only when no request of it ran for this long: the
     * next command in it often follows at once. What a command under way told the host is kept by
     * its hold ({@link #hold}), however long it pauses. Shorter than the settle's own wait (the compiler idle about 30
     * s), or the settle that follows a build would find every workspace it served too fresh.
     */
    static final long DROP_IDLE_NANOS = 20_000_000_000L;

    private final Map<Path, Workspace> byRoot = new ConcurrentHashMap<>();

    /** How many jobs, plans and questions of jkd's hold each workspace now (workspace/hold). */
    private final Map<Path, Integer> holds = new ConcurrentHashMap<>();

    private volatile JkdFetch.@Nullable Caller through;
    private volatile @Nullable Path cache;

    /** The now each workspace's {@link Manifests} judges a racy stamp against, and its last use. */
    private final Clock clock;

    Workspaces() {
        this(Clock.SYSTEM);
    }

    /** As {@link #Workspaces()}, its manifests' stamps judged racy against {@code clock}. */
    Workspaces(Clock clock) {
        this.clock = clock;
    }

    /** What pack/describe said: jkd's fetch/get (null: none) and the pack's cache directory. */
    void described(JkdFetch.@Nullable Caller through, @Nullable Path cache) {
        this.through = through;
        this.cache = cache;
    }

    /** jkd's fetch/get, once pack/describe said jkd serves it. */
    JkdFetch.@Nullable Caller through() {
        return through;
    }

    /** A request's work on its workspace. */
    interface Body<T> {
        T run(Workspace w) throws Exception;
    }

    /**
     * {@code body} on the workspace whose root {@code p} names, made on its first request, held (in
     * flight) until the body returns.
     */
    <T> T with(Map<String, Object> p, Body<T> body) throws Exception {
        Path root = root(p);
        Workspace w = byRoot.compute(root, (k, v) -> {
            Workspace x = v != null ? v : new Workspace(k, through, cache, clock);
            x.inflight.incrementAndGet();
            return x;
        });
        try {
            return body.run(w);
        } finally {
            w.lastUsedNanos = clock.nanos();
            w.inflight.decrementAndGet();
            evictIdle();
        }
    }

    /**
     * The settle's {@link #evict} as a request ends with more than the kept workspaces held: a host
     * that only plans never compiles, so no settle of the compiler's follows. Left to that settle
     * while anything runs here, whose workspace may be in no request.
     */
    private void evictIdle() {
        int keep = keep();
        if (byRoot.size() <= keep) return;
        HostSettle.ifNothingRuns(() -> true, () -> evict(keep, DROP_IDLE_NANOS));
    }

    /**
     * workspace/hold: work of jkd's that asks about the workspace {@code p} names more than once
     * began ({@code held}) or ended. While any is under way the workspace is never dropped: a build
     * once read its members, waited 20 s for a download while others were built, and planned on
     * a host that knew none of the members its request did not name.
     */
    void hold(Map<String, Object> p, boolean held) {
        holds.compute(root(p), (k, n) -> {
            int now = (n == null ? 0 : n) + (held ? 1 : -1);
            return now > 0 ? now : null;
        });
    }

    /** The root {@code p} names; a request about a workspace that names none is refused. */
    static Path root(Map<String, Object> p) {
        String r = J.str(p, "root");
        if (r == null || r.isBlank()) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "the request names no workspace root");
        return Path.of(r).toAbsolutePath().normalize();
    }

    /** The roots held, for tests and the log. */
    List<Path> roots() {
        return byRoot.keySet().stream().sorted().toList();
    }

    /** The kept count: {@code JK_PACK_JAVA_KEEP_WORKSPACES} when it is a number of at least 1. */
    static int keep() {
        String v = ProcessEnv.get("JK_PACK_JAVA_KEEP_WORKSPACES");
        if (v != null) {
            try {
                int n = Integer.parseInt(v.trim());
                if (n >= 1) return n;
            } catch (NumberFormatException e) {
                // the default
            }
        }
        return DEFAULT_KEEP;
    }

    /**
     * Drops every workspace's state but the {@code keep} most recently used, of those no one
     * holds, with no request in flight and none for {@code idleNanos}; how many it dropped. The next request of a
     * dropped workspace reads it again (jkd's plan cache answers most of a no-op without asking).
     */
    int evict(int keep, long idleNanos) {
        List<Workspace> all = new ArrayList<>(byRoot.values());
        all.sort(Comparator.comparingLong((Workspace w) -> w.lastUsedNanos).reversed());
        long now = clock.nanos();
        int dropped = 0;
        for (int i = keep; i < all.size(); i++) {
            Workspace w = all.get(i);
            boolean[] gone = {false};
            byRoot.computeIfPresent(w.root, (k, v) -> {
                if (v != w || v.inflight.get() != 0 || holds.containsKey(k) || now - v.lastUsedNanos < idleNanos)
                    return v;
                gone[0] = true;
                return null;
            });
            if (!gone[0]) continue;
            dropped++;
            CompileClasspaths.forgetUnder(w.root);
            ZincJavaCompiler.forgetWorkspace(w.root);
        }
        return dropped;
    }
}
