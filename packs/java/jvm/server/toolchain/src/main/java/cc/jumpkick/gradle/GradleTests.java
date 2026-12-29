// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.TestFailureMode;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.function.Function;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/** Which tests Gradle's {@code test} task runs and in what environment, and the {@code Test} tasks beside it. */
final class GradleTests {

    private GradleTests() {}

    /**
     * {@code build} with an excluded tag or group as a suite that claims it ({@code
     * [test.suites.<tag>] tags}, as Surefire's {@code <excludedGroups>}), the variables as {@code
     * [test] env} and {@code ignoreFailures} as {@code failures = "report"}. An included tag, an
     * engine, a category, a TestNG suite file and a variable whose value is not the import's to write
     * are rows, as is each other {@code Test} task. {@code suiteOf}: the suite jk reads a source set as.
     */
    static JkBuild apply(
            GradleModel.Project p,
            Path dir,
            JkBuild build,
            PortablePaths paths,
            Function<GradleModel.SourceSet, @Nullable String> suiteOf,
            ImportReport.Builder report) {
        BuildBlock block = build.build();
        GradleModel.TestTask test = p.test();
        Map<String, DeclaredSuite> suites = new LinkedHashMap<>(block.testSuites());
        if (test != null) {
            excluded(test, suites, TestSuites.discover(dir, false), report);
            if (!test.includeTags().isEmpty()) {
                report.warning("test includeTags " + String.join(", ", test.includeTags())
                        + ": not imported; plain jk test runs every test no suite claims, so give the other tags"
                        + " suites ([test.suites.<name>] tags = [...])");
            }
            for (String selector : test.selectors()) {
                report.warning("test " + selector + ": not imported; plain jk test runs every test no suite claims");
            }
            block = environment(test, block, paths, report);
            if (test.ignoreFailures()) block = block.withTestFailures(TestFailureMode.REPORT);
        }
        for (GradleModel.OtherTests other : p.otherTests()) report(p, other, suites, suiteOf, report);
        if (!suites.isEmpty()) block = block.withTestSuites(suites);
        return build.withBuild(block);
    }

    private static void excluded(
            GradleModel.TestTask test,
            Map<String, DeclaredSuite> suites,
            List<String> folders,
            ImportReport.Builder report) {
        for (String tag : test.excludeTags()) {
            // Two suites whose names differ in case alone are refused, a folder's among them.
            boolean taken = Stream.concat(suites.keySet().stream(), folders.stream())
                    .anyMatch(name -> name.equalsIgnoreCase(tag) && !name.equals(tag));
            if (TestSuites.maySuite(tag) && !taken) {
                suites.putIfAbsent(tag, DeclaredSuite.ofTags(List.of(tag)));
            } else {
                report.warning("test excludeTags " + tag + ": not a suite name, so no suite claims it and its tests run"
                        + " in plain jk test; declare [test.suites.<name>] with the tags it leaves out");
            }
        }
    }

    private static BuildBlock environment(
            GradleModel.TestTask test, BuildBlock block, PortablePaths paths, ImportReport.Builder report) {
        List<EnvDecl> env = new ArrayList<>(block.testEnv());
        List<String> unwritten = new ArrayList<>(test.envUnwritten());
        new TreeMap<>(test.env()).forEach((name, value) -> {
            String portable = value.contains("${") ? null : paths.portable(value);
            if (portable == null) unwritten.add(name);
            else env.add(new EnvDecl.Set(name, portable));
        });
        if (!unwritten.isEmpty()) {
            report.warning("the test task's environment " + String.join(", ", unwritten)
                    + ": not imported; add it to [test] env if the tests need it");
        }
        return env.isEmpty() ? block : block.withTestEnv(env);
    }

    /** A row for {@code other}, unless it runs a source set that is a suite whole: that set's row says how. */
    private static void report(
            GradleModel.Project p,
            GradleModel.OtherTests other,
            Map<String, DeclaredSuite> suites,
            Function<GradleModel.SourceSet, @Nullable String> suiteOf,
            ImportReport.Builder report) {
        boolean whole = other.includeTags().isEmpty() && other.excludeTags().isEmpty();
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (whole && s.name().equals(other.sourceSet()) && suiteOf.apply(s) != null) return;
        }
        List<String> tags = other.includeTags();
        String how = !tags.isEmpty() && suites.keySet().containsAll(tags)
                ? "jk test -s " + String.join(",", tags) + " runs the tests tagged " + String.join(", ", tags)
                : "give its tests a suite ([test.suites.<name>])";
        report.warning("test task " + other.name() + " (source set " + other.sourceSet()
                + (tags.isEmpty() ? "" : ", tags " + String.join(", ", tags)) + "): not imported; " + how);
    }
}
