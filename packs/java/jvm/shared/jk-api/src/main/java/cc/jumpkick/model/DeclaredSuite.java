// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;

/**
 * A {@code [test.suites.<name>]} table: the tests the suite claims beyond its own directory.
 * {@code classes} ({@code --class} syntax, no {@code #method}) claims classes of the default suite's
 * sources; {@code tags} claims every test carrying one of them, from any of the module's test
 * sources. A test {@code excludeClasses} or {@code excludeTags} also names stays claimed, so no other
 * suite runs it, but this suite does not run it either, as a Failsafe {@code <excludes>} entry does.
 * {@code settings} are what the suite's own test JVMs get; an {@code explicit} suite runs only when
 * named ({@code -s}, {@code guard-suites}), never under {@code --all}. {@code untagged} is {@code tags
 * = []} as written: the suite claims no tag, the built-in {@link #INTEGRATION} suite not even its own.
 */
public record DeclaredSuite(
        List<String> classes,
        List<String> tags,
        List<String> excludeClasses,
        List<String> excludeTags,
        SuiteSettings settings,
        boolean explicit,
        boolean untagged) {

    public DeclaredSuite {
        classes = classes == null ? List.of() : List.copyOf(classes);
        tags = tags == null ? List.of() : List.copyOf(tags);
        excludeClasses = excludeClasses == null ? List.of() : List.copyOf(excludeClasses);
        excludeTags = excludeTags == null ? List.of() : List.copyOf(excludeTags);
        settings = settings == null ? SuiteSettings.NONE : settings;
    }

    /** A suite whose {@code tags}, when empty, were not written. */
    public DeclaredSuite(
            List<String> classes,
            List<String> tags,
            List<String> excludeClasses,
            List<String> excludeTags,
            SuiteSettings settings,
            boolean explicit) {
        this(classes, tags, excludeClasses, excludeTags, settings, explicit, false);
    }

    /** This suite claiming {@code tags}, or with none no tag at all ({@link #untagged}). */
    public DeclaredSuite withTags(List<String> tags) {
        return new DeclaredSuite(classes, tags, excludeClasses, excludeTags, settings, explicit, tags.isEmpty());
    }

    /** A suite claiming by class and tag, with no settings of its own. */
    public DeclaredSuite(
            List<String> classes, List<String> tags, List<String> excludeClasses, List<String> excludeTags) {
        this(classes, tags, excludeClasses, excludeTags, SuiteSettings.NONE, false);
    }

    /** A suite of {@code classes} that leaves none out. */
    public static DeclaredSuite ofClasses(List<String> classes) {
        return new DeclaredSuite(classes, List.of(), List.of(), List.of());
    }

    /** A suite of {@code classes} less {@code excludeClasses}, claiming no tag. */
    public static DeclaredSuite ofClasses(List<String> classes, List<String> excludeClasses) {
        return new DeclaredSuite(classes, List.of(), excludeClasses, List.of());
    }

    /** The built-in suite every module has, the tag it claims by convention, and its directory name. */
    public static final String INTEGRATION = "integration";

    /**
     * {@code tables} with the built-in {@link #INTEGRATION} suite: every module has one, claiming the
     * tests tagged {@code integration} beside its own directory, with no table written. A
     * {@code [test.suites.integration]} table extends it: its tags add to the convention's, its
     * classes claim more, and its exclusions and settings apply as written; {@code tags = []} gives
     * the convention's up, so tests tagged {@code integration} run with every other. No other tag becomes a
     * suite on its own, and no class-name pattern ({@code *IT}) is implied.
     */
    public static Map<String, DeclaredSuite> withConvention(Map<String, DeclaredSuite> tables) {
        DeclaredSuite table = tables.get(INTEGRATION);
        if (table != null && (table.untagged() || table.tags().contains(INTEGRATION))) return tables;
        Map<String, DeclaredSuite> out = new LinkedHashMap<>(tables);
        if (table == null) {
            out.put(INTEGRATION, ofTags(List.of(INTEGRATION)));
        } else {
            LinkedHashSet<String> tags = new LinkedHashSet<>();
            tags.add(INTEGRATION);
            tags.addAll(table.tags());
            out.put(INTEGRATION, table.withTags(List.copyOf(tags)));
        }
        return Collections.unmodifiableMap(out);
    }

    /**
     * Whether the suite claims tests by tag, so its tests may reach what the default suite's may not.
     * The one rule the test JVMs' grouping ({@code SuiteFilter.launches}) and the default tier's wall
     * ({@code SuiteChoice.fastTier}) both go by: apart, a tag suite would share the default suite's
     * JVM and take its wall away.
     */
    public boolean claimsTags() {
        return !tags.isEmpty();
    }

    /** A suite of the tests tagged with any of {@code tags}. */
    public static DeclaredSuite ofTags(List<String> tags) {
        return new DeclaredSuite(List.of(), tags, List.of(), List.of());
    }
}
