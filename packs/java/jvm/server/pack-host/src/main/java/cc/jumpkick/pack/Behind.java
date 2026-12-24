// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * What {@code jk update} of some members leaves behind: a member it does not move runs its own version
 * of a package with the classes of a member it uses, now compiled against a newer one.
 */
record Behind(String member, String pkg, String version, String uses, String moved) {

    /**
     * Each package a member of {@code hold} runs older than a member it uses now compiles against: one
     * per member and package, the newest such version, of the nearest member.
     *
     * @param solved what this request resolved, by member
     * @param before the lock it began with, by member: only a version the request moved counts
     */
    static List<Behind> of(
            Set<String> hold, Members members, Map<String, Resolutions.Resolved> solved, Map<String, Lockfile> before) {
        List<Behind> out = new ArrayList<>();
        solved.forEach((id, r) -> {
            if (!hold.contains(id)) return;
            Map<String, String> runs = new HashMap<>();
            Stream.concat(r.runtime().stream(), r.testRuntime().stream())
                    .forEach(k -> runs.putIfAbsent(k.id(), k.version()));
            Map<String, Behind> found = new LinkedHashMap<>();
            for (Members.Member used : members.closure(id, true)) {
                Resolutions.Resolved u = solved.get(used.id());
                if (u == null || hold.contains(used.id())) continue;
                for (Resolutions.Pkg k : u.compileMain()) {
                    String own = runs.get(k.id());
                    if (own == null || Versions.compare(own, k.version()) >= 0) continue;
                    if (held(before.get(used.id()), k)) continue;
                    Behind other = found.get(k.id());
                    if (other == null || Versions.compare(other.moved(), k.version()) < 0)
                        found.put(k.id(), new Behind(id, k.id(), own, used.id(), k.version()));
                }
            }
            out.addAll(found.values());
        });
        return out;
    }

    /** Whether {@code lock} has {@code k} at its version. */
    private static boolean held(@Nullable Lockfile lock, Resolutions.Pkg k) {
        return lock != null
                && lock.artifacts().stream()
                        .anyMatch(a -> a.version().equals(k.version())
                                && (k.id() + ":")
                                        .startsWith("maven:" + a.moduleGroup() + ":" + a.moduleArtifact() + ":"));
    }

    /** The one warning of {@code all}, naming a few (its data has every one), or null for none. */
    static @Nullable Map<String, Object> warning(List<Behind> all) {
        if (all.isEmpty()) return null;
        Set<String> members = new TreeSet<>();
        List<String> said = new ArrayList<>();
        List<Object> data = new ArrayList<>();
        for (Behind b : all) {
            members.add(b.member());
            String pkg = b.pkg().substring("maven:".length());
            said.add(b.member() + " keeps " + pkg + " " + b.version() + " and uses " + b.uses()
                    + ", which now compiles against " + b.moved());
            data.add(J.obj(
                    "member",
                    b.member(),
                    "package",
                    b.pkg(),
                    "version",
                    b.version(),
                    "uses",
                    b.uses(),
                    "moved",
                    b.moved()));
        }
        return J.obj(
                "severity",
                "warning",
                "code",
                "java:lock",
                "message",
                Resolutions.some(said, 3) + ": it can fail when it runs; `jk update -m " + String.join(",", members)
                        + "` moves it too",
                "data",
                J.obj("behind", data));
    }
}
