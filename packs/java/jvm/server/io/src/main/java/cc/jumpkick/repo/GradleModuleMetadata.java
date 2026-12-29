// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Gradle {@code .module} slice: the {@code java-runtime} variant redirect for this build's {@code
 * org.gradle.jvm.environment} (KMP roots), and the {@code dependencyConstraints} the JVM variants
 * publish (family alignment). Unparseable → no redirect, no constraints.
 */
public final class GradleModuleMetadata {

    /** The POM comment marker Gradle writes on every module published with a {@code .module} file. */
    public static final String POM_MARKER = "do_not_remove: published-with-gradle-metadata";

    /** A variant redirect: this module's classes actually live at {@code module}:{@code version}. */
    public record Redirect(String group, String module, String version) {}

    /**
     * A {@code dependencyConstraints} entry: whenever {@code group}:{@code module} is in the graph
     * it sits at a version matching {@code version}; the constraint alone never adds it. {@code
     * strictly} marks Gradle's {@code strictly} form, which pins rather than floors. {@code version}
     * is empty when the entry only rejects. {@code rejects} are versions or ranges the publisher
     * fenced off, excluded even inside {@code version}.
     */
    public record Constraint(String group, String module, String version, boolean strictly, List<String> rejects) {
        public Constraint {
            rejects = List.copyOf(rejects);
        }

        public Constraint(String group, String module, String version, boolean strictly) {
            this(group, module, version, strictly, List.of());
        }
    }

    /**
     * The {@code java} levels from {@code lowest} to {@code highest}, both inclusive, that read a
     * module's variants as one level does: every {@code org.gradle.jvm.version} a variant declares
     * is compatible with all of them or with none. {@code 0} below and {@link Integer#MAX_VALUE}
     * above stand for no bound.
     */
    public record Levels(int lowest, int highest) {
        /** Every level: nothing published reads differently at another. */
        public static final Levels ALL = new Levels(0, Integer.MAX_VALUE);

        /** The levels both hold for. */
        public Levels and(Levels other) {
            return new Levels(Math.max(lowest, other.lowest), Math.min(highest, other.highest));
        }

        /** True when no level reads differently. */
        public boolean all() {
            return lowest <= 0 && highest == Integer.MAX_VALUE;
        }
    }

    /**
     * Process-wide parse memo keyed by absolute path + size + mtime. First-in-process Android locks
     * re-read the same {@code .module} files across scopes; MiniJson dominates without this.
     */
    private static final StampedMemo<Path, FileStamp, GradleModuleMetadata> PARSE_CACHE = StampedMemo.bounded(4_096);

    private final List<Map<String, Object>> variants;

    private GradleModuleMetadata(List<Map<String, Object>> variants) {
        this.variants = variants;
    }

    /** Test seam. */
    public static void clearParseCache() {
        PARSE_CACHE.clear();
    }

    /** Drop the parse memo and return how many module files went; for the idle engine. */
    public static int dropParseMemo() {
        return PARSE_CACHE.clear();
    }

