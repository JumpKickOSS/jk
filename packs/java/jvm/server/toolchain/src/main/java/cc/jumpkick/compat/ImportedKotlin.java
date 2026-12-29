// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The Kotlin libraries an import writes beside a compiler newer than the build's own ({@link
 * ImportedCompiler#accepted}).
 */
public final class ImportedKotlin {

    private ImportedKotlin() {}

    /** The row for processors {@code named} that {@code kapt} runs over Kotlin and jk does not. */
    public static String kapt(String kapt, Collection<String> named) {
        return kapt + ": " + String.join(", ", named) + " written to jk's processor tables: jk has no kapt, runs those"
                + " that are KSP processors as well over the Kotlin sources, and the others over the Java sources alone";
    }

    /** The group of the Kotlin libraries released with the compiler (kotlin-stdlib, kotlin-reflect, kotlin-test, …). */
    private static final String KOTLIN_GROUP = "org.jetbrains.kotlin:";

    /** The library whose version says which Kotlin a graph was built for. */
    public static final String STDLIB = KOTLIN_GROUP + "kotlin-stdlib";

    /**
     * The {@code kotlin} to write for a build that compiles with {@code declared}: the one {@link
     * ImportedCompiler#accepted} gives, or the {@code library} version the build's own resolved graph
     * has of kotlin-stdlib when that is newer. jk locks the library at the compiler's version, so an
     * older compiler could not be locked beside a dependency that needs the newer library.
     */
    public static VersionSelector resolved(
            VersionSelector declared, Map<String, String> graph, ImportReport.Builder report) {
        return raised(declared, graph.get(STDLIB), null, report);
    }

    /**
     * As {@link #resolved} for a build whose graph is not known, only what it {@code manages} of
     * kotlin-stdlib (a BOM's version): a library behind the BOM's own may need a newer one yet, so a
     * compiler older than that is written as the one jk compiles with when none is named.
     */
    public static VersionSelector managed(
            VersionSelector declared, @Nullable String manages, ImportReport.Builder report) {
        return raised(declared, manages, LanguageCompiler.KOTLIN.standard(), report);
    }

    private static VersionSelector raised(
            VersionSelector declared, @Nullable String library, @Nullable String atLeast, ImportReport.Builder report) {
        ImportReport.Builder own = ImportReport.builder();
        VersionSelector wrote = ImportedCompiler.accepted(LanguageCompiler.KOTLIN, declared, own);
        if (library == null
                || !Character.isDigit(library.isEmpty() ? ' ' : library.charAt(0))
                || !(wrote instanceof VersionSelector.Exact exact)
                || Versions.compare(library, exact.version()) <= 0) {
            return ImportedCompiler.accepted(LanguageCompiler.KOTLIN, declared, report);
        }
        String version = atLeast != null && Versions.compare(atLeast, library) > 0 ? atLeast : library;
        String from = declared instanceof VersionSelector.Exact e ? e.version() : declared.raw();
        report.warning("Kotlin " + from + " is older than the kotlin-stdlib " + library
                + " of the build's dependencies; wrote kotlin = \"" + version
                + "\". Check for new compiler warnings and errors");
        return VersionSelector.parse(version);
    }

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
     * Kotlin it {@code declared} when the import wrote a newer compiler ({@link ImportedCompiler#accepted}) and that
     * version is older than that compiler can target ({@link KotlinResolver#oldestLanguage}): to
     * the version the build's own dependency graph resolves it to ({@code resolved}, {@code
     * group:artifact} to version: Gradle's, where a library of the graph needs a newer stdlib than
     * the pin, as an AWS SDK needs 2.0.10 or later), at least {@link
     * KotlinResolver#oldestStdlib}, the oldest stdlib that compiler compiles against (the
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
                || !KotlinResolver.belowOldest(to.version(), from.version())) {
            return;
        }
        Map<String, Set<String>> raised = new TreeMap<>();
        for (Map.Entry<Scope, List<Dependency>> e : deps.entrySet()) {
            List<Dependency> out = new ArrayList<>(e.getValue().size());
            boolean changed = false;
            for (Dependency d : e.getValue()) {
                if (d.module().startsWith(KOTLIN_GROUP) && pinnedAt(d.version(), from.version())) {
                    String target = target(to.version(), resolved.get(d.module()));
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
                + (target.equals(KotlinResolver.oldestStdlib(to.version()))
                        ? ", the oldest the Kotlin " + to.version() + " compiler targets (-api-version "
                                + KotlinResolver.oldestLanguage(to.version()) + ")"
                        : ", what the build's dependency graph resolves it to (the Kotlin " + to.version()
                                + " compiler targets " + KotlinResolver.oldestLanguage(to.version()) + " or later)")));
    }

    /** The version a pin moves to: what the graph resolved, when newer than the oldest stdlib {@code compiler} targets. */
    private static String target(String compiler, @Nullable String resolved) {
        String floor = KotlinResolver.oldestStdlib(compiler);
        if (resolved == null || resolved.isBlank() || KotlinResolver.belowOldest(compiler, resolved)) return floor;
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
