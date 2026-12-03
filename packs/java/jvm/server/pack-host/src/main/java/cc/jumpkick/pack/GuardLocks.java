// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.host.JkDirs;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;

/** The {@code guards} rows of the Java pack's lock section, for {@link Resolutions} ({@link GuardPins}). */
final class GuardLocks {

    private final Resolutions resolutions;
    private final Members members;
    /** The rule pack pins of each guard root (absolute) the last resolve answered. */
    private final Map<Path, List<GuardPins.Pin>> pins = new ConcurrentHashMap<>();

    GuardLocks(Resolutions resolutions, Members members) {
        this.resolutions = resolutions;
        this.members = members;
    }

    /**
     * The section's {@code guards} rows ({@link GuardPins}): the prior section's, with each guard
     * root of the members resolved here pinned again unless {@code frozen} (the lock is the truth
     * then, and a pack it lacks is the guard's refusal, "run jk lock"). A jk workspace whose own
     * jk-format lock the members read ({@link GuardPins#ownLock}) keeps its pins there. A pack that
     * cannot be pinned is an error naming it, where it was looked for and what to do, and its prior
     * row stays ({@link GuardPins#pin}): the lock is not written over a pin that could not be read.
     */
    List<Object> rows(
            Map<String, Object> lockIn,
            List<String> ids,
            String mode,
            boolean offline,
            boolean adopting,
            List<Object> diags)
            throws Exception {
        Map<String, List<GuardPins.Pin>> byRel = new TreeMap<>();
        for (Map<String, Object> row : J.maps(lockIn, "guards")) {
            GuardPins.Pin pin = GuardPins.Pin.of(row);
            if (pin != null)
                byRel.computeIfAbsent(pin.root(), k -> new ArrayList<>()).add(pin);
        }
        Map<String, Members.Member> owners = new TreeMap<>();
        Map<String, Path> roots = new TreeMap<>();
        for (String id : ids) {
            Members.Member m = members.get(id);
            if (m == null) continue;
            // A jk workspace's own lock keeps its pins, unless jk lock is replacing that lock now.
            if (!adopting && GuardPins.ownLock(m)) continue;
            Path root = GuardPins.guardRoot(m);
            String rel = Quality.relative(GuardPins.workspaceRoot(m), root);
            roots.put(rel, root);
            Members.Member prev = owners.get(rel);
            if (prev == null || m.dir().toAbsolutePath().normalize().equals(root)) owners.put(rel, m);
        }
        for (Map.Entry<String, Members.Member> e : owners.entrySet()) {
            String rel = e.getKey();
            Path root = roots.get(rel);
            if (!"frozen".equals(mode)) {
                List<String> errors = new ArrayList<>();
                List<String> warnings = new ArrayList<>();
                List<GuardPins.Pin> prior = byRel.getOrDefault(rel, List.of());
                List<GuardPins.Pin> pins =
                        pinScoped(e.getValue(), root, rel, offline, prior, "update".equals(mode), errors, warnings);
                for (String problem : errors) diags.add(GuardPins.diag("error", root, problem));
                for (String problem : warnings) diags.add(GuardPins.diag("warning", root, problem));
                if (pins.isEmpty()) byRel.remove(rel);
                else byRel.put(rel, pins);
            }
            pins.put(root, List.copyOf(byRel.getOrDefault(rel, List.of())));
        }
        List<Object> rows = new ArrayList<>();
        byRel.values().forEach(pins -> pins.forEach(pin -> rows.add(pin.row())));
        return rows;
    }

    /**
     * {@link GuardPins#pin} with the owner's repositories, offline for this call alone when asked: a
     * pack that cannot be pinned is in {@code errors} (the resolve fails, and the lock keeps its
     * row), a rules file that cannot be read in {@code warnings} (the guard says what is wrong).
     */
    private List<GuardPins.Pin> pinScoped(
            Members.Member owner,
            Path root,
            String rel,
            boolean offline,
            List<GuardPins.Pin> prior,
            boolean refresh,
            List<String> errors,
            List<String> warnings)
            throws Exception {
        if (offline && !SessionContext.current().config().offlineOr(false)) {
            Session s = SessionContext.current();
            return SessionContext.where(
                    s.withConfig(s.config().withOffline(true)),
                    () -> pinScoped(owner, root, rel, true, prior, refresh, errors, warnings));
        }
        Cas cas = JkStores.storeCas();
        try {
            return GuardPins.pin(
                    root,
                    rel,
                    () -> resolutions.repositories(resolutions.effective(owner), cas),
                    JkDirs.store(),
                    prior,
                    refresh,
                    errors);
        } catch (IOException | RuntimeException unreadable) {
            // The guard loads the rules file and says what is wrong with it; a build goes on.
            warnings.add("rule packs of " + root.resolve(GuardPacks.FRAGMENT) + ": " + unreadable.getMessage());
            return List.copyOf(prior);
        }
    }

    /**
     * The rule pack pins of the guard root {@code root}: the last resolve's, else (a host restarted
     * since) pinned now, as a resolve that writes the lock would pin them.
     */
    List<GuardPins.Pin> pins(Path root, String rel, Members.Member owner, List<String> problems) throws Exception {
        List<GuardPins.Pin> kept = pins.get(root);
        if (kept != null) return kept;
        return pinScoped(owner, root, rel, Resolutions.offlineByEnv(), List.of(), false, problems, problems);
    }
}
