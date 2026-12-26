// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.http.PhaseTrace;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.run.ContextPropagator;
import java.io.IOException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * Each member's early resolution (ResolveParams.early): its main graph's rows, kept as soon as its
 * solve decided them, while the resolve that asked for them runs, and cleared when it ends. A plan
 * made from them ({@link #plan}) sees them alone: {@link Resolutions#get} answers from this view,
 * never from a resolve's answer of an earlier job, and a member without one is refused.
 */
final class EarlyResolutions {

    /** Bound while a plan is made from the early resolutions; carried onto the pool threads it reaches. */
    private static final ScopedValue<Map<String, Resolutions.Resolved>> VIEW = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(VIEW);
    }

    private final Map<String, Resolutions.Resolved> kept = new ConcurrentHashMap<>();

    /** Where a member's solve hands its main rows ({@code LockOrchestrator.withMainDecided}). */
    interface Keep {
        void kept(Members.Member m, JkBuild eff, Lockfile mainRows);
    }

    /** A member's rows made into its resolution (Resolutions.rows: the jars are in the store). */
    interface Rows {
        Resolutions.Resolved get() throws IOException;
    }

    /** The early resolutions a plan made now reads, or {@code null} outside {@link #plan}. */
    static @Nullable Map<String, Resolutions.Resolved> view() {
        return ContextPropagator.get(VIEW);
    }

    /** Whether a plan is being made from the early resolutions: it must not resolve. */
    static boolean planning() {
        return view() != null;
    }

    /** {@code then} with {@link Resolutions#get} answering the early resolutions alone. */
    <T> T plan(Callable<T> then) throws Exception {
        return ScopedValue.where(VIEW, Map.copyOf(kept)).call(then::call);
    }

    void clear() {
        kept.clear();
    }

    /**
     * {@code m}'s early resolution, kept and said (pack/event early) when the member's main compiles
     * read nothing but its main rows: no annotation processors (their path is solved with the test
     * graph's versions), no build variants, no build plugins (their tools are pinned after the
     * solve). Its jars were fetched and verified when the rows were assembled.
     */
    void keep(Members.Member m, JkBuild eff, Rows rows, PackHostMain.Events ev) {
        long started = PhaseTrace.start();
        try {
            if (!m.build().variants().isEmpty() || !eff.plugins().isEmpty() || Plugins.anyActive(eff, m.dir())) return;
            Resolutions.Resolved r = rows.get();
            if (r.declaredProcessors()
                    || r.declaredTestProcessors()
                    || !r.processors().isEmpty()) return;
            kept.put(m.id(), r);
            Map<String, Map<String, Object>> pkgs = new LinkedHashMap<>();
            MemberTurn.list(pkgs, m.id(), List.of(r.compileMain()));
            ev.emit("early", J.obj("member", m.id(), "packages", new ArrayList<Object>(pkgs.values())));
            PhaseTrace.mark(
                    "pack/resolve-early",
                    started,
                    "member",
                    m.id(),
                    "packages",
                    r.compileMain().size());
        } catch (IOException | RuntimeException e) {
            Log.debug("no early resolution for " + m.id(), e);
        }
    }
}
