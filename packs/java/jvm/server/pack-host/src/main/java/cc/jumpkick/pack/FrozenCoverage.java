// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * Whether a lock a member resolves frozen from covers what its manifest asks for. jkd resolves
 * frozen while the manifests' digest matches the one the lock was written for, so a lock jk wrote
 * without a row it should hold (by a resolve that failed part-way, or for other platforms; one
 * changed since is refused where it is read, {@code LockSection}) is otherwise found late and named
 * wrongly: a class missing at compile, a step the plan never made. The plan refuses it at once
 * instead, naming what the lock lacks and {@code jk lock}, which completes it.
 *
 * <p>What is checked costs a walk of the lock's rows: every artifact a row depends on has a row,
 * every edge whose classifier names the platform has a row for the platform this host builds for
 * (a lock covers the platforms its manifest names, every release platform by default), every
 * declared plugin has its {@code plugin} row at the bytes it declares with its closure, and
 * every closure a carried plugin resolves for the lock (Quarkus's extensions' deployment
 * closure) has its {@code tool} row.
 */
final class FrozenCoverage {

    private FrozenCoverage() {}

    /** What a lock lacks, as words for the error, and what the person can do about it. */
    record Gap(String what, String remedy) {

        /** One a lock made again closes. */
        static Gap of(String what) {
            return new Gap(what, "run `jk lock` to complete it");
        }

        /** {@code ga}'s artifact for {@code platform}, which the lock was made for: no repository had it. */
        static Gap unpublished(String what, String ga, String platform) {
            return new Gap(
                    what,
                    "no repository published it for " + platform + " when the lock was written, so `jk lock` adds it"
                            + " only once one does; where nothing needs it, leave it out on every platform with"
                            + " `exclude = [\"" + ga + "\"]` on the dependency that brings it");
        }
    }

    /**
     * What {@code lock} lacks for the member in {@code dir} built as {@code eff}, or null when it
     * covers it. {@code siblings} are the {@code group:artifact}s the workspace's members serve,
     * which have no row of their own.
     */
    static @Nullable Gap gap(Lockfile lock, JkBuild eff, Path dir, Set<String> siblings) {
        Platform host = Platform.host();
        Gap row = missingRow(lock, siblings, host);
        if (row == null) row = missingPlatform(lock, host);
        if (row == null) row = missingPlugin(lock, eff, dir);
        if (row != null || !PluginShapes.anyLockClosure(eff, dir)) return row;
        List<PluginContributions.LockClosureDep> carried = new ArrayList<>();
        for (var closure : PluginContributions.lockClosures(eff, dir)) {
            if (Plugins.carries(closure.manifest().id())) carried.add(closure);
        }
        return missingClosure(lock, carried);
    }

    /**
     * The first of {@code eff}'s declared plugins {@code lock} does not pin, said, or null: no
     * {@code plugin} row, a row for other bytes than the declaration names, or no closure for a
     * plugin that forks ({@link ThirdPartyPlugins#covers}).
     */
    static @Nullable Gap missingPlugin(Lockfile lock, JkBuild eff, Path dir) {
        for (PluginDeclaration d : eff.plugins()) {
            String gap = ThirdPartyPlugins.covers(ThirdPartyPlugins.row(lock, d), d, dir);
            if (gap != null) return Gap.of(gap);
        }
        return null;
    }

