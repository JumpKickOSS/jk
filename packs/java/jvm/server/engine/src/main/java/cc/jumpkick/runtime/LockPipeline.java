// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.groovy.GroovyResolver;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.lock.LockNativePin;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.resolver.ResolveObserver;
import cc.jumpkick.resolver.VersionSelectors;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import cc.jumpkick.scala.ScalaResolver;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * What a lock pins beside its dependency graph: the Kotlin, Scala and Groovy compilers a manifest's
 * languages build with, and the {@code [java.native]} reachability metadata.
 */
public final class LockPipeline {

    /** Label/tick sink for one pass; {@link #SILENT} for a caller that shows none. */
    public interface Progress {

        /**
         * Discards labels, ticks and notes — for the direct (non-plan) callers. A {@linkplain #warn
         * warning} is still said, as a run notice.
         */
        Progress SILENT = new Progress() {};

        /** Current sub-task label. */
        default void label(String text) {}

        /**
         * A warning the pass has for the user — what a plugin said while the lock asked it for a
         * closure. Outside a plan step there is no report to carry it, so it is a run notice: said
         * once, a warning of the request the lock runs in.
         */
        default void warn(String code, String message) {
            RunNotices.warnOnce("lock-warning:" + code + "\0" + message, () -> code + ": " + message);
        }

        /** Another platform's {@code tool} that is not there, or was not when it could last be asked for. */
        default void leftOut(String tool) {}
    }

    /**
     * The Kotlin, Scala and Groovy compiler pins, resolved before the dependency solve so the
     * injected runtimes can follow them exactly. A freshen carries the pin the lock already holds —
     * bumping the compiler is {@code jk lock}'s job — and otherwise every path resolves it, since a
     * lock written without it loses compiler provisioning. A compiler below its language's floor is
     * pinned at the version jk drives for it, and the lock's notes say so. Groovy has no lock field
     * of its own: its pin is the locked {@code org.apache.groovy:groovy} runtime, so an unpinned
     * Groovy module ({@code null} here) keeps following its platform. jkd's Java pack calls this
     * before its own solve of {@code effective}.
     */
    public static LanguageRuntimeInject.ToolVersions toolVersions(
            JkBuild effective, @Nullable Lockfile pins, RepoGroup repos, Progress progress, ResolveObserver observer) {
        String kotlin = pins != null && pins.kotlin() != null ? pins.kotlin() : resolveKotlinVersion(effective, repos);
        if (kotlin != null && KotlinResolver.belowFloor(kotlin)) {
            observer.onNote(KotlinResolver.floorNote(kotlin));
            kotlin = KotlinResolver.FLOOR_VERSION;
        }
        if (kotlin != null) progress.label("resolved kotlin " + kotlin);
        String scala = pins != null && pins.scala() != null ? pins.scala() : resolveScalaVersion(effective, repos);
        if (scala != null && ScalaResolver.belowFloor(scala)) {
            observer.onNote(ScalaResolver.floorNote(scala));
            scala = ScalaResolver.DEFAULT_VERSION;
        }
        if (scala != null) progress.label("resolved scala " + scala);
        String groovy = resolveGroovyVersion(effective, repos);
        if (groovy != null && GroovyResolver.belowFloor(groovy)) {
            observer.onNote(GroovyResolver.floorNote(groovy));
            groovy = GroovyResolver.DEFAULT_VERSION;
        }
        if (groovy != null) progress.label("resolved groovy " + groovy);
        return new LanguageRuntimeInject.ToolVersions(kotlin, scala, groovy);
    }

    /**
     * The compiler versions {@code build} pins exactly, each at the version jk drives for it, with
     * no repository asked: null for a language it leaves floating or does not name.
     */
    public static LanguageRuntimeInject.ToolVersions exactTools(JkBuild build) {
        String kotlin = exact(build.project().kotlin());
        String groovy = exact(build.project().groovy());
        String scala = exact(build.project().scala());
        return new LanguageRuntimeInject.ToolVersions(
                kotlin == null ? null : KotlinResolver.floored(kotlin),
                scala != null && ScalaResolver.belowFloor(scala) ? ScalaResolver.DEFAULT_VERSION : scala,
                groovy == null ? null : GroovyResolver.floored(groovy));
    }

    private static @Nullable String exact(@Nullable VersionSelector declared) {
        return declared instanceof VersionSelector.Exact exact ? exact.version() : null;
    }

