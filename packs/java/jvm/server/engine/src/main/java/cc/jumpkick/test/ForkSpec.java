// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.http.Http;
import cc.jumpkick.wire.EnginePaths;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * What one launch of a suite starts its test JVMs with that is the same on every host: the flags jk
 * adds around the module's own, the runner's selection arguments and the environment defaults the
 * JVMs get unless the module sets the name itself. The heap, the temp and work directories, the
 * ports, the worker count and the paths of the jars are each host's and stay out.
 *
 * <p>A run-tests stamp keys this value ({@link #token}), and the launch is made from it,
 * so a change to what it spells moves the key of exactly the suites whose launch spells it, and a
 * change to the code that forks the JVMs moves none.
 *
 * @param assertions whether the test JVMs run with {@code -ea} ({@code [java.test] assertions})
 * @param failureSnapshot whether a failure carries its throwing frames' variables ({@code [test]
 *     failure-snapshot})
 * @param idleTimeoutMs the silence after which a test JVM is killed ({@code [test] idle-timeout});
 *     0 when the module sets none
 * @param serialTags the class tags whose classes run on one trailing worker ({@code [test]
 *     serial-tags})
 * @param includeTags the run's include tags; empty for no include filter
 * @param excludeTags the run's exclude tags
 * @param classPatterns the run's {@code --class} patterns; empty for every class
 * @param excludeClasses the classes no JVM of the run discovers or runs ({@code [test]
 *     exclude-classes})
 * @param walled whether the launch is the fast tier's, whose JVMs may not leave the host or start an
 *     engine
 * @param nestedClasses whether a nested class an engine reports as a class of its own runs ({@code
 *     [java.test] nested-classes}); by default the runner leaves it out
 */