    /**
     * The first artifact a row of {@code lock} that a build for {@code host} takes depends on that has
     * no row, said, or null. Another platform's row may name one no repository publishes: that is that
     * platform's gap. A row several platforms take may name one for each: it lacks the host's alone,
     * which {@link #missingPlatform} says while another of them has a row. One platform's row needs
     * every artifact it names.
     */
    static @Nullable Gap missingRow(Lockfile lock, Set<String> siblings, @Nullable Platform host) {
        String word = host == null ? null : host.word();
        Set<String> names = new HashSet<>();
        Set<String> perPlatform = new HashSet<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            names.add(a.name());
            if (!a.platforms().isEmpty()) perPlatform.add(a.name());
        }
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (!a.takenOn(word)) continue;
            Set<String> elsewhere = new HashSet<>();
            if (a.platforms().size() > 1) {
                for (String dep : a.deps()) if (perPlatform.contains(name(dep))) elsewhere.add(ga(name(dep)));
            }
            for (String dep : a.deps()) {
                String name = name(dep);
                if (names.contains(name) || siblings.contains(ga(name)) || elsewhere.contains(ga(name))) continue;
                if (word != null && !a.platforms().isEmpty()) {
                    String what = "it holds no " + word + " artifact of " + ga(name) + " (" + name + "), which "
                            + a.name() + " " + a.version() + " depends on there";
                    return Gap.unpublished(what, ga(name), word);
                }
                return Gap.of("it has no row for " + ga(name) + ", which " + ga(a.name()) + " " + a.version()
                        + " depends on");
            }
        }
        return null;
    }

    /**
     * The first edge whose classifier names the platform that has no row for {@code host}, said, or
     * null: a row's edges onto another platform-marked artifact of one {@code group:artifact} hold
     * one for each platform the lock covers, and the host's is missing when the lock was made for
     * other platforms ({@code [java.resolve] lock-platforms}) or no repository publishes it. Another
     * row of the host's platform shows that the lock was made for it.
     */
    static @Nullable Gap missingPlatform(Lockfile lock, @Nullable Platform host) {
        Map<String, Lockfile.Artifact> byName = new HashMap<>();
        for (Lockfile.Artifact a : lock.artifacts()) byName.put(a.name(), a);
        String word = host == null ? null : host.word();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (!a.takenOn(word)) continue;
            // group:artifact → the platforms its platform-marked rows among a's edges cover
            Map<String, Set<String>> covered = new TreeMap<>();
            for (String dep : a.deps()) {
                Lockfile.Artifact target = byName.get(name(dep));
                if (target == null || target.platforms().isEmpty()) continue;
                covered.computeIfAbsent(ga(target.name()), k -> new TreeSet<>()).addAll(target.platforms());
            }
            for (var e : covered.entrySet()) {
                if (word != null && e.getValue().contains(word)) continue;
                String needed = " " + e.getKey() + ", which " + ga(a.name()) + " " + a.version()
                        + " depends on per platform (it holds " + String.join(", ", e.getValue()) + "'s";
                if (word != null
                        && lock.artifacts().stream().anyMatch(r -> r.platforms().contains(word))) {
                    return Gap.unpublished("it holds no " + word + " artifact of" + needed + ")", e.getKey(), word);
                }
                String which = word == null
                        ? "this host is no platform a lock covers (" + Platform.words(Platform.ALL) + "), and"
                        : "it holds no " + word + " artifact of";
                return Gap.of(which + needed + "; [java.resolve] lock-platforms names the platforms a lock covers)");
            }
        }
        return null;
    }

    /** The first of {@code closures} (the member's module is the lock's own) {@code lock} has no row for, said, or null. */
    static @Nullable Gap missingClosure(Lockfile lock, List<PluginContributions.LockClosureDep> closures) {
        for (var closure : closures) {
            if (ToolEntry.resolvedIn(lock.tools(), closure.resolvedBy(), "") == null) {
                return Gap.of("it has no " + closure.resolvedBy() + " entries (the closure the "
                        + closure.manifest().id() + " plugin resolves for the lock)");
            }
        }
        return null;
    }

    /** The row name an edge ({@code <name>@<version>}) leads to. */
    private static String name(String dep) {
        int at = dep.lastIndexOf('@');
        return at < 0 ? dep : dep.substring(0, at);
    }

    /** The {@code group:artifact} of a lock row's name ({@code group:artifact:type:classifier}). */
    private static String ga(String name) {
        String[] parts = name.split(":", -1);
        return parts.length >= 2 ? parts[0] + ":" + parts[1] : name;
    }

    /** The error of a frozen resolve whose lock does not cover {@code member}'s manifest. */
    static String refusal(String member, Gap gap) {
        return "jk-lock.toml does not cover " + member + "'s jk.toml: " + gap.what() + "; " + gap.remedy();
    }
}
