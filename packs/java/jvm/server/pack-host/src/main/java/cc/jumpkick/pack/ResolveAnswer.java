// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;

/**
 * A deps/resolve answer as it is gathered, one member's turn after another in the order asked
 * ({@link Resolutions#resolve}): each member's lock section, its packages and their files, the
 * diagnostics, the adoption's changes and fates, and a progress event per member taken.
 */
final class ResolveAnswer {

    private final Resolutions resolutions;
    private final Map<String, Object> lockIn;
    private final PackHostMain.Events ev;
    private final int total;
    private long done;

    /** Members this request does not resolve keep their rows: the section is the workspace's. */
    final Map<String, Object> lockOut;

    final Map<String, Map<String, Object>> packages = new LinkedHashMap<>();
    final List<Object> diags = new ArrayList<>();
    final List<Object> changes = new ArrayList<>();
    final Map<String, String> fates = new TreeMap<>();

    ResolveAnswer(Resolutions resolutions, Map<String, Object> lockIn, PackHostMain.Events ev, int total) {
        this.resolutions = resolutions;
        this.lockIn = lockIn;
        this.ev = ev;
        this.total = total;
        this.lockOut = new LinkedHashMap<>(lockIn);
    }

    /**
     * Take {@code turn}, waiting for its stage: a refusal or a failure is its diagnostic, a
     * resolution its lock section and packages. An interrupt of this thread (the request
     * cancelled) is thrown.
     */
    void take(Resolutions.Turn turn) throws Exception {
        Future<Resolutions.Resolved> stage = turn.stage();
        if (stage == null) {
            Map<String, Object> refusal = turn.refusal();
            if (refusal != null) diags.add(refusal);
            return;
        }
        Members.Member m = Objects.requireNonNull(turn.member());
        Resolutions.Resolved r;
        try {
            r = stage.get();
        } catch (ExecutionException e) {
            diags.add(Resolutions.resolveError(m, MemberStages.failure(e)));
            return;
        }
        String id = turn.id();
        Lockfile view = turn.view();
        resolutions.remember(id, r);
        if (view != null) Resolutions.adoptionReport(m, view, r.lock(), changes, fates, diags);
        // A member read from its jk workspace's own jk-lock.toml keeps no section in jkd's lock:
        // that file is the truth, and it is jk's, which jkd never writes.
        // A lock nothing changed but the writer's version keeps its text: jk lock after jk self
        // update is no diff in the user's repository.
        String original = lockIn.get(id) instanceof String t ? t : null;
        if (!r.fromWorkspaceLock())
            lockOut.put(id, MemberLockText.sameButWriter(original, r.lockText()) ? original : r.lockText());
        for (List<Resolutions.Pkg> cp : resolutions.listed(m, r)) {
            for (Resolutions.Pkg k : cp) add(id, k);
        }
        ev.emit("progress", J.obj("done", ++done, "total", total));
    }

    /** {@code k} among the answer's packages, member {@code id} among those that list it. */
    private void add(String id, Resolutions.Pkg k) {
        Map<String, Object> rp = packages.computeIfAbsent(k.id() + "@" + k.version(), x -> {
            Map<String, Object> o = J.obj("package", k.id(), "version", k.version(), "source", k.source());
            o.put("files", new ArrayList<Object>());
            o.put("members", new ArrayList<Object>());
            return o;
        });
        @SuppressWarnings("unchecked")
        List<Object> files = (List<Object>) rp.get("files");
        Map<String, Object> f = J.obj(
                "name",
                k.file(),
                "url",
                k.url(),
                "digest",
                k.digest(),
                "sizeBytes",
                k.size() > 0 ? k.size() : null,
                "realm",
                k.realm(),
                "mirrors",
                Resolutions.mirrors(k.url()));
        if (!files.contains(f)) files.add(f);
        @SuppressWarnings("unchecked")
        List<Object> mem = (List<Object>) rp.get("members");
        if (!mem.contains(id)) mem.add(id);
    }
}
