// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The {@code kotlin} an import writes for the Kotlin a build declares: the declared version, or
 * jk's floor — the compiler jk drives for anything below it — with a Tier-2 row naming what the
 * build declared and what to check. Written at the floor, the manifest says what jk does.
 */
public final class ImportedKotlin {

    private ImportedKotlin() {}

    /** {@code declared} itself, or the floor with a row in {@code report} when it is an exact version below the floor. */
    public static @Nullable VersionSelector floored(@Nullable VersionSelector declared, ImportReport.Builder report) {
        if (!(declared instanceof VersionSelector.Exact exact) || !KotlinResolver.belowFloor(exact.version())) {
            return declared;
        }
        report.warning("Kotlin " + exact.version() + " is below JumpKick's minimum; wrote kotlin = \""
                + KotlinResolver.FLOOR_VERSION + "\". Check for new compiler warnings");
        return VersionSelector.parse(KotlinResolver.FLOOR_VERSION);
    }

    /** The group of the Kotlin libraries released with the compiler (kotlin-stdlib, kotlin-reflect, kotlin-test, …). */
    private static final String KOTLIN_GROUP = "org.jetbrains.kotlin:";

    /** {@link #raisePins(Map, VersionSelector, VersionSelector, ImportReport.Builder, Map)} with no resolved graph. */
    public static void raisePins(
            Map<Scope, List<Dependency>> deps,
            @Nullable VersionSelector declared,
            @Nullable VersionSelector wrote,
            ImportReport.Builder report) {
        raisePins(deps, declared, wrote, report, Map.of());
    }

    /**
     * Raises, in {@code deps}, every {@code org.jetbrains.kotlin} library the build pins at the
     * Kotlin it {@code declared} when the import wrote a newer compiler ({@link #floored}) and that
     * version is older than the floor compiler can target ({@link KotlinResolver#OLDEST_API}): to
     * the version the build's own dependency graph resolves it to ({@code resolved}, {@code
     * group:artifact} to version: Gradle's, where a library of the graph needs a newer stdlib than
     * the pin, as an AWS SDK needs 2.0.10 or later), at least {@link
     * KotlinResolver#OLDEST_API_STDLIB}, the oldest stdlib the floor compiler compiles against (the
     * pack passes the matching {@code -api-version}). Not to the compiler's own version: a library
     * built for the old Kotlin may call what later stdlibs dropped (hoplite's kotest 5.5.5 calls
     * {@code Duration.Companion.milliseconds(long)}, gone from 2.4). One row per version names what
     * moved.
     */
    public static void raisePins(
            Map<Scope, List<Dependency>> deps,
            @Nullable VersionSelector declared,
            @Nullable VersionSelector wrote,
            ImportReport.Builder report,
            Map<String, String> resolved) {
        if (!(declared instanceof VersionSelector.Exact from)
                || !(wrote instanceof VersionSelector.Exact to)
                || from.version().equals(to.version())
                || !KotlinResolver.belowOldestApi(from.version())) {
            return;
        }
        Map<String, Set<String>> raised = new TreeMap<>();
        for (Map.Entry<Scope, List<Dependency>> e : deps.entrySet()) {
            List<Dependency> out = new ArrayList<>(e.getValue().size());
            boolean changed = false;
            for (Dependency d : e.getValue()) {
                if (d.module().startsWith(KOTLIN_GROUP) && pinnedAt(d.version(), from.version())) {
                    String target = target(resolved.get(d.module()));
                    out.add(d.withVersion(VersionSelector.parse(target)));
                    raised.computeIfAbsent(target, k -> new TreeSet<>())
                            .add(d.module().substring(KOTLIN_GROUP.length()));
                    changed = true;
                } else {
                    out.add(d);
                }
            }
            if (changed) e.setValue(out);
        }
        raised.forEach((target, names) -> report.warning(String.join(", ", names) + " " + from.version()
                + " raised to " + target
                + (target.equals(KotlinResolver.OLDEST_API_STDLIB)
                        ? ", the oldest the Kotlin " + to.version() + " compiler targets (-api-version "
                                + KotlinResolver.OLDEST_API + ")"
                        : ", what the build's dependency graph resolves it to (the Kotlin " + to.version()
                                + " compiler targets " + KotlinResolver.OLDEST_API + " or later)")));
    }

    /** The version a pin moves to: what the graph resolved, when newer than the oldest stdlib the floor targets. */
    private static String target(@Nullable String resolved) {
        String floor = KotlinResolver.OLDEST_API_STDLIB;
        if (resolved == null || resolved.isBlank() || KotlinResolver.belowOldestApi(resolved)) return floor;
        return Versions.compare(resolved, floor) > 0 ? resolved : floor;
    }

    private static boolean pinnedAt(VersionSelector v, String version) {
        return switch (v) {
            case VersionSelector.Exact e -> e.version().equals(version);
            case VersionSelector.Caret c -> c.version().equals(version);
            case VersionSelector.Tilde t -> t.version().equals(version);
            default -> false;
        };
    }
}
