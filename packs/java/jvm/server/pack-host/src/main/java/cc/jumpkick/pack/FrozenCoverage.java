// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.resolver.LockOrchestrator;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Whether the lock a build is planned from covers what its member's manifest asks for: the one it
 * resolves frozen from, and the one its own resolve just made. jkd resolves
 * frozen while the manifests' digest matches the one the lock was written for, so what a build
 * lacks is what the lock itself says: an artifact no repository published for this platform, or
 * that it was made for other platforms ({@code [java.resolve] lock-platforms}). Neither stands in the
 * way of a question that builds nothing. A lock jk wrote
 * without a row it should hold (by a resolve that failed part-way; one changed since is refused
 * where it is read, {@code LockSection}) is otherwise found late and named wrongly: a class missing
 * at compile, a step the plan never made. The plan refuses each at once instead, naming what is
 * lacking and the way out.
 *
 * <p>What is checked beside that costs a walk of the lock's rows: every artifact a row depends on
 * has a row, every declared plugin has its {@code plugin} row at the bytes it declares with its
 * closure, and every closure a carried plugin resolves for the lock (Quarkus's extensions'
 * deployment closure) has its {@code tool} row.
 */
final class FrozenCoverage {

    private FrozenCoverage() {}

    /** What a lock lacks, as words for the error, and what the person can do about it. */
    record Gap(String what, String remedy) {

        /** One a lock made again closes. */
        static Gap of(String what) {
            return new Gap(what, "run `jk lock` to complete it");
        }
    }

    /**
     * What {@code lock} lacks for the member in {@code dir} built as {@code eff}, or null when it
     * covers it. {@code siblings} are the {@code group:artifact}s the workspace's members serve,
     * which have no row of their own.
     */
    static @Nullable Gap gap(Lockfile lock, JkBuild eff, Path dir, Set<String> siblings) {
        Gap here = platform(lock);
        return here != null ? here : damaged(lock, eff, dir, siblings);
    }

    /** What a build on this machine's platform lacks by {@code lock}'s own word, or null. */
    static @Nullable Gap platform(Lockfile lock) {
        Platform host = Platform.host();
        Gap gap = unpublished(lock, host);
        return gap != null ? gap : otherPlatforms(lock, host);
    }

    /** What {@code lock} should hold for any platform and does not, or null ({@link #gap}'s parameters). */
    static @Nullable Gap damaged(Lockfile lock, JkBuild eff, Path dir, Set<String> siblings) {
        Gap row = missingRow(lock, siblings);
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

    /** The first artifact {@code lock} says no repository published for {@code host}, or null. */
    static @Nullable Gap unpublished(Lockfile lock, @Nullable Platform host) {
        if (host == null) return null;
        for (Lockfile.Unpublished gap : lock.unpublished()) {
            if (!gap.platforms().contains(host.word())) continue;
            PackageId id = PackageId.parse(gap.name());
            String by = gap.neededBy().isEmpty()
                    ? ""
                    : ", which " + ga(gap.neededBy().getFirst()) + " depends on there";
            return new Gap(
                    "no repository published " + id.ga() + " " + gap.version() + " (" + id.classifier() + ") for "
                            + host.word() + " when the lock was written" + by,
                    "an online `jk lock` takes it if one does now; where nothing needs it, leave it out on every"
                            + " platform with `exclude = [\"" + id.ga() + "\"]` on the dependency that brings it");
        }
        return null;
    }

    /**
     * That {@code lock} was made for other platforms than {@code host} while something in it is
     * published per platform, or null: a lock of rows every platform takes serves any host.
     */
    static @Nullable Gap otherPlatforms(Lockfile lock, @Nullable Platform host) {
        if (host != null && lock.platforms().contains(host.word())) return null;
        String name = lock.artifacts().stream()
                .filter(a -> !a.platforms().isEmpty())
                .map(Lockfile.Artifact::name)
                .findFirst()
                .orElseGet(() -> lock.unpublished().isEmpty()
                        ? null
                        : lock.unpublished().getFirst().name());
        if (name == null) return null;
        String made = "it was made for " + String.join(", ", lock.platforms());
        String each = ", and " + ga(name) + " is published per platform";
        if (host == null) {
            return new Gap(
                    made + each + "; this host is no platform a lock covers (" + Platform.words(Platform.ALL) + ")",
                    "build on one of those");
        }
        return new Gap(
                made + ", not for " + host.word() + each,
                "add " + host.word() + " to [java.resolve] lock-platforms and run `jk lock`");
    }

    /** The first artifact a row of {@code lock} depends on that has no row, said, or null. */
    static @Nullable Gap missingRow(Lockfile lock, Set<String> siblings) {
        Set<String> names = new HashSet<>();
        for (Lockfile.Artifact a : lock.artifacts()) names.add(a.name());
        for (Lockfile.Artifact a : lock.artifacts()) {
            for (String dep : a.deps()) {
                String name = name(dep);
                if (names.contains(name) || siblings.contains(ga(name))) continue;
                return Gap.of("it has no row for " + ga(name) + ", which " + ga(a.name()) + " " + a.version()
                        + " depends on");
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

    /** Whether {@code warning}, a solve's, says of this machine's artifact what {@code gap} refuses a build for. */
    static boolean repeats(String warning, Gap gap) {
        int end = warning.indexOf(", this machine's platform");
        return end > 0
                && warning.startsWith(LockOrchestrator.NO_ROW)
                && gap.what().contains(warning.substring(LockOrchestrator.NO_ROW.length(), end));
    }

    /** The error of a build whose lock does not cover {@code member}'s manifest. */
    static String refusal(String member, Gap gap) {
        return "jk-lock.toml does not cover " + member + "'s jk.toml: " + gap.what() + "; " + gap.remedy();
    }
}
