// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What the exported build's test task is told so it runs the tests {@code jk test} runs: the default
 * suite's classes, less what a suite claims by class or tag (the built-in {@code integration} tag
 * among them), and the test JVM's own flags, properties and variables.
 *
 * @param includes compiled class files as globs without the {@code .class}; empty for every class
 * @param excludes class files left out, their nested classes too, spelled as {@code includes}
 * @param excludedTags the tags whose tests a suite of their own runs
 */
public record ExportTests(
        List<String> includes,
        List<String> excludes,
        List<String> excludedTags,
        List<String> jvmArgs,
        Map<String, String> systemProperties,
        Map<String, String> env) {

    public static ExportTests of(JkBuild jk, ImportReport.Builder report) {
        BuildBlock build = jk.build();
        Set<String> tags = new LinkedHashSet<>();
        List<String> out = new ArrayList<>(build.testExcludeClasses());
        for (Map.Entry<String, DeclaredSuite> e :
                DeclaredSuite.withConvention(build.testSuites()).entrySet()) {
            tags.addAll(e.getValue().tags());
            out.addAll(e.getValue().classes());
            if (build.testSuites().containsKey(e.getKey())) {
                report.warning("[test.suites." + e.getKey() + "] dropped; its tests are left out of the test run");
            }
        }
        List<String> jvmArgs = new ArrayList<>();
        for (String arg : build.testJvm().jvmArgs()) {
            if (literal(arg, "[java.test] jvm-args", report)) jvmArgs.add(arg);
        }
        Map<String, String> properties = new LinkedHashMap<>();
        build.testJvm().systemProperties().forEach((k, v) -> {
            if (literal(v, "[java.test] system-properties " + k, report)) properties.put(k, v);
        });
        Map<String, String> env = new LinkedHashMap<>();
        for (EnvDecl d : build.testEnvDecls()) {
            // A forwarded variable needs no words: both tools hand their tests the caller's environment.
            if (d instanceof EnvDecl.Set s && literal(s.value(), "[test] env " + s.name(), report)) {
                env.put(s.name(), s.value());
            }
        }
        return new ExportTests(
                globs(build.testScan().includeClasses(), "include-classes", report),
                globs(out, "exclude-classes", report),
                List.copyOf(tags),
                jvmArgs,
                properties,
                env);
    }

    /** False, with a warning naming {@code where}, when {@code value} holds a reference only jk expands. */
    private static boolean literal(String value, String where, ImportReport.Builder report) {
        if (!value.contains("${")) return true;
        report.warning(where + ": " + value + " dropped; jk expands the reference in it");
        return false;
    }

    private static List<String> globs(List<String> patterns, String key, ImportReport.Builder report) {
        List<String> out = new ArrayList<>();
        for (String pattern : patterns) {
            String glob = glob(pattern);
            if (glob == null) report.warning("[java.test] " + key + ": " + pattern + " dropped");
            else out.add(glob);
        }
        return out;
    }

    /**
     * A class pattern ({@code -S} syntax: a dotted name is qualified, a bare one any package's,
     * {@code *} any run of characters) as a glob over class files, or null for a {@code regex:} one.
     */
    static @Nullable String glob(String pattern) {
        if (pattern.startsWith("regex:")) return null;
        String path = pattern.replace('.', '/');
        if (!path.contains("/")) return "**/" + path;
        if (path.startsWith("*/")) path = "*" + path;
        path = path.replace("/*/", "/**/");
        return path.endsWith("/*") ? path.substring(0, path.length() - 1) + "**/*" : path;
    }
}
