// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The lock a guard root's rules read ({@code HeldLock}), as the guard's spec carries it: the rows of
 * the members under the root, by member path, and the rule packs the Java section pins for the root,
 * in the section's own shape ({@link LockSection}); {@code owner} names the member whose compilers
 * and tools are the workspace's.
 */
final class GuardLock {

    private static final Comparator<Lockfile.Artifact> ORDER = Comparator.comparing(Lockfile.Artifact::name)
            .thenComparing(Lockfile.Artifact::version)
            .thenComparing(Lockfile.Artifact::source);

    private GuardLock() {}

    /** The spec's data for {@code root}; a rule pack that cannot be pinned is a warning in {@code diags}. */
    static Map<String, Object> data(
            Path root,
            String rel,
            Members.Member owner,
            Map<String, Members.Member> all,
            Resolutions resolutions,
            List<Object> diags)
            throws Exception {
        String base = null;
        Map<String, Lockfile> byMember = new TreeMap<>();
        for (Members.Member m : all.values()) {
            Path dir = m.dir().toAbsolutePath().normalize();
            if (!dir.startsWith(root)) continue;
            Resolutions.Resolved r = resolutions.get(m.id());
            if (r == null) continue;
            String path = Quality.relative(root, dir);
            if (base == null || m == owner) base = path;
            byMember.put(path, r.lock());
        }
        List<String> problems = new ArrayList<>();
        List<GuardPins.Pin> pins = resolutions.guardPins(root, rel, owner, problems);
        for (String problem : problems)
            diags.add(J.obj("severity", "warning", "code", "java:guards", "message", problem));
        return data(byMember, base, pins);
    }

    static Map<String, Object> data(Map<String, Lockfile> byMember, @Nullable String base, List<GuardPins.Pin> pins) {
        Map<String, Object> rows = LockSection.of(byMember);
        if (!pins.isEmpty())
            rows.put(
                    "guards",
                    new ArrayList<Object>(pins.stream().map(GuardPins.Pin::row).toList()));
        return J.obj("owner", base, "rows", rows);
    }

    /** The one lock {@link #data} stands for: its members' rows, and a plugin row per rule pack pinned. */
    static Lockfile read(Map<String, Object> data) {
        Map<String, Object> rows = J.map(data, "rows");
        Map<String, Lockfile> byMember = LockSection.members(rows);
        Map<String, Lockfile.PluginEntry> plugins = new TreeMap<>();
        for (Lockfile lock : byMember.values()) {
            for (Lockfile.PluginEntry e : lock.plugins()) plugins.putIfAbsent(e.coordinate() + ":" + e.version(), e);
        }
        for (GuardPins.Pin pin : GuardPins.Pin.of(rows)) {
            plugins.put(pin.pack() + ":" + pin.version(), pin.plugin());
        }
        Lockfile view = byMember.getOrDefault(J.str(data, "owner", ""), Lockfile.EMPTY);
        return view.withArtifacts(memberRows(byMember)).withPlugins(new ArrayList<>(plugins.values()));
    }

    /**
     * The members' rows (by member path under the root) as one lock of the workspace:
     * a row every member has is a plain row; any other is a partition row naming the members that
     * have it, so each member's classpath is judged as its own ({@code MemberRows}), never as one classpath of every member's rows.
     * They come in the order one lock's rows do, by name and version, whichever members hold them: a
     * rule that writes them into a file ({@code lock-artifacts} in a generated block) writes that order.
     */
    static List<Lockfile.Artifact> memberRows(Map<String, Lockfile> byMember) {
        if (byMember.size() == 1) return byMember.values().iterator().next().artifacts();
        Map<Lockfile.Artifact, List<String>> holders = new LinkedHashMap<>();
        byMember.forEach((member, lock) -> {
            for (Lockfile.Artifact a : lock.artifacts()) {
                List<String> who = holders.computeIfAbsent(a.withMembers(List.of()), k -> new ArrayList<>());
                if (!who.contains(member)) who.add(member);
            }
        });
        List<Lockfile.Artifact> rows = new ArrayList<>();
        holders.forEach((row, who) -> rows.add(who.size() == byMember.size() ? row : row.withMembers(who)));
        rows.sort(ORDER);
        return rows;
    }
}
