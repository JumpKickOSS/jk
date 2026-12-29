// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.compat.TestClassPatterns;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.TestFailureMode;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
     * are rows. Another {@code Test} task that runs a suite's tests gives that suite its settings; each
     * other one is a row. {@code suiteOf}: the suite jk reads a source set as.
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
        Set<String> set = new HashSet<>();
        for (GradleModel.OtherTests other : p.otherTests()) {
            String suite = suiteRun(p, other, suites, suiteOf);
            if (suite == null || !set.add(suite)) {
                report(other, suites, report);
                continue;
            }
            DeclaredSuite with = suite(suite, suites.get(suite), other, p, paths, report);
            if (with.equals(DeclaredSuite.ofTags(List.of()))) continue;
            suites.put(suite, with);
            if (with.claimsTags()) {
                report.warning("test task " + other.name() + " is suite " + suite + ": jk test -s " + suite
                        + " runs the tests tagged " + String.join(", ", with.tags()));
            }
        }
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
        environment("the test task's", "[test]", test, paths, report)
                .forEach((name, value) -> env.add(new EnvDecl.Set(name, value)));
        return env.isEmpty() ? block : block.withTestEnv(env);
    }

    /** The variables {@code test} sets, {@code whose} in the row for those that {@code table} is not given. */
    private static Map<String, String> environment(
            String whose, String table, GradleModel.TestTask test, PortablePaths paths, ImportReport.Builder report) {
        Map<String, String> env = new LinkedHashMap<>();
        List<String> unwritten = new ArrayList<>(test.envUnwritten());
        new TreeMap<>(test.env()).forEach((name, value) -> {
            String portable = value.contains("${") ? null : paths.portable(value);
            if (portable == null) unwritten.add(name);
            else env.put(name, portable);
        });
        if (!unwritten.isEmpty()) {
            report.warning(whose + " environment " + String.join(", ", unwritten) + ": not imported; add it to " + table
                    + " env if the tests need it");
        }
        return env;
    }

    /**
     * The suite whose tests {@code other} runs: the one jk reads its source set as, when it leaves out
     * tags at most, or the one that claims the one tag it runs. Null for any other choice of tests.
     */
    private static @Nullable String suiteRun(
            GradleModel.Project p,
            GradleModel.OtherTests other,
            Map<String, DeclaredSuite> suites,
            Function<GradleModel.SourceSet, @Nullable String> suiteOf) {
        List<String> tags = other.task().includeTags();
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (!s.name().equals(other.sourceSet())) continue;
            String suite = suiteOf.apply(s);
            if (suite != null) return tags.isEmpty() ? suite : null;
        }
        return tags.size() == 1 && suites.containsKey(tags.getFirst()) ? tags.getFirst() : null;
    }

    /**
     * The suite {@code name} with what {@code other}, the task that runs its tests, gives their JVMs
     * and leaves out of them. A suite's JVMs have what {@code [test]} and {@code [java.test]} say too,
     * so what the {@code test} task is given alike is not written again.
     */
    private static DeclaredSuite suite(
            String name,
            @Nullable DeclaredSuite declared,
            GradleModel.OtherTests other,
            GradleModel.Project p,
            PortablePaths paths,
            ImportReport.Builder report) {
        DeclaredSuite was = declared == null ? DeclaredSuite.ofTags(List.of()) : declared;
        GradleModel.TestTask task = other.task();
        String whose = "test task " + other.name() + "'s";
        String table = "[java.test.suites." + name + "]";
        SuiteSettings jvm = GradleModuleSettings.jvmOf(whose, table, task, p.buildDir(), paths, report);
        Map<String, String> env =
                new LinkedHashMap<>(environment(whose, "[test.suites." + name + "]", task, paths, report));
        Map<String, String> properties = new LinkedHashMap<>(jvm.systemProperties());
        List<String> args = new ArrayList<>(jvm.jvmArgs());
        GradleModel.TestTask test = p.test();
        if (test != null) {
            SuiteSettings all = GradleModuleSettings.jvmOf("", "", test, p.buildDir(), paths, ImportReport.builder());
            Map<String, String> allEnv = environment("", "", test, paths, ImportReport.builder());
            List<String> more = new ArrayList<>();
            more.addAll(without(allEnv.keySet(), task.env().keySet()));
            more.addAll(without(
                    all.systemProperties().keySet(), task.systemProperties().keySet()));
            more.addAll(without(all.jvmArgs(), args));
            if (!more.isEmpty()) {
                report.warning("suite " + name + " also gets " + String.join(", ", more)
                        + " of [test] and [java.test], which " + other.name() + " does not have");
            }
            env.entrySet().removeAll(allEnv.entrySet());
            properties.entrySet().removeAll(all.systemProperties().entrySet());
            args.removeAll(all.jvmArgs());
        }
        List<String> excludeClasses = new ArrayList<>(was.excludeClasses());
        List<String> left = new ArrayList<>();
        for (String pattern : task.excludes()) {
            String mapped = TestClassPatterns.ant(pattern);
            if (mapped == null) left.add("exclude " + pattern);
            else if (!excludeClasses.contains(mapped)) excludeClasses.add(mapped);
        }
        for (String pattern : task.includes()) {
            if (!"*".equals(TestClassPatterns.ant(pattern))) left.add("include " + pattern);
        }
        task.filters().forEach(f -> left.add("filter " + f));
        left.addAll(task.selectors());
        if (task.forkEvery() > 0) left.add("forkEvery " + task.forkEvery());
        if (task.ignoreFailures()) left.add("ignoreFailures");
        if (!left.isEmpty()) {
            report.warning("test task " + other.name() + ": " + String.join(", ", left) + " not imported; jk test -s "
                    + name + " runs its tests without");
        }
        Set<String> excludeTags = new LinkedHashSet<>(was.excludeTags());
        excludeTags.addAll(task.excludeTags());
        return new DeclaredSuite(
                was.classes(),
                was.tags(),
                excludeClasses,
                List.copyOf(excludeTags),
                new SuiteSettings(env, args, properties, was.settings().timeoutMs()),
                was.explicit(),
                was.untagged());
    }

    private static List<String> without(Collection<String> all, Collection<String> some) {
        return all.stream().filter(a -> !some.contains(a)).toList();
    }

    /** A row for {@code other}, which no suite is. */
    private static void report(
            GradleModel.OtherTests other, Map<String, DeclaredSuite> suites, ImportReport.Builder report) {
        List<String> tags = other.task().includeTags();
        String how = !tags.isEmpty() && suites.keySet().containsAll(tags)
                ? "jk test -s " + String.join(",", tags) + " runs the tests tagged " + String.join(", ", tags)
                : "give its tests a suite ([test.suites.<name>])";
        report.warning("test task " + other.name() + " (source set " + other.sourceSet()
                + (tags.isEmpty() ? "" : ", tags " + String.join(", ", tags)) + "): not imported; " + how);
    }
}
