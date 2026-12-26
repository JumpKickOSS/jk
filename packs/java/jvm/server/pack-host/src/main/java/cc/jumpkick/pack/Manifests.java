// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.ProjectAlone;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.time.Clock;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;

/**
 * Which jk.toml files one workspace (a {@link Workspaces.Workspace}'s) has, and how its requests read
 * them. One host serves many workspaces; each has its own, so an edit in one invalidates nothing of
 * another and a request stamps its own workspace's files alone.
 *
 * <p>The files are learned from member/read: the workspace root it names, the member's directory,
 * and every member jkd lists.
 */
final class Manifests {

    /** Numbers each call's request: jk's model keeps request facts only for a job (an id above 0). */
    private static final AtomicLong CALLS = new AtomicLong();

    /** jk.toml → the root of the workspace it belongs to. */
    private final Map<Path, Path> files = new ConcurrentHashMap<>();

    /** Whose {@link Clock#millis} the racy check reads as now. */
    private final Clock clock;

    Manifests() {
        this(Clock.SYSTEM);
    }

    /** As {@link #Manifests()}, judging a stamp racy against {@code clock}'s now. */
    Manifests(Clock clock) {
        this.clock = clock;
    }

    /** Learns the manifests of a member/read: the member's, its root's and every listed member's. */
    void learn(Map<String, Object> p) {
        String dirText = J.str(p, "dir");
        String rootText = J.str(p, "root");
        if (dirText == null || rootText == null) return;
        Path dir = Path.of(dirText).toAbsolutePath().normalize();
        Path root = Path.of(rootText).toAbsolutePath().normalize();
        files.put(root.resolve(ManifestNames.MANIFEST), root);
        files.put(dir.resolve(ManifestNames.MANIFEST), root);
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            String d = J.str(w, "dir");
            if (d != null) files.put(Path.of(d).toAbsolutePath().normalize().resolve(ManifestNames.MANIFEST), root);
        }
    }

    /**
     * What reading a member depends on, as a stamp: the {@link FileStamp} of every known manifest
     * and of each root's {@code jk-lock.toml}. Equal stamps, equal readings. Empty, which vouches
     * for nothing, while one of them is racy.
     */
    String stamp() {
        long now = clock.millis();
        StringBuilder b = new StringBuilder();
        Set<Path> roots = new TreeSet<>();
        List<Path> all = new ArrayList<>(files.keySet());
        all.sort(null);
        boolean racy = false;
        for (Path f : all) {
            racy |= stamp(b, f, now);
            roots.add(files.get(f));
        }
        for (Path r : roots) racy |= stamp(b, r.resolve(ManifestNames.LOCK), now);
        return racy ? "" : b.toString();
    }

    /** Appends {@code f}'s stamp; true when it is racy at {@code now}. */
    private static boolean stamp(StringBuilder b, Path f, long now) {
        try {
            FileStamp s = FileStamp.of(f, now);
            b.append(f).append(' ').append(s.text()).append('\n');
            return s.racy();
        } catch (IOException e) {
            b.append(f).append(" -\n");
            return false;
        }
    }

    /**
     * {@code body} as one request of jk's model: what jk's engine derives once per job and keeps for
     * it ({@code RequestScope}: a workspace's member index and units, a module's resolved model,
     * source listings) is derived once for this call, not once for each member it reads. Each
     * manifest is read alone ({@link ProjectAlone}): the members are the ones jkd lists.
     */
    <T> T reading(ProjectAlone.Body<T> body) throws Exception {
        return readingAsWorkspace(() -> ProjectAlone.reading(body));
    }

    /**
     * As {@link #reading}, a root's manifest read as its workspace's: for jk's own code that walks a
     * workspace from its root ({@code WorkspaceLoader}: the export generators). What it derived and
     * listed goes with it, whatever thread still holds the request.
     */
    <T> T readingAsWorkspace(ProjectAlone.Body<T> body) throws Exception {
        IoLedger ledger = new IoLedger();
        try {
            return Request.of(CALLS.incrementAndGet(), ledger).call(body::run);
        } finally {
            RequestScope.release(ledger);
        }
    }
}