    /**
     * {@code lock} with the {@code [java.native] metadata-repository} pin for the manifests under {@code
     * lockDir}: {@code pins}' when it holds one, else resolved over {@code repos} when a module
     * there builds a native image; {@code lock} as it is otherwise. jkd's Java pack calls this
     * after its own solve.
     */
    public static Lockfile withNativePin(
            Path lockDir, Lockfile lock, @Nullable Lockfile pins, RepoGroup repos, Progress progress) {
        if (pins != null && pins.nativeMetadata() != null) {
            return lock.withNativeMetadata(pins.nativeMetadata());
        }
        Optional<VersionSelector> declared;
        try {
            declared = LockNativePin.selector(lockDir);
        } catch (IOException e) {
            return lock; // unreadable manifest: the solve above already reported it
        }
        if (declared.isEmpty()) return lock;
        Lockfile.NativeMetadata pin = nativeMetadata(declared.get(), repos);
        if (pin == null) {
            throw new IllegalStateException(
                    "[java.native] metadata-repository `" + declared.get().raw()
                            + "` matches no released version of org.graalvm.buildtools:graalvm-reachability-metadata");
        }
        progress.label("resolved reachability metadata " + pin.version());
        return lock.withNativeMetadata(pin);
    }

    /**
     * The reachability-metadata repository release {@code wanted} takes from {@code repos}, with
     * its digest; null when none can be looked up. What a lock pins, and what an image of a
     * program whose lock pins none is built with.
     */
    public static Lockfile.@Nullable NativeMetadata nativeMetadata(VersionSelector wanted, RepoGroup repos) {
        String version = highestMatch(wanted, repos, ReachabilityMetadata.coordinate("0"));
        return version == null ? null : new Lockfile.NativeMetadata(version, metadataChecksum(repos, version));
    }

    /**
     * SHA-256 of the repository zip, or null when it cannot be fetched. Null is not a failure: the
     * version alone already decides what a build extracts, and refusing to record the pin because
     * the bytes were momentarily out of reach would cost the next native build its metadata
     * entirely — a worse answer than a pin that is verified on the next fetch instead of this one.
     */
    private static @Nullable String metadataChecksum(RepoGroup repos, String version) {
        try {
            Coordinate coord = ReachabilityMetadata.coordinate(version);
            var found = repos.tryFetchArtifact(coord);
            if (found.isEmpty()) return null;
            return "sha256:" + Hashing.sha256Hex(found.get().fetched().cachePath());
        } catch (IOException e) {
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return null;
        }
    }

    // ---- tool pins -----------------------------------------------------------

    /**
     * Resolve the project's {@code kotlin} version selector to a concrete Kotlin compiler release.
     * Returns null for a Java project or when resolution can't complete.
     */
    static @Nullable String resolveKotlinVersion(JkBuild effective, RepoGroup repos) {
        VersionSelector kotlin = effective.project().kotlin();
        if (kotlin == null) return null;
        return highestMatch(kotlin, repos, Coordinate.of("org.jetbrains.kotlin", "kotlin-compiler-embeddable", "any"));
    }

    /**
     * Resolve the project's {@code groovy} version selector to a concrete Groovy release. Returns
     * null for a project that declares none — its runtime follows the platform or the default line
     * — or when resolution can't complete.
     */
    static @Nullable String resolveGroovyVersion(JkBuild effective, RepoGroup repos) {
        VersionSelector groovy = effective.project().groovy();
        if (groovy == null) return null;
        return highestMatch(groovy, repos, Coordinate.of("org.apache.groovy", "groovy", "any"));
    }

    /**
     * Resolve the project's {@code scala} version selector to a concrete Scala 3 compiler release.
     * Returns null for a non-Scala project or when resolution can't complete.
     */
    public static @Nullable String resolveScalaVersion(JkBuild effective, @Nullable RepoGroup repos) {
        VersionSelector scala = effective.project().scala();
        if (scala == null) return null;
        return highestMatch(scala, repos, Coordinate.of("org.scala-lang", "scala3-compiler_3", "any"));
    }

    private static @Nullable String highestMatch(
            VersionSelector selector, @Nullable RepoGroup repos, Coordinate coord) {
        if (selector instanceof VersionSelector.Exact exact) {
            return exact.version();
        }
        requireNonNull(repos, () -> "a floating selector needs the catalog: " + selector);
        List<String> available;
        try {
            available = repos.availableVersions(coord);
        } catch (IOException e) {
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return null;
        }
        String picked = pickVersion(VersionSelectors.toVersionSet(selector), available);
        if (picked == null && repos.unasked(coord))
            throw new IllegalStateException(
                    Errors.notHere("a version of " + coord.module() + " that `" + selector.raw() + "` admits"));
        return picked;
    }

    /** Highest stable match in {@code available}; falls back to any matching version. */
    public static @Nullable String pickVersion(VersionSet set, List<String> available) {
        return available.stream()
                .filter(set::contains)
                .filter(Versions::isStable)
                .max(Versions::compare)
                .or(() -> available.stream().filter(set::contains).max(Versions::compare))
                .orElse(null);
    }
}