public record ForkSpec(
        boolean assertions,
        boolean failureSnapshot,
        long idleTimeoutMs,
        List<String> serialTags,
        List<String> includeTags,
        List<String> excludeTags,
        List<String> classPatterns,
        List<String> excludeClasses,
        boolean walled,
        boolean nestedClasses) {

    /** A launch with nothing set: assertions on, every class, no walls. */
    public static final ForkSpec DEFAULT =
            new ForkSpec(true, false, 0, List.of(), List.of(), List.of(), List.of(), List.of(), false);

    /** The runner's argument that keeps nested classes an engine reports as classes of their own. */
    public static final String NESTED_CLASSES_ARG = "--nested-classes";

    /** A launch that leaves nested classes out, as Surefire's default does. */
    public ForkSpec(
            boolean assertions,
            boolean failureSnapshot,
            long idleTimeoutMs,
            List<String> serialTags,
            List<String> includeTags,
            List<String> excludeTags,
            List<String> classPatterns,
            List<String> excludeClasses,
            boolean walled) {
        this(
                assertions,
                failureSnapshot,
                idleTimeoutMs,
                serialTags,
                includeTags,
                excludeTags,
                classPatterns,
                excludeClasses,
                walled,
                false);
    }

    public ForkSpec {
        idleTimeoutMs = Math.max(0, idleTimeoutMs);
        serialTags = List.copyOf(serialTags);
        includeTags = List.copyOf(includeTags);
        excludeTags = List.copyOf(excludeTags);
        classPatterns = List.copyOf(classPatterns);
        excludeClasses = List.copyOf(excludeClasses);
    }

    /** The flags ahead of the module's own JVM arguments, which may override them. */
    public List<String> leading() {
        // Surefire and Gradle fork test JVMs with assertions on; a Java or Kotlin `assert` in a test
        // is a check the author wrote to run.
        return assertions ? List.of("-ea") : List.of();
    }

    /** The flags after the module's own JVM arguments. */
    public List<String> trailing() {
        // The nested engines and compiler workers under a suite must not record caches.
        return List.of("-Djk.worker.aot=off");
    }

    /** The {@code --class} patterns as one class-name regex for the runner; null for every class. */
    @Nullable
    String classFilter() {
        return classPatterns.isEmpty() ? null : JUnitClassFilter.patternRegex(classPatterns);
    }

    /** The runner's {@code --method=} arguments when a {@code --class} pattern names a method; else empty. */
    List<String> methodArgs() {
        return classPatterns.isEmpty() ? List.of() : JUnitClassFilter.methodArgs(classPatterns);
    }

    /**
     * The excluded classes as a regex alternation, with {@code settled} (classes that passed earlier
     * under the same stamp) by exact binary name; null when neither names one.
     */
    @Nullable
    String excludeBody(List<String> settled) {
        return JUnitClassFilter.excludeBody(excludeClasses, settled);
    }

    /**
     * The runner's selection arguments for one launch with no settled classes: the class filter (the {@code --class}
     * patterns, within {@code suites} and less the excluded classes), the method arguments, the
     * tag arguments with {@code extraExcludes}, and the suites' membership rules.
     *
     * @param suites the launch's suites ({@link SuiteFilter#NONE} for a module's default suite alone)
     */
    public List<String> runnerArgs(SuiteFilter suites, List<String> extraExcludes) {
        List<String> out = new ArrayList<>();
        String filter = JUnitClassFilter.filter(classFilter(), excludeBody(List.of()), suites.body());
        if (filter != null) out.add("--filter=" + filter);
        out.addAll(methodArgs());
        List<String> tags = tagArgs(extraExcludes);
        out.addAll(tags);
        if (!classPatterns.isEmpty() && !tags.isEmpty()) out.add(CLASSES_NAMED_ARG);
        for (String member : suites.members()) out.add("--member=" + member);
        if (nestedClasses) out.add(NESTED_CLASSES_ARG);
        return List.copyOf(out);
    }

    /**
     * {@link #runnerArgs} of a run whose caller chose no suite, and so has to hear of the tests it
     * leaves out: the suites of {@code suites} it does not run, one {@code --left} each way a test
     * is theirs, and {@code unknown}, those whose sources are not compiled, by name alone.
     */
    public List<String> runnerArgs(SuiteFilter suites, List<String> extraExcludes, List<String> unknown) {
        List<String> out = new ArrayList<>(runnerArgs(suites, extraExcludes));
        for (String left : suites.left(excludeBody(List.of()), excludeTags, classPatterns.isEmpty())) {
            out.add(LEFT_ARG + left);
        }
        if (classPatterns.isEmpty()) for (String suite : unknown) out.add(LEFT_ARG + suite);
        return List.copyOf(out);
    }

    /** The runner's argument for a run whose person named classes, which it says when the tags leave them out. */
    public static final String CLASSES_NAMED_ARG = "--classes-named";

    /** The runner's argument naming a suite the run leaves out. */
    public static final String LEFT_ARG = "--left=";

    /** The runner's tag arguments, {@code extraExcludes} added to the excluded tags. */
    List<String> tagArgs(List<String> extraExcludes) {
        List<String> exclude = new ArrayList<>(excludeTags);
        for (String tag : extraExcludes) {
            if (!exclude.contains(tag)) exclude.add(tag);
        }
        List<String> out = new ArrayList<>();
        if (!includeTags.isEmpty()) out.add("--include-tags=" + String.join(",", includeTags));
        if (!exclude.isEmpty()) out.add("--exclude-tags=" + String.join(",", exclude));
        return out;
    }

    /**
     * The variables every test JVM of the launch gets unless its environment already names them: no
     * prompt on the developer's terminal, and on the fast tier every host but this one refused
     * ({@link Http#DENY_HOSTS_ENV}) and no engine started or taken over ({@link
     * EnginePaths#NO_SPAWN_ENV}).
     */
    public Map<String, String> env() {
        Map<String, String> env = new LinkedHashMap<>();
        // A suite JVM must never prompt on the controlling terminal or wait for a keystroke.
        env.put("JK_NONINTERACTIVE", "1");
        if (walled) {
            env.put(Http.DENY_HOSTS_ENV, Http.ANY_REMOTE_HOST);
            env.put(EnginePaths.NO_SPAWN_ENV, "1");
        }
        return env;
    }

    /** The stamp token of this launch: everything it spells, in the order the launch spells it. */
    public String token() {
        List<String> parts = new ArrayList<>(leading());
        parts.add("<jvm-args>");
        parts.addAll(trailing());
        parts.addAll(tagArgs(List.of()));
        String include = classFilter();
        if (include != null) parts.add("include=" + include);
        parts.addAll(methodArgs());
        String exclude = excludeBody(List.of());
        if (exclude != null) parts.add("exclude=" + exclude);
        if (!serialTags.isEmpty()) parts.add("serial-tags=" + String.join(",", serialTags));
        if (failureSnapshot) parts.add("failure-snapshot");
        if (idleTimeoutMs > 0) parts.add("idle-timeout=" + idleTimeoutMs);
        if (nestedClasses) parts.add(NESTED_CLASSES_ARG);
        new TreeMap<>(env()).forEach((name, value) -> parts.add("env:" + name + "=" + value));
        return String.join(" ", parts);
    }
}