    public static GradleModuleMetadata parse(Path moduleFile) throws IOException {
        FileStamp stamp = FileStamp.of(moduleFile);
        if (stamp == null) throw new NoSuchFileException(moduleFile.toString());
        try {
            return PARSE_CACHE.get(moduleFile.toAbsolutePath().normalize(), stamp, () -> {
                try {
                    return read(moduleFile);
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            });
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static GradleModuleMetadata read(Path moduleFile) throws IOException {
        String text = Files.readString(moduleFile, StandardCharsets.UTF_8);
        // KMP roots publish platform redirects via available-at, families align through
        // dependencyConstraints, and a test-fixtures edge is a requestedCapabilities entry. A .module
        // file with none of them is a variant catalog this class has no use for — skip MiniJson
        // entirely (it dominates first-in-process Android locks: hundreds of 20–70 KB parses that
        // would yield nothing).
        if (!text.contains("\"available-at\"")
                && !text.contains("\"dependencyConstraints\"")
                && !text.contains("\"requestedCapabilities\"")) {
            return new GradleModuleMetadata(List.of());
        }

        return document(moduleFile, text);
    }

    /**
     * {@code moduleFile} with everything it says, its files too, which {@link #parse} may leave out:
     * read again at each call, for the few modules whose POM has no jar.
     */
    public static GradleModuleMetadata whole(Path moduleFile) throws IOException {
        return document(moduleFile, Files.readString(moduleFile, StandardCharsets.UTF_8));
    }

    @SuppressWarnings("unchecked")
    private static GradleModuleMetadata document(Path moduleFile, String text) throws IOException {
        Object root = MiniJson.parseRelaxed(text);
        if (!(root instanceof Map<?, ?> map)) throw new IOException("not a GMM document: " + moduleFile);
        Object variants = map.get("variants");
        return !(variants instanceof List<?> list)
                ? new GradleModuleMetadata(List.of())
                : new GradleModuleMetadata((List<Map<String, Object>>) (List<?>) list);
    }

    /**
     * The runtime redirect for {@code jvmEnvironment} ({@code "android"} / {@code "standard-jvm"}),
     * falling back to the other environment, or empty when this module publishes its runtime
     * in-place (no {@code available-at} on the chosen variant). {@code javaLevel} is the consumer's
     * {@code java}: see {@link #runtimeVariant} for how it narrows the choice.
     */
    public Optional<Redirect> runtimeRedirect(String jvmEnvironment, int javaLevel) {
        return Optional.ofNullable(runtimeVariant(jvmEnvironment, javaLevel)).map(GradleModuleMetadata::availableAt);
    }

    /**
     * The jars of the variant a class path takes, by the name each has at the repository: more than
     * one, or one under a name other than the default jar's, where a build publishes so. Empty for a
     * module whose variant is another's or has none.
     */
    public List<String> runtimeJars(String jvmEnvironment, int javaLevel) {
        List<String> out = new ArrayList<>();
        Map<String, Object> variant = runtimeVariant(jvmEnvironment, javaLevel);
        if (variant == null || !(variant.get("files") instanceof List<?> files)) return out;
        for (Object entry : files) {
            if (entry instanceof Map<?, ?> file && file.get("url") instanceof String url && url.endsWith(".jar")) {
                out.add(url);
            }
        }
        return out;
    }

    /**
     * The library {@code java-runtime} variant for {@code jvmEnvironment}, else for the other
     * environment, as Gradle chooses it: a variant whose {@code org.gradle.jvm.version} is above
     * {@code javaLevel} is not compatible, and of the rest the highest {@code jvm.version} wins, an
     * absent one ranking lowest. Variants that tie keep publication order, so a module's main
     * variant stays ahead of its later feature variants. Null when none matches.
     */
    private @Nullable Map<String, Object> runtimeVariant(String jvmEnvironment, int javaLevel) {
        String fallback = "android".equals(jvmEnvironment) ? "standard-jvm" : "android";
        Map<String, Object> chosen = runtimeVariantFor(jvmEnvironment, javaLevel);
        return chosen != null ? chosen : runtimeVariantFor(fallback, javaLevel);
    }

    private @Nullable Map<String, Object> runtimeVariantFor(String jvmEnvironment, int javaLevel) {
        Map<String, Object> chosen = null;
        int chosenLevel = -1;
        for (Map<String, Object> variant : variants) {
            if (!(variant.get("attributes") instanceof Map<?, ?> attrs)) continue;
            if (!"java-runtime".equals(attrs.get("org.gradle.usage"))) continue;
            // Sources/javadoc variants also declare java-runtime usage — category tells them apart.
            Object category = attrs.get("org.gradle.category");
            if (category != null && !"library".equals(category)) continue;
            // Gradle's compatibility rule: an ABSENT org.gradle.jvm.environment is
            // standard-jvm-compatible. androidx declares the attribute explicitly; kotlinx
            // (datetime, coroutines, serialization) omits it on the jvm variants.
            Object env = attrs.get("org.gradle.jvm.environment");
            boolean matches = env == null ? "standard-jvm".equals(jvmEnvironment) : env.equals(jvmEnvironment);
            if (!matches) continue;
            int level = jvmVersion(attrs.get("org.gradle.jvm.version"));
            if (level > javaLevel || level <= chosenLevel) continue;
            // In-place files (no available-at) mean this module ships its own jar — a later
            // FEATURE variant at the same level (grails-core's cliRuntimeElements →
            // grails-core-cli) must not read as a KMP-root redirect.
            chosen = variant;
            chosenLevel = level;
        }
        return chosen;
    }

    /**
     * The levels that choose this module's variants as {@code javaLevel} does: from the highest
     * {@code org.gradle.jvm.version} at or below it to just under the lowest above it. Every
     * variant counts, whatever its usage or environment, so a level outside the range may choose
     * the same variants; a level inside it never chooses others.
     */
    public Levels levelsLike(int javaLevel) {
        int lowest = 0;
        int highest = Integer.MAX_VALUE;
        for (Map<String, Object> variant : variants) {
            if (!(variant.get("attributes") instanceof Map<?, ?> attrs)) continue;
            int level = jvmVersion(attrs.get("org.gradle.jvm.version"));
            if (level <= 0) continue;
            if (level <= javaLevel) lowest = Math.max(lowest, level);
            else highest = Math.min(highest, level - 1);
        }
        return new Levels(lowest, highest);
    }

    /** An {@code org.gradle.jvm.version} value; 0 when absent or not a number, which every consumer accepts. */
    private static int jvmVersion(@Nullable Object value) {
        if (value instanceof Number n) return n.intValue();
        if (value instanceof String s) {
            try {
                return Integer.parseInt(s.trim());
            } catch (NumberFormatException notANumber) {
                return 0;
            }
        }
        return 0;
    }

    /** A dependency on another module's test fixtures: that module's {@code test-fixtures} classifier jar. */
    public record FixtureDependency(String group, String module, String version) {}

    /**
     * The test-fixtures dependencies of the runtime variant for {@code jvmEnvironment}: entries that
     * request the {@code <module>-test-fixtures} capability, which Gradle publishes as the module's
     * {@code test-fixtures} classifier and a POM cannot express. Same variant choice as {@link
     * #runtimeRedirect}; empty when the module publishes none.
     */
    public List<FixtureDependency> testFixtureDependencies(String jvmEnvironment, int javaLevel) {
        List<FixtureDependency> out = new ArrayList<>();
        Map<String, Object> variant = runtimeVariant(jvmEnvironment, javaLevel);
        if (variant == null || !(variant.get("dependencies") instanceof List<?> deps)) return out;
        for (Object entry : deps) {
            if (!(entry instanceof Map<?, ?> d)) continue;
            if (!(d.get("group") instanceof String group) || !(d.get("module") instanceof String module)) continue;
            if (!(d.get("requestedCapabilities") instanceof List<?> caps)) continue;
            boolean fixtures = caps.stream()
                    .anyMatch(c -> c instanceof Map<?, ?> cap
                            && group.equals(cap.get("group"))
                            && (module + "-test-fixtures").equals(cap.get("name")));
            if (!fixtures || !(d.get("version") instanceof Map<?, ?> version)) continue;
            Object requires = version.get("strictly") instanceof String strict ? strict : version.get("requires");
            if (requires instanceof String v && !v.isBlank()) out.add(new FixtureDependency(group, module, v.trim()));
        }
        return out;
    }

    /**
     * Every module this root's variants redirect to — the set of platform-artifact siblings whose
     * POM-fallback dependency edges must be dropped when a redirect is taken (keeping the -jvm
     * fallback alongside the -android redirect would recreate the double-define).
     */
    public Set<String> redirectTargetModules() {
        Set<String> out = new LinkedHashSet<>();
        for (Map<String, Object> variant : variants) {
            Redirect r = availableAt(variant);
            if (r != null) out.add(r.group() + ":" + r.module());
        }
        return out;
    }

    /**
     * The version constraints the JVM variants for {@code jvmEnvironment} publish — Gradle's {@code
     * dependencyConstraints}, which androidx uses to align a family (core-ktx constrains core to
     * its own version and back). Library variants with {@code java-api} or {@code java-runtime}
     * usage whose environment matches contribute, under the same absent-means-standard-jvm rule as
     * the redirect; the other environment stands in when none matches. One constraint per module:
     * the first variant to name it speaks for it. A variant whose {@code org.gradle.jvm.version} is
     * above {@code javaLevel} contributes nothing. An entry with only a {@code prefers} is soft and
     * contributes nothing; one with only {@code rejects} excludes those versions and requires none.
     */
    public List<Constraint> dependencyConstraints(String jvmEnvironment, int javaLevel) {
        String fallback = "android".equals(jvmEnvironment) ? "standard-jvm" : "android";
        List<Constraint> matched = constraintsFor(jvmEnvironment, javaLevel);
        return matched.isEmpty() ? constraintsFor(fallback, javaLevel) : matched;
    }

    private List<Constraint> constraintsFor(String jvmEnvironment, int javaLevel) {
        Map<String, Constraint> byModule = new LinkedHashMap<>();
        for (Map<String, Object> variant : variants) {
            if (!(variant.get("attributes") instanceof Map<?, ?> attrs)) continue;
            Object usage = attrs.get("org.gradle.usage");
            if (!"java-runtime".equals(usage) && !"java-api".equals(usage)) continue;
            Object category = attrs.get("org.gradle.category");
            if (category != null && !"library".equals(category)) continue;
            Object env = attrs.get("org.gradle.jvm.environment");
            boolean matches = env == null ? "standard-jvm".equals(jvmEnvironment) : env.equals(jvmEnvironment);
            if (!matches || jvmVersion(attrs.get("org.gradle.jvm.version")) > javaLevel) continue;
            if (!(variant.get("dependencyConstraints") instanceof List<?> entries)) continue;
            for (Object entry : entries) {
                Constraint c = constraint(entry);
                if (c != null) byModule.putIfAbsent(c.group() + ":" + c.module(), c);
            }
        }
        return List.copyOf(byModule.values());
    }

    private static @Nullable Constraint constraint(@Nullable Object entry) {
        if (!(entry instanceof Map<?, ?> c)) return null;
        if (!(c.get("group") instanceof String group) || !(c.get("module") instanceof String module)) return null;
        if (!(c.get("version") instanceof Map<?, ?> version)) return null;
        List<String> rejects = new ArrayList<>();
        if (version.get("rejects") instanceof List<?> listed) {
            for (Object r : listed) if (r instanceof String s && !s.isBlank()) rejects.add(s.trim());
        }
        if (version.get("strictly") instanceof String strictly && !strictly.isBlank()) {
            return new Constraint(group, module, strictly, true, rejects);
        }
        if (version.get("requires") instanceof String requires && !requires.isBlank()) {
            return new Constraint(group, module, requires, false, rejects);
        }
        return rejects.isEmpty() ? null : new Constraint(group, module, "", false, rejects);
    }

    private static @Nullable Redirect availableAt(Map<String, Object> variant) {
        if (!(variant.get("available-at") instanceof Map<?, ?> at)) return null;
        Object group = at.get("group");
        Object module = at.get("module");
        Object version = at.get("version");
        if (group instanceof String g && module instanceof String m && version instanceof String v) {
            return new Redirect(g, m, v);
        }
        return null;
    }
}
